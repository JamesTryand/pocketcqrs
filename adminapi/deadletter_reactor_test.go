package adminapi

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
)

// replayable is a reactor-shaped consumer (it sets aside) whose cause can be
// mended between tries.
type replayable struct {
	fail bool
	seen []int64
}

func (r *replayable) Name() string    { return "reactor:grant" }
func (r *replayable) IsEffect() bool  { return true }
func (r *replayable) SetsAside() bool { return true }

// plain runs here and keeps no letters to replay, as the outbound caller's
// consumer.
type plain struct{}

func (plain) Name() string                                  { return "extcall:notify" }
func (plain) IsEffect() bool                                { return true }
func (plain) Apply(_ context.Context, _ events.Event) error { return nil }

func (r *replayable) Apply(_ context.Context, ev events.Event) error {
	if r.fail {
		return errors.New("still failing")
	}
	r.seen = append(r.seen, ev.Position)
	return nil
}

// TestRetryDeadLettersReplaysAReactorsLetterThroughTheEngine: a reactor's
// dead letter (v0.41.0) is replayed through the engine's consumer of that
// name, by the same adjudication as an effect function's; a host with no
// function runtime still replays it; a letter whose consumer does not run
// here is left as it was, its own cause and attempts kept.
func TestRetryDeadLettersReplaysAReactorsLetterThroughTheEngine(t *testing.T) {
	ctx := context.Background()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ev := events.Event{Position: 7, ID: "e1", Aggregate: "purchase", AggregateID: "p1", Sequence: 1, Type: "PaymentRecorded"}
	for _, consumer := range []string{"reactor:grant", "reactor:gone", "extcall:notify"} {
		if err := store.AddDeadLetter(ctx, consumer, ev, errors.New("boom")); err != nil {
			t.Fatal(err)
		}
	}
	engine := consumers.NewEngine(store, nil)
	r := &replayable{fail: true}
	engine.Register(r)
	engine.Register(plain{})
	s := &State{Store: store, Engine: engine} // no FnRuntime: a Go host's reactors alone

	pending, err := store.DeadLetters(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	results, err := s.RetryDeadLetters(ctx, pending)
	if err != nil {
		t.Fatalf("a batch of reactor letters needs no function runtime: %v", err)
	}
	if results[0].Resolved || results[0].Attempts != 2 || !strings.Contains(results[0].Error, "still failing") {
		t.Fatalf("a replay that still fails stays: %+v", results[0])
	}

	r.fail = false // the cause is mended
	pending, _ = store.DeadLetters(ctx, false)
	results, err = s.RetryDeadLetters(ctx, pending)
	if err != nil {
		t.Fatal(err)
	}
	byConsumer := map[string]DeadLetterResult{}
	for _, res := range results {
		byConsumer[res.Consumer] = res
	}
	if got := byConsumer["reactor:grant"]; !got.Resolved || len(r.seen) != 1 || r.seen[0] != 7 {
		t.Fatalf("the mended reactor's letter: %+v, seen %v", got, r.seen)
	}
	if got := byConsumer["reactor:gone"]; got.Resolved || !got.NotReplayed || got.Attempts != 1 || !strings.Contains(got.Error, "no consumer") {
		t.Fatalf("a letter whose reactor does not run here: %+v", got)
	}
	if got := byConsumer["extcall:notify"]; got.Resolved || !got.NotReplayed || got.Attempts != 1 || !strings.Contains(got.Error, "does not set events aside") {
		t.Fatalf("a letter whose consumer runs here and keeps no letters to replay: %+v", got)
	}
	left, _ := store.DeadLetters(ctx, false)
	if len(left) != 2 {
		t.Fatalf("left as they were: %+v", left)
	}
	for _, dl := range left {
		if dl.Attempts != 1 || dl.Error != "boom" {
			t.Fatalf("left as it was, its own cause kept: %+v", dl)
		}
	}
}
