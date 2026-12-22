package functions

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

// A JS reactor sets aside as a Go reactor does (v0.41.0): a reaction that
// keeps failing for any reason but its target's refusal is kept as a dead
// letter after the engine's retries, and the reactor goes on.
func TestAJSReactorSetsAsideAsAGoReactorDoes(t *testing.T) {
	var c consumers.Consumer = &ReactorSpec{Reactor: "offerHolding"}
	s, ok := c.(consumers.SetsAside)
	if !ok || !s.SetsAside() {
		t.Fatal("a JS reactor must set aside, or one failing reaction stops it")
	}
	if _, commits := c.(consumers.Committer); commits {
		t.Fatal("a reactor that commits its own position cannot be set aside")
	}
}

type grantState struct{}

// A JS reactor's reaction its target refuses ("offering does not exist")
// stays a refusal: no dead letter, and the next reaction to the same stream
// goes on (hub QUESTIONS GM4 (b)).
func TestAJSReactorsRefusedReactionKeepsNoLetterAndHoldsNothing(t *testing.T) {
	ctx := context.Background()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg := decider.NewRegistry(store)
	refused := 0
	decider.Register(reg, "offering", &decider.Decider[grantState]{
		InitialState: func() grantState { return grantState{} },
		Decide: func(cmd decider.Command, _ grantState) ([]events.NewEvent, error) {
			refused++
			return nil, errors.New("offering does not exist")
		},
		Evolve: func(s grantState, _ events.Event) (grantState, error) { return s, nil },
	})
	rt := NewGojaRuntime(nil)
	rt.SetStore(store)
	rt.SetRegistry(reg)
	spec := &ReactorSpec{
		Reactor:    "offerHolding",
		EventTypes: []string{"PurchaseRecorded"},
		Prog:       compile(t, `function reactTo(event) { return [{aggregate: "offering", id: "page", command: "GrantHolding", payload: {}}]; }`),
		runtime:    rt,
	}
	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	engine.Register(spec)
	for _, id := range []string{"p1", "p2"} {
		if _, err := store.Append(ctx, "purchase", id, 0, []events.NewEvent{{Type: "PurchaseRecorded", Data: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if letters, _ := store.DeadLetters(ctx, true); len(letters) != 0 {
		t.Fatalf("a refusal is no dead letter: %+v", letters)
	}
	if refused != 2 {
		t.Fatalf("both reactions reached the target, the second not held behind the first: %d", refused)
	}
}

// A JS reactor that throws is kept as a dead letter at once (a retry would
// repeat any outside call it made), said at WARN. Replaying that letter while
// it still throws returns the error, so the replay keeps the one letter;
// before, a second letter was written and the replay counted as done. Once
// mended, the replay applies.
func TestReplayingAJSReactorsLetterKeepsOneLetterUntilMended(t *testing.T) {
	ctx := context.Background()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var warned []string
	rt := NewGojaRuntime(nil)
	rt.SetWarn(func(msg string, _ ...any) { warned = append(warned, msg) })
	rt.SetStore(store)
	rt.SetRegistry(decider.NewRegistry(store))
	spec := &ReactorSpec{
		Reactor:    "enrich",
		EventTypes: []string{"OrderPlaced"},
		Prog:       compile(t, `function reactTo(event) { throw new Error("not mended"); }`),
		runtime:    rt,
	}
	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	engine.Register(spec)
	ev := events.Event{Position: 7, ID: "e1", Aggregate: "order", AggregateID: "o1",
		Sequence: 1, Type: "OrderPlaced", Data: json.RawMessage(`{}`)}

	if err := spec.Apply(ctx, ev); err != nil {
		t.Fatalf("the engine's own delivery: kept at once, so no error: %v", err)
	}
	letters, _ := store.DeadLetters(ctx, false)
	if len(letters) != 1 || letters[0].Consumer != "fn-reactor:enrich" {
		t.Fatalf("one letter for the reactor: %+v", letters)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "dead-lettered") {
		t.Fatalf("a dead letter is said at WARN: %v", warned)
	}

	if err := engine.Redeliver(ctx, "fn-reactor:enrich", ev); err == nil || !strings.Contains(err.Error(), "not mended") {
		t.Fatalf("a replay that still throws must say so: %v", err)
	}
	if letters, _ := store.DeadLetters(ctx, false); len(letters) != 1 {
		t.Fatalf("a failed replay must not write a second letter: %+v", letters)
	}

	spec.Prog = compile(t, `function reactTo(event) { return []; }`)
	if err := engine.Redeliver(ctx, "fn-reactor:enrich", ev); err != nil {
		t.Fatalf("the mended reactor's replay: %v", err)
	}
}
