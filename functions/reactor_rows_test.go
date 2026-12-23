package functions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

const endOnCloseJS = `//@trigger reactor ClubClosed
//@rows memberships membershipId on MemberJoined MembershipEnded
//@dispatches membership/EndMembership

function project(event) {
  if (event.type === 'MembershipEnded') { return { delete: event.aggregateId }; }
  return { upsert: { key: event.aggregateId, fields: { clubId: event.data.clubId } } };
}

function reactTo(event, rows) {
  return rows.filter((r) => r.clubId === event.data.clubId)
    .map((r) => ({ aggregate: 'membership', id: r.membershipId, command: 'EndMembership', payload: {} }));
}
`

// A reactor's rows are those standing just before the triggering event, live:
// one command each, a member already gone or joining later left out, and a
// second delivery, after the rows have changed, repeats nothing.
func TestReactorRowsAreThoseBeforeTheTrigger(t *testing.T) {
	ctx := context.Background()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	add := func(aggregate, id string, seq int64, typ, data string) {
		t.Helper()
		if _, err := store.Append(ctx, aggregate, id, seq, []events.NewEvent{{Type: typ, Data: json.RawMessage(data)}}); err != nil {
			t.Fatal(err)
		}
	}
	add("membership", "m1", 0, "MemberJoined", `{"clubId":"c1"}`)
	add("membership", "m2", 0, "MemberJoined", `{"clubId":"c1"}`)
	add("membership", "m3", 0, "MemberJoined", `{"clubId":"c2"}`)
	add("membership", "m4", 0, "MemberJoined", `{"clubId":"c1"}`)
	add("membership", "m2", 1, "MembershipEnded", `{}`)
	add("club", "c1", 0, "ClubClosed", `{"clubId":"c1"}`)
	add("membership", "m5", 0, "MemberJoined", `{"clubId":"c1"}`)

	registry := decider.NewRegistry(store)
	registry.RegisterUntyped("membership", decider.Untyped{
		Initial: func() any { return nil },
		Evolve:  func(state any, _ events.Event) (any, error) { return state, nil },
		Decide: func(decider.Command, any, map[string]any) ([]events.NewEvent, error) {
			return []events.NewEvent{{Type: "MembershipEnded", Data: json.RawMessage(`{}`)}}, nil
		},
	})
	rt := NewGojaRuntime(nil)
	rt.SetRegistry(registry)
	spec, err := LoadReactorSource(rt, "endOnClose", endOnCloseJS)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := store.LoadStream(ctx, "club", "c1")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := spec.Apply(ctx, closed[0]); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]int{"m1": 2, "m2": 2, "m3": 1, "m4": 2, "m5": 1} {
		stream, err := store.LoadStream(ctx, "membership", id)
		if err != nil {
			t.Fatal(err)
		}
		if len(stream) != want {
			t.Errorf("%s has %d events, want %d", id, len(stream), want)
		}
	}
}

func TestRowsNeedAReactor(t *testing.T) {
	for _, bad := range []string{
		"//@rows memberships membershipId on MemberJoined\n",
		"//@trigger reactor ClubClosed\n//@rows memberships MemberJoined\n",
	} {
		if _, err := Declares("bad.js", bad); err == nil {
			t.Errorf("must be refused: %q", bad)
		}
	}
}
