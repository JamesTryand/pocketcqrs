package reactors

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

var clubRows = ForEach{
	Key: "membershipId", Events: []string{"MemberJoined", "MemberPaused", "MembershipEnded"},
	Copies: []string{"MemberJoined"}, Removes: []string{"MembershipEnded"},
	Sets:   map[string]map[string]any{"MemberPaused": {"status": "paused"}, "MemberJoined": {"status": "active"}},
	Fields: []string{"clubId"}, Match: [][2]string{{"clubId", "clubId"}, {"status", "status"}},
	Aggregate: "membership", ID: "membershipId", Command: "EndMembership",
	FromRow: []string{"membershipId"}, FromEvent: []string{"reason"},
}

type endOnClose struct{}

func (endOnClose) Name() string                  { return "endOnClose" }
func (endOnClose) React(events.Event) []Reaction { return nil }
func (endOnClose) Triggers(ev events.Event) bool { return ev.Type == "ClubClosed" }
func (endOnClose) RowEvents() []string           { return clubRows.Events }
func (endOnClose) ReactOver(ev events.Event, history []events.Event) ([]Reaction, error) {
	return clubRows.Reactions(ev, history)
}

// Through the engine's consumer: the rows standing just before the trigger,
// by the read model's rules (copied, set by an event, removed); one joined
// later is left out, and a second delivery repeats nothing.
func TestForEachThroughTheConsumer(t *testing.T) {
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
	for id, club := range map[string]string{"m1": "c1", "m2": "c1", "m3": "c2", "m4": "c1"} {
		add("membership", id, 0, "MemberJoined", `{"clubId":"`+club+`"}`)
	}
	add("membership", "m2", 1, "MembershipEnded", `{}`)
	add("membership", "m4", 1, "MemberPaused", `{}`)
	add("club", "c1", 0, "ClubClosed", `{"clubId":"c1","status":"active","reason":"no room"}`)
	add("membership", "m5", 0, "MemberJoined", `{"clubId":"c1"}`)

	registry := decider.NewRegistry(store)
	registry.RegisterUntyped("membership", decider.Untyped{
		Initial: func() any { return nil },
		Evolve:  func(state any, _ events.Event) (any, error) { return state, nil },
		Decide: func(c decider.Command, _ any, _ map[string]any) ([]events.NewEvent, error) {
			return []events.NewEvent{{Type: "MembershipEnded", Data: c.Payload}}, nil
		},
	})
	closed, err := store.LoadStream(ctx, "club", "c1")
	if err != nil {
		t.Fatal(err)
	}
	c := AsConsumer(endOnClose{}, registry, nil, nil)
	for range 2 {
		if err := c.Apply(ctx, closed[0]); err != nil {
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
		if id == "m1" && string(stream[1].Data) != `{"membershipId":"m1","reason":"no room"}` {
			t.Errorf("m1 was sent %s", stream[1].Data)
		}
	}
}

// rowKeyField: the event names its row, and one that can't is an error, not
// a row keyed by nothing.
func TestForEachRowKeyField(t *testing.T) {
	f := ForEach{Key: "seat", RowKeyField: "seat", Events: []string{"SeatHeld"}, Copies: []string{"SeatHeld"},
		Fields: []string{"show"}, Match: [][2]string{{"show", "show"}}, Aggregate: "seat", ID: "seat", Command: "FreeSeat"}
	trigger := events.Event{Type: "ShowCancelled", Data: json.RawMessage(`{"show":7}`)}
	got, err := f.Reactions(trigger, []events.Event{
		{Type: "SeatHeld", AggregateID: "ledger", Data: json.RawMessage(`{"seat":"a2","show":7.0}`)},
		{Type: "SeatHeld", AggregateID: "ledger", Data: json.RawMessage(`{"seat":"a1","show":7}`)},
		{Type: "SeatHeld", AggregateID: "ledger", Data: json.RawMessage(`{"seat":"b1","show":8}`)},
	})
	if err != nil || len(got) != 2 || got[0].ID != "a1" || got[1].ID != "a2" {
		t.Errorf("want a1 then a2, got %+v %v", got, err)
	}
	if _, err := f.Reactions(trigger, []events.Event{{Type: "SeatHeld", Data: json.RawMessage(`{"show":7}`)}}); err == nil {
		t.Error("an event that names no row must be an error")
	}
}

// Several fields name the row together (schema 6.7.0): two rows that share one
// of them are two rows, and an event without one of them is an error.
func TestForEachRowKeyFields(t *testing.T) {
	f := ForEach{Key: "heldId", RowKeyFields: []string{"hall", "seat"}, Events: []string{"SeatHeld", "SeatFreed"},
		Copies: []string{"SeatHeld"}, Removes: []string{"SeatFreed"}, Fields: []string{"show"}, Match: [][2]string{{"show", "show"}},
		Aggregate: "seat", ID: "heldId", Command: "FreeSeat"}
	trigger := events.Event{Type: "ShowCancelled", Data: json.RawMessage(`{"show":7}`)}
	got, err := f.Reactions(trigger, []events.Event{
		{Type: "SeatHeld", Data: json.RawMessage(`{"hall":"north","seat":"a1","show":7}`)},
		{Type: "SeatHeld", Data: json.RawMessage(`{"hall":"south","seat":"a1","show":7}`)},
		{Type: "SeatHeld", Data: json.RawMessage(`{"hall":"south:a","seat":"1","show":7}`)},
		{Type: "SeatFreed", Data: json.RawMessage(`{"hall":"north","seat":"a1"}`)},
	})
	if err != nil || len(got) != 2 || got[0].ID != "south%3Aa:1" || got[1].ID != "south:a1" {
		t.Errorf("want south%%3Aa:1 then south:a1, got %+v %v", got, err)
	}
	if _, err := f.Reactions(trigger, []events.Event{{Type: "SeatHeld", Data: json.RawMessage(`{"hall":"north","show":7}`)}}); err == nil {
		t.Error("an event that names no row must be an error")
	}
}

// A null the trigger says is passed on, as a plain automation passes it: it
// clears (schema 6.9.0). A field the trigger leaves out, or a row has no value
// for, says nothing.
func TestForEachPassesOnANull(t *testing.T) {
	f := clubRows
	f.Sets, f.Match, f.Fields, f.FromRow = nil, [][2]string{{"clubId", "clubId"}}, []string{"clubId", "seat"}, []string{"seat"}
	joined := []events.Event{{Type: "MemberJoined", AggregateID: "m1", Data: json.RawMessage(`{"clubId":"c1","seat":null}`)}}
	for closed, want := range map[string]string{`{"clubId":"c1","reason":null}`: `{"reason":null}`, `{"clubId":"c1"}`: `{}`} {
		out, err := f.Reactions(events.Event{Type: "ClubClosed", Data: json.RawMessage(closed)}, joined)
		if err != nil || len(out) != 1 {
			t.Fatalf("%v, %d reactions", err, len(out))
		}
		if got := string(out[0].Command.Payload); got != want {
			t.Errorf("%s: sent %s, want %s", closed, got, want)
		}
	}
}
