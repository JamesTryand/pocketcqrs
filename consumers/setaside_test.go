package consumers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// A consumer that sets aside (a reactor) has an event that keeps failing
// retried with growing gaps, then kept as a dead letter, and goes on; one
// whose failure is permanent (an erased subject) is kept at once; a
// projection never is (the venture hub's QUESTIONS GM1, 2026-12-22). The
// clock is the engine's own, moved by hand: no test here sleeps.

// asideConsumer is reactor-shaped: an effect (its position is saved per
// event) that sets aside. It fails on failAt with err, and records each try.
type asideConsumer struct {
	name    string
	failAt  int64
	err     error
	tries   map[int64]int
	applied []int64
}

func newAside(failAt int64, err error) *asideConsumer {
	return &asideConsumer{name: "reactor:grant", failAt: failAt, err: err, tries: map[int64]int{}}
}

func (a *asideConsumer) Name() string    { return a.name }
func (a *asideConsumer) IsEffect() bool  { return true }
func (a *asideConsumer) SetsAside() bool { return true }
func (a *asideConsumer) Apply(_ context.Context, ev events.Event) error {
	a.tries[ev.Position]++
	if ev.Position == a.failAt && a.err != nil {
		return a.err
	}
	a.applied = append(a.applied, ev.Position)
	return nil
}

type erased struct{}

func (erased) Error() string   { return "data subject \"s1\" has been erased" }
func (erased) Permanent() bool { return true }

// asideEngine is an engine over a store of three events whose clock starts
// two days after they were written, so an event's age can never pass for
// how long it has been retried.
func asideEngine(t *testing.T) (*events.Store, *Engine, *time.Time) {
	t.Helper()
	var dir string
	store := openStore(t, &dir)
	t.Cleanup(func() { store.Close() })
	for _, id := range []string{"t1", "t2", "t3"} {
		appendOne(t, store, id)
	}
	engine := NewEngine(store, nil)
	engine.DeadLetters = store
	engine.RetryFor = time.Hour
	now := time.Now().Add(48 * time.Hour)
	engine.now = func() time.Time { return now }
	return store, engine, &now
}

func pendingLetters(t *testing.T, store *events.Store) []events.DeadLetter {
	t.Helper()
	open, err := store.DeadLetters(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return open
}

func TestAFailingReactionIsRetriedWithGrowingGapsThenKeptAsADeadLetter(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	c := newAside(2, errors.New("the key service is down"))
	engine.Register(c)

	// the first try fails: nothing kept, although the event is two days old
	// (the time counts from the first failed try), and the consumer goes on
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatalf("a failing reaction stops nothing: %v", err)
	}
	if got := pendingLetters(t, store); len(got) != 0 {
		t.Fatalf("kept after one try: %+v", got)
	}
	if len(c.applied) != 2 || c.applied[1] != 3 {
		t.Fatalf("the event after it applied at once: %v", c.applied)
	}
	// within the gap the pass skips it: no try, no error
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatalf("a pass inside the gap: %v", err)
	}
	if c.tries[2] != 1 {
		t.Fatalf("tried %d times inside the first gap, want 1", c.tries[2])
	}
	// the gaps grow: 1s, then 2s
	*now = now.Add(time.Second)
	_ = engine.RunOnce(ctx)
	*now = now.Add(time.Second)
	_ = engine.RunOnce(ctx)
	if c.tries[2] != 2 {
		t.Fatalf("tried %d times one second into a two-second gap, want 2", c.tries[2])
	}
	*now = now.Add(time.Second)
	_ = engine.RunOnce(ctx)
	if c.tries[2] != 3 {
		t.Fatalf("tried %d times after the second gap, want 3", c.tries[2])
	}
	if s := only(t, engine); s.State != Current || *s.Checkpoint != 3 {
		t.Fatalf("while retrying: %+v, want current at 3", s)
	}

	// an hour after the first try it is kept
	*now = now.Add(time.Hour)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatalf("the pass that keeps it: %v", err)
	}
	letters := pendingLetters(t, store)
	if len(letters) != 1 || letters[0].Consumer != "reactor:grant" || letters[0].EventPos != 2 ||
		letters[0].Attempts != 4 || !strings.Contains(letters[0].Error, "key service is down") {
		t.Fatalf("dead letters %+v, want position 2 of reactor:grant with its error", letters)
	}
	if len(c.applied) != 2 || c.applied[0] != 1 || c.applied[1] != 3 {
		t.Fatalf("applied %v, want [1 3]", c.applied)
	}
	if s := only(t, engine); s.State != Current || *s.Checkpoint != 3 {
		t.Fatalf("after keeping it: %+v, want current at 3", s)
	}
	pos, err := store.Checkpoint(ctx, "reactor:grant")
	if err != nil || pos != 3 {
		t.Fatalf("saved position %d (%v), want 3", pos, err)
	}
}

func TestAPermanentFailureIsKeptAtOnce(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	c := newAside(2, &wrapped{erased{}})
	engine.Register(c)

	if err := engine.RunOnce(ctx); err != nil {
		t.Fatalf("an erased subject must not block the reactor: %v", err)
	}
	if got := pendingLetters(t, store); len(got) != 1 || c.tries[2] != 1 {
		t.Fatalf("letters %+v after %d tries, want one after one", got, c.tries[2])
	}
	if len(c.applied) != 2 {
		t.Fatalf("applied %v, want the events either side", c.applied)
	}
}

// wrapped hides the permanent error one level down, as the registry wraps a
// protect failure.
type wrapped struct{ err error }

func (w *wrapped) Error() string { return "decider: protect customer/c1: " + w.err.Error() }
func (w *wrapped) Unwrap() error { return w.err }

func TestAProjectionIsNeverSetAside(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	tries := 0
	engine.Register(&projectionLike{funcConsumer{name: "orders", fn: func(ev events.Event) error {
		if ev.Position == 2 {
			tries++
			return &wrapped{erased{}}
		}
		return nil
	}}})

	for i := 0; i < 3; i++ {
		if err := engine.RunOnce(ctx); err == nil {
			t.Fatal("a projection's failing event must block it")
		}
		*now = now.Add(2 * time.Hour)
	}
	if got := pendingLetters(t, store); len(got) != 0 {
		t.Fatalf("a projection's event was kept aside: %+v", got)
	}
	if tries != 3 {
		t.Fatalf("a projection is retried every pass, with no gaps: %d tries in 3 passes", tries)
	}
}

func TestWithNoDeadLetterStoreTheEventIsRetriedEveryPass(t *testing.T) {
	ctx := context.Background()
	store, engine, now := asideEngine(t)
	engine.DeadLetters = nil
	c := newAside(2, &wrapped{erased{}})
	engine.Register(c)

	for i := 0; i < 3; i++ {
		_ = engine.RunOnce(ctx)
		*now = now.Add(2 * time.Hour)
	}
	if got := pendingLetters(t, store); len(got) != 0 || c.tries[2] != 3 || len(c.applied) != 1 {
		t.Fatalf("letters %+v, tries %d, applied %v: want none, 3, [1]", got, c.tries[2], c.applied)
	}
}

// failingSink reads as the store does, and can write nothing.
type failingSink struct{ *events.Store }

func (failingSink) SaveReactionRetry(context.Context, events.ReactionRetry) (int64, error) {
	return 0, errors.New("disk full")
}

func (failingSink) KeepReactionRetry(context.Context, string, events.Event, int64, error, []events.Stream) (int64, error) {
	return 0, errors.New("disk full")
}

func TestADeadLetterThatCannotBeWrittenKeepsTheEventRetried(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	engine.DeadLetters = failingSink{store}
	c := newAside(2, &wrapped{erased{}})
	engine.Register(c)

	err := engine.RunOnce(ctx)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("got %v, want the failed dead letter named", err)
	}
	if s := only(t, engine); s.State != Blocked || *s.Checkpoint != 1 {
		t.Fatalf("%+v: an event not kept must not be passed", s)
	}
}

func TestRedeliverReplaysADeadLetterThroughItsConsumer(t *testing.T) {
	ctx := context.Background()
	store, engine, _ := asideEngine(t)
	c := newAside(2, &wrapped{erased{}})
	engine.Register(c)
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	letter := pendingLetters(t, store)[0]

	if err := engine.Redeliver(ctx, "reactor:grant", letter.Event); err == nil {
		t.Fatal("a replay that still fails must say so")
	}
	c.err = nil // the cause is mended
	if err := engine.Redeliver(ctx, "reactor:grant", letter.Event); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if last := c.applied[len(c.applied)-1]; last != 2 {
		t.Fatalf("applied %v, want position 2 last", c.applied)
	}
	if pos, _ := store.Checkpoint(ctx, "reactor:grant"); pos != 3 {
		t.Fatalf("a replay moved the position to %d", pos)
	}

	if err := engine.Redeliver(ctx, "reactor:gone", letter.Event); !errors.Is(err, ErrNoConsumer) {
		t.Fatalf("no such consumer: got %v", err)
	}
	engine.Register(&funcConsumer{name: "orders", fn: func(events.Event) error { return nil }})
	if err := engine.Redeliver(ctx, "orders", letter.Event); err == nil {
		t.Fatal("a consumer that does not set aside has no dead letters to replay")
	}
}
