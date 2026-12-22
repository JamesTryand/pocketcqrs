package consumers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// The venture hub's QUESTIONS GM4 (b), 2026-12-22: a reaction refused stays a
// refusal; a later reaction to a stream with a dead letter, or with an earlier
// reaction still being retried, waits behind it, so replaying in order
// recovers both. These consumers do what reactors.Dispatch does: ask Held
// before each reaction, and hold what is not yet applied when one fails.

var (
	streamS = events.Stream{Aggregate: "offering", ID: "s"}
	streamT = events.Stream{Aggregate: "offering", ID: "t"}
)

// reactorLike reacts to the events at the positions in targets, one reaction
// to each stream listed, in order.
type reactorLike struct {
	name    string
	targets map[int64][]events.Stream
	fail    map[events.Stream]error
	applied []string
}

func (r *reactorLike) Name() string    { return r.name }
func (r *reactorLike) IsEffect() bool  { return true }
func (r *reactorLike) SetsAside() bool { return true }
func (r *reactorLike) Apply(ctx context.Context, ev events.Event) error {
	streams := r.targets[ev.Position]
	for i, s := range streams {
		if err := Held(ctx, s, ev.Position); err != nil {
			return Hold(err, streams[i:])
		}
		if err := r.fail[s]; err != nil {
			return Hold(err, streams[i:])
		}
		r.applied = append(r.applied, fmt.Sprintf("%d:%s", ev.Position, s))
	}
	return nil
}

func reactor(name string, targets map[int64][]events.Stream) *reactorLike {
	return &reactorLike{name: "reactor:" + name, targets: targets, fail: map[events.Stream]error{}}
}

func eventAt(t *testing.T, store *events.Store, pos int64) events.Event {
	t.Helper()
	batch, err := store.Poll(context.Background(), pos-1, 1)
	if err != nil || len(batch) != 1 {
		t.Fatalf("event %d: %v %v", pos, batch, err)
	}
	return batch[0]
}

func TestALaterReactionToAStreamWithADeadLetterIsKeptBehindIt(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = erased{}
	b := reactor("b", map[int64][]events.Stream{2: {streamS}, 3: {streamT}})
	same := reactor("same", map[int64][]events.Stream{1: {streamS}})
	engine.Register(a)
	engine.Register(b)
	engine.Register(same)

	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	letters := pendingLetters(t, store)
	if len(letters) != 2 {
		t.Fatalf("a's letter and b's kept behind it: %+v", letters)
	}
	first, behind := letters[0], letters[1]
	if first.Consumer != "reactor:a" || len(first.Holds) != 1 || first.Holds[0] != streamS {
		t.Fatalf("a's letter holds its stream: %+v", first)
	}
	if behind.Consumer != "reactor:b" || behind.EventPos != 2 || !strings.Contains(behind.Error, fmt.Sprintf("#%d", first.ID)) {
		t.Fatalf("b's reaction to the same stream is kept behind a's, naming it: %+v", behind)
	}
	if behind.Attempts != 1 || len(behind.Holds) != 1 || behind.Holds[0] != streamS {
		t.Fatalf("kept at once, holding the stream for what comes after: %+v", behind)
	}
	if strings.Join(b.applied, ",") != "3:offering/t" {
		t.Fatalf("b goes on, and its reaction to another stream applies: %v", b.applied)
	}
	if strings.Join(same.applied, ",") != "1:offering/s" {
		t.Fatalf("a reaction from the same event never waits: %v", same.applied)
	}

	// replayed out of order, the later one says which to replay first
	if err := engine.Redeliver(ctx, "reactor:b", eventAt(t, store, 2)); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("#%d", first.ID)) {
		t.Fatalf("a replay before the letter ahead is refused, naming it: %v", err)
	}
	delete(a.fail, streamS) // mended
	if err := engine.Redeliver(ctx, "reactor:a", eventAt(t, store, 1)); err != nil {
		t.Fatal(err)
	}
	if err := store.ResolveDeadLetter(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Redeliver(ctx, "reactor:b", eventAt(t, store, 2)); err != nil {
		t.Fatalf("once the letter ahead is resolved, the later one goes: %v", err)
	}
	if got := strings.Join(append(a.applied, b.applied...), ","); got != "1:offering/s,3:offering/t,2:offering/s" {
		t.Fatalf("applied: %s", got)
	}
}

func TestALaterReactionWaitsBehindOneStillBeingRetriedThenGoes(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = errors.New("key service unreachable")
	b := reactor("b", map[int64][]events.Stream{2: {streamS}})
	engine.Register(a)
	engine.Register(b)

	_ = engine.RunOnce(ctx)
	if len(pendingLetters(t, store)) != 0 || len(b.applied) != 0 {
		t.Fatalf("b waits, nothing kept: %v", b.applied)
	}
	for _, s := range engine.Status() {
		if s.Name == "reactor:b" && s.State != Blocked {
			t.Fatalf("a waiting reactor reports blocked: %+v", s)
		}
	}
	*now = now.Add(30 * time.Minute)
	delete(a.fail, streamS) // mended within the hour
	_ = engine.RunOnce(ctx)
	_ = engine.RunOnce(ctx)
	if strings.Join(a.applied, ",") != "1:offering/s" || strings.Join(b.applied, ",") != "2:offering/s" {
		t.Fatalf("a then b: %v %v", a.applied, b.applied)
	}
	if len(pendingLetters(t, store)) != 0 {
		t.Fatal("nothing kept")
	}
}

func TestAWaitingReactionIsKeptBehindTheOneAheadOnceThatIsKept(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = errors.New("key service unreachable")
	b := reactor("b", map[int64][]events.Stream{2: {streamS}})
	engine.Register(a)
	engine.Register(b)

	for i := 0; i < 7; i++ {
		_ = engine.RunOnce(ctx)
		*now = now.Add(8 * time.Minute) // to 56 minutes, under a's hour
	}
	if n := len(pendingLetters(t, store)); n != 0 || len(b.applied) != 0 {
		t.Fatalf("nothing kept or applied before a's hour: %d %v", n, b.applied)
	}
	*now = now.Add(10 * time.Minute)
	_ = engine.RunOnce(ctx)
	*now = now.Add(10 * time.Minute) // past b's gap
	_ = engine.RunOnce(ctx)
	letters := pendingLetters(t, store)
	if len(letters) != 2 || letters[0].Consumer != "reactor:a" || letters[1].Consumer != "reactor:b" {
		t.Fatalf("a kept after its hour, then b behind it: %+v", letters)
	}
	if letters[1].Attempts != 1 || !strings.Contains(letters[1].Error, fmt.Sprintf("#%d", letters[0].ID)) {
		t.Fatalf("b's waits counted no attempts, and it names the letter ahead: %+v", letters[1])
	}
}

func TestWaitingStartsNoRetryTime(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = errors.New("key service unreachable")
	b := reactor("b", map[int64][]events.Stream{2: {streamS}})
	engine.Register(a)
	engine.Register(b)

	for i := 0; i < 5; i++ { // b waits behind a for 40 minutes
		_ = engine.RunOnce(ctx)
		*now = now.Add(8 * time.Minute)
	}
	delete(a.fail, streamS)                                   // a mended: it applies
	b.fail[streamS] = errors.New("the stream would not load") // and now b fails on its own
	for i := 0; i < 10; i++ { // 50 more minutes: 90 since b began to wait, 50 since it began to fail
		_ = engine.RunOnce(ctx)
		*now = now.Add(5 * time.Minute)
	}
	if strings.Join(a.applied, ",") != "1:offering/s" {
		t.Fatalf("a applied once mended: %v", a.applied)
	}
	if n := len(pendingLetters(t, store)); n != 0 {
		t.Fatalf("b's hour starts at its own first failure, not when it began to wait: %d kept", n)
	}
	for i := 0; i < 3; i++ {
		*now = now.Add(5 * time.Minute)
		_ = engine.RunOnce(ctx)
	}
	if letters := pendingLetters(t, store); len(letters) != 1 || letters[0].Consumer != "reactor:b" {
		t.Fatalf("b kept an hour after its own first failure: %+v", letters)
	}
}

func TestTheHoldIsReadFromTheStoreAfterARestartAndADismissalLiftsIt(t *testing.T) {
	ctx := context.Background()
	var dir string
	store := openStore(t, &dir)
	t.Cleanup(func() { store.Close() })
	appendOne(t, store, "t1")
	first := NewEngine(store, nil)
	first.DeadLetters = store
	a := reactor("a", map[int64][]events.Stream{1: {streamS}})
	a.fail[streamS] = erased{}
	first.Register(a)
	if err := first.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	held := pendingLetters(t, store)
	if len(held) != 1 {
		t.Fatalf("a's letter: %+v", held)
	}

	// a restart: a new engine knows nothing in memory, the store holds it
	appendOne(t, store, "t2")
	restarted := NewEngine(store, nil)
	restarted.DeadLetters = store
	b := reactor("b", map[int64][]events.Stream{2: {streamS}, 3: {streamS}})
	restarted.Register(b)
	if err := restarted.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if letters := pendingLetters(t, store); len(letters) != 2 || letters[1].EventPos != 2 {
		t.Fatalf("after a restart, b's reaction is still kept behind a's: %+v", letters)
	}

	// dismissed by another process: the hold lifts for what comes next
	other := openStore(t, &dir)
	defer other.Close()
	for _, dl := range pendingLetters(t, other) {
		if err := other.ResolveDeadLetter(ctx, dl.ID); err != nil {
			t.Fatal(err)
		}
	}
	appendOne(t, store, "t3")
	if err := restarted.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(b.applied, ",") != "3:offering/s" {
		t.Fatalf("once both are dismissed elsewhere, b's next reaction applies: %v", b.applied)
	}
}
