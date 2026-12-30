package scaffold

import "testing"

// unsetDomain: a press requested with or without a holding; a change that
// may leave the holding out; a payment that copies the press's holding (a
// state field) and the command's memo under the event's own name, and fixes
// its kind.
func unsetDomain() Domain {
	requested := Event{Name: "Requested", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "holding", Type: "text"}}}
	changed := Event{Name: "Changed", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "holding", Type: "text"}}}
	paid := Event{Name: "Paid", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "holding", Type: "text"}, {Name: "note", Type: "text"}, {Name: "kind", Type: "text"}}}
	return Domain{
		Aggregate: "press",
		Commands: []Command{
			{Name: "Request", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "holding", Type: "text"}}, Events: []Event{requested}},
			{Name: "Change", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "holding", Type: "text"}}, Events: []Event{changed}},
			{Name: "Pay", Fields: []Field{{Name: "checkoutId", Type: "text"}, {Name: "memo", Type: "text"}}, Events: []Event{paid},
				Outcomes: []Outcome{{Events: []string{"Paid"}, Set: map[string]map[string]any{"Paid": {
					"holding": SetRef{Side: "state", Field: "holding"},
					"note":    SetRef{Side: "command", Field: "memo"},
					"kind":    "single",
				}}}}},
		},
	}
}

const unsetBehaviour = `package press

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

func fold(t *testing.T, evs ...[2]string) State {
	t.Helper()
	s := State{}
	for _, e := range evs {
		var err error
		if s, err = Press().Evolve(s, events.Event{Type: e[0], Data: json.RawMessage(e[1])}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestUnsetStaysUnset(t *testing.T) {
	for _, c := range []struct {
		what, name, payload string
		s                   State
		want                map[string]any
	}{
		{"a field the command leaves out stays out", "Request", "{\"checkoutId\":\"c1\"}", State{},
			map[string]any{"checkoutId": "c1"}},
		{"a field the command gives empty is kept", "Request", "{\"checkoutId\":\"c1\",\"holding\":\"\"}", State{},
			map[string]any{"checkoutId": "c1", "holding": ""}},
		{"a field the command gives as null is written as null", "Request", "{\"checkoutId\":\"c1\",\"holding\":null}", State{},
			map[string]any{"checkoutId": "c1", "holding": nil}},
		{"a copy of a command field given as null is written as null", "Pay", "{\"checkoutId\":\"c1\",\"memo\":null}", State{Exists: true},
			map[string]any{"checkoutId": "c1", "note": nil, "kind": "single"}},
		{"copies of a state field never set and a command field not given stay out", "Pay", "{\"checkoutId\":\"c1\"}",
			fold(t, [2]string{"Requested", "{\"checkoutId\":\"c1\"}"}),
			map[string]any{"checkoutId": "c1", "kind": "single"}},
		{"copies of a state field set empty and a command field given are kept", "Pay", "{\"checkoutId\":\"c1\",\"memo\":\"m\"}",
			fold(t, [2]string{"Requested", "{\"checkoutId\":\"c1\",\"holding\":\"\"}"}),
			map[string]any{"checkoutId": "c1", "holding": "", "note": "m", "kind": "single"}},
		{"an event without a field leaves the folded value as it was", "Pay", "{\"checkoutId\":\"c1\"}",
			fold(t, [2]string{"Requested", "{\"checkoutId\":\"c1\",\"holding\":\"h1\"}"}, [2]string{"Changed", "{\"checkoutId\":\"c1\"}"}),
			map[string]any{"checkoutId": "c1", "holding": "h1", "kind": "single"}},
		{"an event that names a field as null clears it, and a copy of it says nothing", "Pay", "{\"checkoutId\":\"c1\"}",
			fold(t, [2]string{"Requested", "{\"checkoutId\":\"c1\",\"holding\":\"h1\"}"}, [2]string{"Changed", "{\"checkoutId\":\"c1\",\"holding\":null}"}),
			map[string]any{"checkoutId": "c1", "kind": "single"}},
	} {
		evs, err := Press().Decide(decider.Command{Name: c.name, Payload: json.RawMessage(c.payload)}, c.s)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if len(evs) != 1 {
			t.Fatalf("%s: %d events", c.what, len(evs))
		}
		var got map[string]any
		if err := json.Unmarshal(evs[0].Data, &got); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %s, want %v", c.what, evs[0].Data, c.want)
		}
	}
}
`

// A field nobody gave stays out of the Go target's events, as it does on
// the JS target (schema 6.4.0: unset stays unset): a command field left out,
// an outcome's copy of a state field no event set or of a command field not
// given; and an event without a field leaves the folded value as it was
// (the JS fold is Object.assign). Given empty, a value is kept.
func TestGoUnsetStaysUnset(t *testing.T) {
	runGeneratedGo(t, unsetDomain(), unsetBehaviour)
}

// An event with personal data is encoded by the registry, not by Decide: what
// nobody gave is left out there too, and what the command clears is null.
func TestGoUnsetStaysUnsetBesidePersonalData(t *testing.T) {
	fields := []Field{{Name: "personId", Type: "text"}, {Name: "email", Type: "text", PII: true, PIISubject: "personId"}, {Name: "visits", Type: "number"}}
	joined, moved := Event{Name: "Joined", Fields: fields}, Event{Name: "Moved", Fields: append([]Field{{Name: "town", Type: "text"}}, fields...)}
	runGeneratedGo(t, Domain{Aggregate: "person", Commands: []Command{
		{Name: "Join", Fields: fields, Events: []Event{joined}},
		{Name: "Move", Fields: fields, Events: []Event{moved}, Outcomes: []Outcome{{Events: []string{"Moved"}, Set: map[string]map[string]any{"Moved": {"town": "Leeds"}}}}},
	}}, `package person

import (
	"encoding/json"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
)

func TestLeftOut(t *testing.T) {
	for _, c := range []struct{ name, payload, want string }{
		{"Join", "{\"personId\":\"p1\"}", "{\"personId\":\"p1\"}"},
		{"Join", "{\"personId\":\"p1\",\"visits\":0}", "{\"personId\":\"p1\",\"visits\":0}"},
		{"Move", "{\"personId\":\"p1\",\"visits\":null}", "{\"personId\":\"p1\",\"town\":\"Leeds\",\"visits\":null}"},
	} {
		evs, err := Person().Decide(decider.Command{Name: c.name, Payload: json.RawMessage(c.payload)}, State{})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(evs[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		if data, err = evs[0].Trim(data); err != nil {
			t.Fatal(err)
		}
		if string(data) != c.want {
			t.Errorf("%s %s: recorded %s, want %s", c.name, c.payload, data, c.want)
		}
	}
}
`)
}
