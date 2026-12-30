package emschema

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/scaffold"
)

const severalKeyFields = "examples/several-key-fields.json"

// several-key-fields.json (6.7.0): two members list the same book. A row is
// named by the member and the book, so what one does leaves the other's alone.
func TestUpstreamSeveralKeyFieldsExample(t *testing.T) {
	verifyExample(t, severalKeyFields, Options{})
}

func TestGoVerifySeveralKeyFields(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, severalKeyFields))
	results := goVerify(t, doc, mapped, "")
	if len(results) != 4 {
		t.Fatalf("%d scenarios ran", len(results))
	}
	for id, r := range results {
		if !r.Passed {
			t.Errorf("%s: %s", id, r.Detail)
		}
	}
}

// changedKeyFields is the example with its read model or an event changed.
func changedKeyFields(t *testing.T, change func(doc, rm map[string]any)) *Document {
	t.Helper()
	raw, err := os.ReadFile(fixture(t, severalKeyFields))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	change(doc, doc["readModels"].(map[string]any)["listed-books"].(map[string]any))
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	out, err := Load(writeDoc(t, string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The control: named by the book alone, one member's row is taken over by the
// other's, on both targets.
func TestOneKeyFieldLetsTwoMembersShareARow(t *testing.T) {
	doc := changedKeyFields(t, func(_, rm map[string]any) {
		rm["rowKeyField"] = "bookId"
	})
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range js {
		if r.Passed {
			t.Errorf("JS: %s must not pass: %s", r.ScenarioID, r.Detail)
		}
	}
	for id, r := range goVerify(t, doc, mapped, "") {
		if r.Passed {
			t.Errorf("Go: %s must not pass: %s", id, r.Detail)
		}
	}
}

func TestSeveralKeyFieldsRefusals(t *testing.T) {
	field := func(doc map[string]any, event string, i int) map[string]any {
		return doc["events"].(map[string]any)[event].(map[string]any)["fields"].([]any)[i].(map[string]any)
	}
	rowID := func(rm map[string]any) map[string]any { return rm["fields"].([]any)[0].(map[string]any) }
	retype := func(doc map[string]any, name, to string) {
		for _, ev := range doc["events"].(map[string]any) {
			for _, f := range ev.(map[string]any)["fields"].([]any) {
				if f := f.(map[string]any); f["name"] == name {
					f["type"] = to
				}
			}
		}
	}
	add := func(of map[string]any, f map[string]any) { of["fields"] = append(of["fields"].([]any), f) }
	for name, c := range map[string]struct {
		want   string
		change func(doc, rm map[string]any)
	}{
		"a part an event lacks":      {"is not a field of event", func(_, rm map[string]any) { rm["rowKeyField"] = []string{"memberId", "note"} }},
		"a part that is a number":    {"must be text", func(doc, _ map[string]any) { retype(doc, "bookId", "integer") }},
		"a part that is a day":       {"must be text", func(doc, _ map[string]any) { retype(doc, "bookId", "date") }},
		"one field that is a number": {"must be text", func(doc, rm map[string]any) { rm["rowKeyField"] = "bookId"; retype(doc, "bookId", "integer") }},
		"one field that is a yes/no": {"must be text", func(doc, rm map[string]any) { rm["rowKeyField"] = "bookId"; retype(doc, "bookId", "boolean") }},
		"a part that may be absent":  {"always there", func(doc, _ map[string]any) { field(doc, "book-taken-off", 1)["optional"] = true }},
		"no field to hold the key":   {"idAttribute", func(_, rm map[string]any) { delete(rowID(rm), "idAttribute") }},
		"a number to hold the key":   {"single string", func(_, rm map[string]any) { rowID(rm)["type"] = "integer" }},
		"a part that holds the key": {"can't be both", func(_, rm map[string]any) {
			delete(rowID(rm), "idAttribute")
			rm["fields"].([]any)[2].(map[string]any)["idAttribute"] = true
		}},
		"an event with the key's name": {"would be lost", func(doc, _ map[string]any) { field(doc, "note-changed", 2)["name"] = "listedId" }},
		"a count beside it": {"finds its row by one field", func(_, rm map[string]any) {
			add(rm, map[string]any{"name": "changes", "type": "integer", "derivation": map[string]any{"kind": "count", "incrementOnEventIds": []string{"note-changed"}, "rowKeyField": "bookId"}})
		}},
	} {
		if _, err := Map(changedKeyFields(t, c.change), Options{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal saying %q, got %v", name, c.want, err)
		}
	}
}

// One field is written back as it was read, a bare string.
func TestRowKeyRoundTrips(t *testing.T) {
	for _, want := range []string{`"bookId"`, `["memberId","bookId"]`} {
		var k scaffold.RowKey
		if err := json.Unmarshal([]byte(want), &k); err != nil {
			t.Fatal(err)
		}
		if got, err := json.Marshal(k); err != nil || string(got) != want {
			t.Errorf("%s came back as %s (%v)", want, got, err)
		}
	}
}
