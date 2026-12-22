package reactors

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// targetDispatcher answers each target with its own error (nil: applied).
type targetDispatcher struct {
	errs    map[string]error
	applied []string
}

func (d *targetDispatcher) HandleWithMeta(_ context.Context, aggregate, id string, _ decider.Command, _ map[string]any) ([]events.Event, error) {
	target := aggregate + "/" + id
	if err := d.errs[target]; err != nil {
		return nil, err
	}
	d.applied = append(d.applied, target)
	return nil, nil
}

type permanentErr struct{}

func (permanentErr) Error() string   { return "data subject \"s1\" has been erased" }
func (permanentErr) Permanent() bool { return true }

// fixed reacts to the event at each position with the reactions listed.
type fixed struct {
	name string
	at   map[int64][]Reaction
}

func (f fixed) Name() string                    { return f.name }
func (f fixed) React(ev events.Event) []Reaction { return f.at[ev.Position] }

// through is a reactor's consumer dispatching to d, as AsConsumer does to a
// registry.
type throughConsumer struct {
	r Reactor
	d Dispatcher
}

func through(r Reactor, d Dispatcher) consumers.Consumer { return &throughConsumer{r: r, d: d} }

func (c *throughConsumer) Name() string    { return "reactor:" + c.r.Name() }
func (c *throughConsumer) IsEffect() bool  { return true }
func (c *throughConsumer) SetsAside() bool { return true }
func (c *throughConsumer) Apply(ctx context.Context, ev events.Event) error {
	return Dispatch(ctx, c.d, c.r.Name(), ev, c.r.React(ev), nil, nil)
}

func to(aggregate, id string) Reaction {
	return Reaction{Aggregate: aggregate, ID: id, Command: decider.Command{Name: "Grant", Payload: json.RawMessage(`{}`)}}
}

func holdsStore(t *testing.T, n int) *events.Store {
	t.Helper()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for i := 0; i < n; i++ {
		if _, err := store.Append(context.Background(), "purchase", "p"+string(rune('1'+i)), 0,
			[]events.NewEvent{{Type: "PurchaseRecorded", Data: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// A failing reaction holds its own stream and those of the reactions after
// it, never one already applied: a later reaction to that one goes on.
func TestAFailedEventHoldsOnlyTheStreamsNotYetApplied(t *testing.T) {
	ctx := context.Background()
	store := holdsStore(t, 3)
	d := &targetDispatcher{errs: map[string]error{"offering/s": permanentErr{}}}
	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	engine.Register(through(fixed{name: "x", at: map[int64][]Reaction{1: {to("offering", "t"), to("offering", "s"), to("offering", "u")}}}, d))
	engine.Register(through(fixed{name: "y", at: map[int64][]Reaction{2: {to("offering", "t")}, 3: {to("offering", "u")}}}, d))
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	letters, _ := store.DeadLetters(ctx, false)
	if len(letters) != 2 {
		t.Fatalf("x's letter and y's reaction to u behind it: %+v", letters)
	}
	var held []string
	for _, h := range letters[0].Holds {
		held = append(held, h.String())
	}
	if strings.Join(held, ",") != "offering/s,offering/u" {
		t.Fatalf("x holds the failed reaction's stream and the one after it, not t, which applied: %v", held)
	}
	if letters[1].EventPos != 3 {
		t.Fatalf("y's reaction to u waits behind x: %+v", letters[1])
	}
	if strings.Join(d.applied, ",") != "offering/t,offering/t" {
		t.Fatalf("y's reaction to t, already applied by x, goes on: %v", d.applied)
	}
}

// A refusal, "does not exist" included, stays a refusal: logged and passed,
// no dead letter, and the stream holds nothing back.
func TestARefusalKeepsNoLetterAndHoldsNothing(t *testing.T) {
	ctx := context.Background()
	store := holdsStore(t, 2)
	d := &targetDispatcher{errs: map[string]error{"offering/s": &decider.RejectionError{Err: errors.New("offering does not exist")}}}
	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	engine.Register(through(fixed{name: "x", at: map[int64][]Reaction{1: {to("offering", "s")}}}, d))
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	delete(d.errs, "offering/s")
	engine.Register(through(fixed{name: "y", at: map[int64][]Reaction{2: {to("offering", "s")}}}, d))
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if letters, _ := store.DeadLetters(ctx, true); len(letters) != 0 {
		t.Fatalf("a refusal is no dead letter: %+v", letters)
	}
	if strings.Join(d.applied, ",") != "offering/s" {
		t.Fatalf("the later reaction to the refused stream applies: %v", d.applied)
	}
}
