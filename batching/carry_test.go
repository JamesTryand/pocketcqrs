package batching

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

type tally struct{ N int }

func tallyDecider() *decider.Decider[tally] {
	return &decider.Decider[tally]{
		InitialState: func() tally { return tally{} },
		StateVersion: "1",
		Continues:    map[string]string{"Open": "previousId"},
		CarriesTo:    map[string]string{"Closed": "nextId"},
		Decide: func(cmd decider.Command, s tally) ([]events.NewEvent, error) {
			types := map[string]string{"Add": "Added", "Open": "Opened", "Close": "Closed"}
			return []events.NewEvent{{Type: types[cmd.Name], Data: cmd.Payload}}, nil
		},
		Evolve: func(s tally, ev events.Event) (tally, error) {
			if ev.Type == "Added" {
				s.N++
			}
			return s, nil
		},
	}
}

// Everything a handover does may land in one window, before any of it is
// stored: each command must see what the ones before it decided.
func TestOneWindowOpensClosesAndGoesOn(t *testing.T) {
	store, _, registry, w := setup(t)
	decider.Register(registry, "tally", tallyDecider())
	ctx := context.Background()
	send := func(id, name, payload string) <-chan Outcome {
		t.Helper()
		_, wait, err := w.Enqueue(ctx, "tally", id, name, json.RawMessage(payload), metaNow())
		if err != nil {
			t.Fatal(err)
		}
		return wait
	}
	accepted := []<-chan Outcome{
		send("a", "Add", "{}"),
		send("b", "Open", `{"previousId":"a"}`),
		send("b", "Add", "{}"),
		send("a", "Add", "{}"),
		send("a", "Close", `{"nextId":"b"}`),
		send("b", "Add", "{}"),
	}
	again := send("c", "Open", `{"previousId":"a"}`)
	closed := send("a", "Add", "{}")

	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for i, wait := range accepted {
		select {
		case o := <-wait:
			if o.Err != nil {
				t.Fatalf("command %d: %v", i, o.Err)
			}
		default:
			t.Fatalf("command %d was not committed", i)
		}
	}
	if o := <-again; !decider.IsRejection(o.Err) || !strings.Contains(o.Err.Error(), "already continued by") {
		t.Fatalf("a second continuation: %+v", o)
	}
	if o := <-closed; !decider.IsRejection(o.Err) || !strings.Contains(o.Err.Error(), "is closed") {
		t.Fatalf("a command to the closed stream: %+v", o)
	}

	stream, err := store.LoadStream(ctx, "tally", "b")
	if err != nil {
		t.Fatal(err)
	}
	var carried events.CarriedState
	if len(stream) != 4 || !events.IsCarriedState(stream[0]) || json.Unmarshal(stream[0].Data, &carried) != nil {
		t.Fatalf("stream b: %+v", stream)
	}
	if string(carried.State) != `{"N":2}` || carried.From != "a" || carried.FromSequence != 3 {
		t.Fatalf("carried %s from %s#%d", carried.State, carried.From, carried.FromSequence)
	}
}
