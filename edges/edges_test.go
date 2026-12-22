package edges

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jamestryand/pocketcqrs/events"
)

var out = []Out{{EventType: "ContactCaptured", System: "personal-data", Event: "contact-captured", Version: 1,
	Fields: []string{"contactId", "siteId"}}}

var in = In{ID: "contact-starts-lead", FromSystem: "personal-data", FromEvent: "contact-captured", FromVersion: 1,
	Aggregate: "lead", Command: "StartLead", TargetField: "contactId",
	Fields: map[string]string{"leadId": "contactId", "siteId": "siteId"}}

// What a sender publishes is only what some edge maps: the address stays.
func TestPublishSendsOnlyTheMappedFields(t *testing.T) {
	ev := events.Event{ID: "ev-1", Type: "ContactCaptured",
		Data: json.RawMessage(`{"contactId":"c-1","siteId":"hugo-demo","email":"a@example.org","name":"A"}`)}
	m, ok, err := Publish(out, ev)
	if err != nil || !ok {
		t.Fatalf("not published: %v", err)
	}
	if _, leaked := m.Data["email"]; leaked || len(m.Data) != 2 {
		t.Fatalf("published %v: only contactId and siteId may leave", m.Data)
	}
	if m.ID != "ev-1" || m.Event != "contact-captured" || m.Version != 1 || m.CorrelationID != "ev-1" {
		t.Errorf("the message is %+v", m)
	}
	if _, ok, _ := Publish(out, events.Event{Type: "ContactConfirmed", Data: json.RawMessage(`{}`)}); ok {
		t.Error("an event no edge starts from was published")
	}
}

// The receiver's command goes to the stream the target field names, with the
// mapped fields.
func TestTranslateMakesTheCommand(t *testing.T) {
	m := Message{ID: "ev-1", System: "personal-data", Event: "contact-captured", Version: 1,
		Data: map[string]any{"contactId": "c-1", "siteId": "hugo-demo"}}
	if got := Find([]In{in}, m); len(got) != 1 {
		t.Fatalf("the edge does not match its own event: %v", got)
	}
	agg, id, cmd, err := in.Translate(m)
	if err != nil {
		t.Fatal(err)
	}
	if agg != "lead" || id != "c-1" || cmd.Name != "StartLead" || string(cmd.Payload) != `{"leadId":"c-1","siteId":"hugo-demo"}` {
		t.Errorf("got %s %s %s %s", agg, id, cmd.Name, cmd.Payload)
	}
	m.Version = 2
	if len(Find([]In{in}, m)) != 0 {
		t.Error("a version the edge does not name was matched")
	}
}

// Coordinating document 0.4.0: a target id of several fields is their values
// joined, each escaped, and an edge may derive the id and the sender's stream
// position into command fields. The values are eventmodelschema's
// architecture-check.test.js's and dotnetcqrs's, so the three join alike.
var joined = In{ID: "member-becomes-borrower", FromSystem: "members", FromEvent: "member-joined", FromVersion: 1,
	Aggregate: "borrower", Command: "RegisterBorrower", TargetFields: []string{"branchId", "memberId"},
	Fields:  map[string]string{"branchId": "branchId"},
	Derived: map[string]string{"borrowerId": DerivedTargetID, "joinedAt": DerivedSequence}}

func TestATargetOfSeveralFieldsIsJoinedAndDerived(t *testing.T) {
	m := Message{ID: "ev-1", System: "members", Event: "member-joined", Version: 1, Sequence: 4,
		Data: map[string]any{"branchId": "north", "memberId": "m:1%"}}
	_, id, cmd, err := joined.Translate(m)
	if err != nil {
		t.Fatal(err)
	}
	if id != "north:m%3A1%25" || string(cmd.Payload) != `{"borrowerId":"north:m%3A1%25","branchId":"north","joinedAt":4}` {
		t.Errorf("got %s %s", id, cmd.Payload)
	}
}

func TestJoinedValuesNeverMakeOneID(t *testing.T) {
	if a, b := JoinTarget([]string{"a:b", "c"}), JoinTarget([]string{"a", "b:c"}); a == b {
		t.Errorf("two sets of values made one id: %s", a)
	}
	if a, b := JoinTarget([]string{"a%3Ab", "c"}), JoinTarget([]string{"a:b", "c"}); a == b {
		t.Errorf("an escape written as a value made the escaped id: %s", a)
	}
	month := In{TargetFields: []string{"entitlementId", "period"}}
	if _, id, _, err := month.Translate(Message{Data: map[string]any{"entitlementId": "s1:cus_a", "period": float64(202612)}}); err != nil || id != "s1%3Acus_a:202612" {
		t.Errorf("a number is written plainly: got %q, %v", id, err)
	}
}

func TestAMissingValueOfSeveralHasNoTarget(t *testing.T) {
	_, _, _, err := joined.Translate(Message{Sequence: 1, Data: map[string]any{"branchId": "", "memberId": "m-1"}})
	if !errors.Is(err, ErrNoTarget) {
		t.Fatalf("want ErrNoTarget, got %v", err)
	}
}

// A message from a sender too old to carry its position is never sent on
// without it.
func TestNoSequenceIsNotTranslated(t *testing.T) {
	_, _, _, err := joined.Translate(Message{Data: map[string]any{"branchId": "north", "memberId": "m-1"}})
	if !errors.Is(err, ErrNoSequence) {
		t.Fatalf("want ErrNoSequence, got %v", err)
	}
	// an edge deriving none translates it as before
	if _, _, _, err := in.Translate(Message{Data: map[string]any{"contactId": "c-1", "siteId": "x"}}); err != nil {
		t.Fatalf("an edge without a derived sequence refused a message without one: %v", err)
	}
}

// The message carries the source event's position in its own stream, never
// the store's; a message without one still reads.
func TestPublishCarriesTheStreamPosition(t *testing.T) {
	ev := events.Event{ID: "ev-1", Type: "ContactCaptured", Position: 90, Sequence: 7,
		Data: json.RawMessage(`{"contactId":"c-1","siteId":"hugo-demo"}`)}
	m, _, err := Publish(out, ev)
	if err != nil || m.Sequence != 7 {
		t.Fatalf("got sequence %d (%v), want the stream's 7", m.Sequence, err)
	}
	raw, _ := json.Marshal(m)
	var back Message
	if err := json.Unmarshal(raw, &back); err != nil || back.Sequence != 7 {
		t.Fatalf("the sequence did not cross: %s", raw)
	}
	var old Message
	if err := json.Unmarshal([]byte(`{"id":"e","system":"s","event":"x","version":1,"data":{}}`), &old); err != nil || old.Sequence != 0 {
		t.Fatalf("a message without a sequence: %+v, %v", old, err)
	}
}

func TestNoTargetIsDropped(t *testing.T) {
	_, _, _, err := in.Translate(Message{Data: map[string]any{"siteId": "x", "contactId": ""}})
	if !errors.Is(err, ErrNoTarget) {
		t.Fatalf("want ErrNoTarget, got %v", err)
	}
}
