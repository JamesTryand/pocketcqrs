package emschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/scaffold"
)

// exampleDoc is an upstream example, changed.
func exampleDoc(t *testing.T, rel string, change func(doc map[string]any)) (*Document, error) {
	t.Helper()
	raw, err := os.ReadFile(fixture(t, rel))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	change(doc)
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	return Load(writeDoc(t, string(raw)))
}

func problems(t *testing.T, doc *Document) (string, []string) {
	t.Helper()
	mapped, err := Map(doc, Options{})
	if err != nil {
		return err.Error(), nil
	}
	return "", mapped.Report.Warnings
}

// chained-automations.json (6.10.0) draws an automation before the one that
// records its trigger; each begins a new record all the same.
func TestChainedAutomationsRunInAnyOrder(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/chained-automations.json"))
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goRes := goVerify(t, doc, mapped, "")
	if len(js) != 3 || len(goRes) != 3 {
		t.Fatalf("want 3 scenarios on each target, got %d and %d", len(js), len(goRes))
	}
	for _, r := range js {
		if !r.Passed {
			t.Errorf("js %s: %s", r.ScenarioID, r.Detail)
		}
	}
	for id, r := range goRes {
		if !r.Passed {
			t.Errorf("go %s: %s", id, r.Detail)
		}
	}
}

// The order of a document's slices means nothing: each example says the same
// with its slices turned round, but for the order the parts are listed in.
func TestTheOrderOfSlicesChangesNothing(t *testing.T) {
	names, err := filepath.Glob(fixture(t, "examples/*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, name := range names {
		t.Run(filepath.Base(name), func(t *testing.T) {
			doc, err := Load(name)
			if err != nil {
				t.Skip(err) // not a document of its own
			}
			was := said(t, doc)
			if doc, err = Load(name); err != nil {
				t.Fatal(err)
			}
			slices.Reverse(doc.Slices)
			if now := said(t, doc); now != was {
				t.Errorf("turned round it says something else:\n%s\n---\n%s", was, now)
			}
		})
	}
}

// A row named without the id of the record an event is on says why, from 6.10.0;
// an earlier document is only warned.
func TestASharedRowSaysWhy(t *testing.T) {
	const example = "examples/repeated-outcomes.json"
	awards := func(doc map[string]any) map[string]any {
		return doc["readModels"].(map[string]any)["awards"].(map[string]any)
	}
	for _, c := range []struct {
		name            string
		change          func(doc map[string]any)
		refused, warned string
	}{
		{"it says why", func(map[string]any) {}, "", ""},
		{"it says nothing", func(d map[string]any) { delete(awards(d), "rowsSharedBecause") }, "leaves out the id of the record behind", ""},
		{"an earlier document says nothing", func(d map[string]any) {
			delete(awards(d), "rowsSharedBecause")
			d["eventModelingSchemaVersion"] = "6.9.0"
		}, "", "leaves out the id of the record behind"},
	} {
		doc, err := exampleDoc(t, example, c.change)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		refused, warnings := problems(t, doc)
		if (c.refused == "") != (refused == "") || !strings.Contains(refused, c.refused) {
			t.Errorf("%s: refused %q", c.name, refused)
		}
		if got := strings.Join(warnings, "\n"); strings.Contains(got, "leaves out the id") != (c.warned != "") {
			t.Errorf("%s: warned %q", c.name, got)
		}
	}
	// a reason where every event's own id is in the key is out of date
	doc, err := exampleDoc(t, severalKeyFields, func(d map[string]any) {
		d["readModels"].(map[string]any)["listed-books"].(map[string]any)["rowsSharedBecause"] = "old"
	})
	if err != nil {
		t.Fatal(err)
	}
	if refused, _ := problems(t, doc); !strings.Contains(refused, "take rowsSharedBecause out") {
		t.Errorf("a reason nothing needs: %q", refused)
	}
}

// A scenario that says the other of cleared and left out fails, on both
// targets, and one that names no field of the event is refused.
func TestAScenarioTellsClearedFromLeftOut(t *testing.T) {
	const example = "examples/left-out.json"
	unset := func(d map[string]any, scenario int, to map[string]any) {
		s := d["slices"].([]any)[1].(map[string]any)["scenarios"].([]any)[scenario].(map[string]any)
		s["then"].(map[string]any)["events"].([]any)[0].(map[string]any)["unset"] = to
	}
	doc, err := exampleDoc(t, example, func(d map[string]any) {
		unset(d, 0, map[string]any{"left": "cleared"})
		unset(d, 1, map[string]any{"left": "leftOut"})
	})
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]map[string]ScenarioResult{"js": {}, "go": goVerify(t, doc, mapped, "")}
	for _, r := range js {
		results["js"][r.ScenarioID] = r
	}
	for on, rs := range results {
		for id, want := range map[string]string{"moved": "left is leftOut, expected cleared", "count-cleared": "left is cleared, expected leftOut"} {
			if r := rs[id]; r.Passed || !strings.Contains(r.Detail, want) {
				t.Errorf("%s %s: passed %v, %s", on, id, r.Passed, r.Detail)
			}
		}
	}

	doc, err = exampleDoc(t, example, func(d map[string]any) { unset(d, 0, map[string]any{"lefft": "leftOut"}) })
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(Lint(doc).Errors, "\n"); !strings.Contains(got, "has no such field") {
		t.Errorf("a misspelt field: %q", got)
	}
}

// What an automation sends is compared the same way.
func TestSaidDiffOfACommand(t *testing.T) {
	sent := json.RawMessage(`{"itemId":"i1","left":null}`)
	for unset, want := range map[string]string{"cleared": "", "leftOut": "left is cleared, expected leftOut"} {
		if got := saidDiff(nil, map[string]string{"left": unset}, sent); got != want {
			t.Errorf("%s: %q", unset, got)
		}
	}
	if got := saidDiff(nil, map[string]string{"itemId": "leftOut"}, sent); got != "itemId = i1, expected leftOut" {
		t.Errorf("a field with a value: %q", got)
	}
}

// said is what a document maps to, but for the order its commands and
// reactions are listed in.
func said(t *testing.T, doc *Document) string {
	t.Helper()
	mapped, err := Map(doc, Options{})
	if err != nil {
		return "refused"
	}
	for i := range mapped.Domains {
		d := &mapped.Domains[i]
		slices.SortFunc(d.Commands, func(a, b scaffold.Command) int { return strings.Compare(a.Name, b.Name) })
		slices.SortFunc(d.Reactors, func(a, b scaffold.Reactor) int { return strings.Compare(a.Name, b.Name) })
	}
	b, err := json.MarshalIndent(mapped.Domains, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const chained = "examples/chained-automations.json"

// An automation on an event no slice records, tagged with an aggregate that
// has no command, starts a record as it always did: the tag makes no
// aggregate of its own.
func TestATriggerNobodyRecordsMakesNoAggregate(t *testing.T) {
	doc, err := exampleDoc(t, chained, func(d map[string]any) {
		d["slices"] = slices.DeleteFunc(d["slices"].([]any), func(s any) bool { return s.(map[string]any)["id"] == "set-aside-slice" })
		delete(d["commands"].(map[string]any), "set-goods-aside")
		delete(d["automations"].(map[string]any), "reserver")
	})
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range mapped.Domains {
		if d.Aggregate == "reservation" {
			t.Errorf("an aggregate nobody records on: %+v", d)
		}
	}
}

// One event recorded by the commands of two aggregates: what reacts to it has
// one home, whichever is drawn last.
func TestAnEventOfTwoAggregatesHasOneHome(t *testing.T) {
	for _, tag := range []string{"order", ""} {
		load := func() *Document {
			doc, err := exampleDoc(t, chained, func(d map[string]any) {
				placed := d["events"].(map[string]any)["order-placed"].(map[string]any)
				if tag == "" {
					delete(placed, "aggregate")
				}
				phone := cloneJSON(t, d["commands"].(map[string]any)["place-order"]).(map[string]any)
				phone["aggregate"] = "call"
				d["commands"].(map[string]any)["take-call"] = phone
				s := cloneJSON(t, d["slices"].([]any)[2]).(map[string]any)
				s["id"], s["commandId"] = "take-call-slice", "take-call"
				s["scenarios"] = []any{}
				d["slices"] = append(d["slices"].([]any), s)
			})
			if err != nil {
				t.Fatal(err)
			}
			return doc
		}
		doc, turned := load(), load()
		slices.Reverse(turned.Slices)
		was, now := said(t, doc), said(t, turned)
		if was == "refused" || was != now {
			t.Errorf("tagged %q, turned round it says something else:\n%s\n---\n%s", tag, was, now)
		}
	}
}

func cloneJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A toggle's events write the row too, so they are asked about; and a reason
// stands where an event doesn't say which field is its record's id.
func TestSharedRowsReadEveryEventThatWritesOne(t *testing.T) {
	goods := func(ordered bool, reason string) func(map[string]any) {
		return func(d map[string]any) {
			fields := []any{map[string]any{"name": "reservationId", "type": "string", "idAttribute": true}}
			if ordered {
				fields = append(fields, map[string]any{"name": "ordered", "type": "boolean", "derivation": map[string]any{
					"kind": "toggle", "onEventIds": []any{"order-placed"}, "offEventIds": []any{"goods-set-aside"}}})
			} else {
				delete(d["events"].(map[string]any)["goods-set-aside"].(map[string]any)["fields"].([]any)[0].(map[string]any), "idAttribute")
			}
			rm := map[string]any{"name": "Goods", "builtFromEventIds": []any{"goods-set-aside"}, "requiredRole": "clerk",
				"rowKeyField": "reservationId", "fields": fields}
			if reason != "" {
				rm["rowsSharedBecause"] = reason
			}
			d["readModels"] = map[string]any{"goods": rm}
		}
	}
	for _, c := range []struct {
		name    string
		change  func(map[string]any)
		refused string
	}{
		{"a toggle on another record, unsaid", goods(true, ""), "behind order-placed"},
		{"a toggle on another record, said", goods(true, "One order sets aside one lot of goods."), ""},
		{"no id marked, said", goods(false, "Only one order can carry it."), ""},
	} {
		doc, err := exampleDoc(t, chained, c.change)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, _ := problems(t, doc); (got == "") != (c.refused == "") || !strings.Contains(got, c.refused) {
			t.Errorf("%s: refused %q", c.name, got)
		}
	}
}
