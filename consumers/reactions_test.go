package consumers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// The venture hub's QUESTIONS GO1 (b) and GP1 (b), 2026-12-22: the reactors
// run through the log together, and while a reaction is retried only later
// reactions to its stream wait. reactors/order_test.go has commerce's shape.

func streamNamed(id string) events.Stream { return events.Stream{Aggregate: "offering", ID: id} }

func TestOnlyTheFailingReactionsStreamWaits(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}, 2: {streamT}, 3: {streamS}})
	b := reactor("b", map[int64][]events.Stream{2: {streamS}, 3: {streamT}})
	a.fail[streamS] = errors.New("the store is down")
	engine.Register(b)
	engine.Register(a)

	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.applied, ",") != "2:offering/t" || strings.Join(b.applied, ",") != "3:offering/t" {
		t.Fatalf("every reaction to another stream goes on, in a's own reactor too: %v %v", a.applied, b.applied)
	}
	delete(a.fail, streamS)
	*now = now.Add(time.Second)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.applied, ",") != "2:offering/t,1:offering/s,3:offering/s" || strings.Join(b.applied, ",") != "3:offering/t,2:offering/s" {
		t.Fatalf("mended, the stream's three go in one pass, each reactor's in order: %v %v", a.applied, b.applied)
	}
	if rs, _ := store.ReactionRetries(ctx); len(rs) != 0 {
		t.Fatalf("all settled: %+v", rs)
	}
}

// A consumer that fails without Hold names no stream, so nothing waits behind
// it: its event is retried and kept, and what comes after goes on (known).
func TestAFailureNamingNoStreamHoldsNothing(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	c := newAside(1, errors.New("boom"))
	engine.Register(c)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	c.err = nil
	*now = now.Add(time.Second)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(c.applied) != 3 || c.applied[0] != 2 || c.applied[2] != 1 {
		t.Fatalf("2 and 3 first, then 1: %v", c.applied)
	}
	if rs, _ := store.ReactionRetries(ctx); len(rs) != 0 {
		t.Fatalf("settled: %+v", rs)
	}
}

// The retry time and the wait are the store's: a restart starts neither again.
func TestARestartForgetsNoRetry(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	b := reactor("b", map[int64][]events.Stream{2: {streamS}})
	a.fail[streamS] = errors.New("the store is down")
	engine.Register(a)
	engine.Register(b)
	_ = engine.RunOnce(ctx)

	*now = now.Add(50 * time.Minute)
	restarted := NewEngine(store, nil)
	restarted.DeadLetters, restarted.RetryFor = store, time.Hour
	restarted.now = func() time.Time { return *now }
	restarted.Register(b)
	restarted.Register(a)
	_ = restarted.RunOnce(ctx)
	if len(pendingLetters(t, store)) != 0 || len(b.applied) != 0 {
		t.Fatalf("still retried after 50 minutes, b still behind it: %v", b.applied)
	}
	*now = now.Add(11 * time.Minute)
	_ = restarted.RunOnce(ctx)
	if l := pendingLetters(t, store); len(l) != 2 || l[0].Consumer != "reactor:a" {
		t.Fatalf("kept an hour after the first failure, not after the restart: %+v", l)
	}
}

// Upgraded from a release that ran them apart, the reactors stand at different
// positions: none is handed an event it is already past.
func TestReactorsAtDifferentPositionsRepeatNothing(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	all := map[int64][]events.Stream{1: {streamS}, 2: {streamS}, 3: {streamS}}
	ahead, behind := reactor("ahead", all), reactor("behind", all)
	if err := store.SaveCheckpoint(ctx, "reactor:ahead", 2); err != nil {
		t.Fatal(err)
	}
	engine.Register(ahead)
	engine.Register(behind)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ahead.applied, ",") != "3:offering/s" || len(behind.applied) != 3 {
		t.Fatalf("ahead only its next, behind all three: %v %v", ahead.applied, behind.applied)
	}
}

// A reactor taken out while its reaction is retried does not hold the stream
// for ever: the reaction is kept as a dead letter once its time is up.
func TestARetryWhoseReactorIsGoneIsKeptInTheEnd(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = errors.New("the store is down")
	gone := reactor("gone", map[int64][]events.Stream{2: {streamS}}) // waits behind a
	other := reactor("other", nil)
	for _, c := range []Consumer{a, gone, other} {
		engine.Register(c)
	}
	_ = engine.RunOnce(ctx)
	engine.Unregister("reactor:a")
	engine.Unregister("reactor:gone")
	for i := 0; i < 30; i++ {
		*now = now.Add(5 * time.Minute)
		if err := engine.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	l := pendingLetters(t, store)
	if len(l) != 2 || l[0].Consumer != "reactor:a" || l[0].Error != "the store is down" || l[1].Consumer != "reactor:gone" {
		t.Fatalf("both kept, each with its own cause: %+v", l)
	}
	if rs, _ := store.ReactionRetries(ctx); len(rs) != 0 {
		t.Fatalf("none left: %+v", rs)
	}
}

// A stop between writing the retry and saving the position hands the event
// over again: one retry, not two.
func TestAnEventHandedOverAgainKeepsOneRetry(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS, streamNamed("u")}})
	a.fail[streamS] = errors.New("the store is down")
	engine.Register(a)
	_ = engine.RunOnce(ctx)
	if err := store.SaveCheckpoint(ctx, "reactor:a", 0); err != nil {
		t.Fatal(err)
	}
	_ = engine.RunOnce(ctx)
	rs, err := store.ReactionRetries(ctx)
	if err != nil || len(rs) != 1 || len(rs[0].Holds) != 2 {
		t.Fatalf("one retry holding both streams not applied: %+v %v", rs, err)
	}
}
