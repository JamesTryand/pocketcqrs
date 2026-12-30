package functions

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dop251/goja"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// A field a function sets to undefined is left out of the event or command it
// returns, and one it sets to null is written as null: left out, a field stays
// as it was; given as null, it is cleared (eventmodelschema 6.9.0).
func TestUndefinedIsLeftOutAndNullIsKept(t *testing.T) {
	_, registry := deciderSetup(t)
	rt := NewGojaRuntime(nil)
	spec := mkDeciderSpec(t, rt, "item", `//@trigger decider item
//@handles ItemChanged
function initial() { return {}; }
function decide(command, state) {
  return [{ type: 'ItemChanged', data: { left: command.payload.left, shelf: command.payload.shelf, was: state.shelf } }];
}
function evolve(state, event) { return Object.assign({}, state, event.data); }
`, []string{"ItemChanged"}, nil)
	registry.RegisterUntyped(spec.Aggregate, spec.UntypedDecider())
	for _, c := range []struct{ payload, want string }{
		{`{"left":3,"shelf":"A"}`, `{"left":3,"shelf":"A"}`},
		{`{"shelf":"B"}`, `{"shelf":"B","was":"A"}`},
		{`{"left":null}`, `{"left":null,"was":"B"}`},
	} {
		appended, err := registry.HandleWithMeta(context.Background(), "item", "i1",
			decider.Command{Name: "ChangeItem", Payload: json.RawMessage(c.payload)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(appended[0].Data); got != c.want {
			t.Errorf("%s: recorded %s, want %s", c.payload, got, c.want)
		}
	}
}

func TestAReactorsUndefinedIsLeftOut(t *testing.T) {
	rt := NewGojaRuntime(nil)
	const one = "{ aggregate: 'a', id: 'i1', command: 'C', payload: { left: event.data.left, shelf: event.data.shelf, gone: event.data.gone } }"
	for _, returned := range []string{"[" + one + "]", one} {
		spec := &ReactorSpec{Reactor: "r", Prog: goja.MustCompile("r.js", "function reactTo(event) { return "+returned+"; }", true)}
		result, err := rt.runReactor(spec, events.Event{Type: "Changed", Data: json.RawMessage(`{"left":null,"shelf":"B"}`)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := normalizeDispatches(result)
		if err != nil || len(out) != 1 {
			t.Fatalf("%v, %d dispatches", err, len(out))
		}
		if got := string(out[0].Command.Payload); got != `{"left":null,"shelf":"B"}` {
			t.Errorf("sent %s", got)
		}
	}
}
