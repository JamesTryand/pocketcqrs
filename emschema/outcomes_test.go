package emschema

import (
	"strings"
	"testing"
)

func outcomeDoc(outcomes string) string {
	return `{"eventModelingSchemaVersion":"3.17.0","id":"o","name":"O",
	"swimlanes":[{"id":"s","name":"S","kind":"team"}],
	"events":{"a":{"name":"A","swimlaneId":"s","aggregate":"x","fields":[{"name":"n","type":"decimal"}]},
		"b":{"name":"B","swimlaneId":"s","aggregate":"x","fields":[{"name":"n","type":"decimal"}]}},
	"commands":{"c":{"name":"C","aggregate":"x","fields":[{"name":"n","type":"decimal"}]}},
	"screens":{"sc":{"name":"Sc"}},
	"slices":[{"id":"sl","name":"Sl","pattern":"stateChange","swimlaneId":"s","status":"planned","screenId":"sc",
		"commandId":"c","eventIds":["a","b"],"outcomes":` + outcomes + `,"scenarios":[]}]}`
}

// Outcomes are tried in order, so every alternative but the last says when
// it applies and the last (the default) doesn't. Several with no when at
// all (3.3.0's form) say what may happen but not which: refused, as by
// dotnetcqrs. One alone needs no when.
func TestOutcomeOrderIsChecked(t *testing.T) {
	gt := `[{"all":[{"command":"n","greaterThan":1}]}]`
	for name, c := range map[string]struct {
		outcomes, wantErr string
	}{
		"one alone":             {`[["a"]]`, ""},
		"3.3.0 bare, several":   {`[["a"],["b"]]`, "not which applies"},
		"declared then default": {`[{"eventIds":["a","b"],"when":` + gt + `},["a"]]`, ""},
		"default not last":      {`[["a"],{"eventIds":["b"],"when":` + gt + `}]`, "must have no when"},
		"unknown event":         {`[["zz"]]`, "not one of the slice's events"},
		"repeated not listed":   {`[{"eventIds":["a"],"repeated":["b"]}]`, "not one of this outcome's events"},
		"set wrong type":        {`[{"eventIds":["a"],"set":{"a":{"n":"text"}}}]`, "a text value"},
	} {
		doc, err := Load(writeDoc(t, outcomeDoc(c.outcomes)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = Map(doc, Options{})
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected %v", name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: want an error containing %q, got %v", name, c.wantErr, err)
		}
	}
}


// Schema 6.4.0: an outcome's set copies a field of the state or the command,
// checked at import: the field exists, with the event field's type, and
// neither end is personal data. Each rule broken once.
func TestSetCopiesAreChecked(t *testing.T) {
	doc := func(set string) string {
		return `{"eventModelingSchemaVersion":"6.4.0","id":"o","name":"O",
	"swimlanes":[{"id":"s","name":"S","kind":"team"}],
	"events":{"a":{"name":"A","swimlaneId":"s","aggregate":"x","fields":[{"name":"n","type":"decimal"},{"name":"label","type":"string"}]},
		"b":{"name":"B","swimlaneId":"s","aggregate":"x","fields":[{"name":"n","type":"decimal"},{"name":"label","type":"string"},{"name":"copied","type":"string"},{"name":"personId","type":"string"},{"name":"who","type":"string","pii":true,"piiSubject":"personId"}]}},
	"commands":{"c":{"name":"C","aggregate":"x","fields":[{"name":"n","type":"decimal"},{"name":"by","type":"string"},{"name":"count","type":"integer"}]}},
	"screens":{"sc":{"name":"Sc"}},
	"slices":[{"id":"sl","name":"Sl","pattern":"stateChange","swimlaneId":"s","status":"planned","screenId":"sc",
		"commandId":"c","eventIds":["b"],"outcomes":[{"eventIds":["b"],"set":{"b":` + set + `}}],"scenarios":[]}]}`
	}
	for name, c := range map[string]struct {
		set, wantErr string
	}{
		"from state":             {`{"copied":{"state":"label"}}`, ""},
		"from command":           {`{"copied":{"command":"by"}}`, ""},
		"no such state field":    {`{"copied":{"state":"nope"}}`, "which no event of aggregate"},
		"no such command field":  {`{"copied":{"command":"nope"}}`, "which the command does not carry"},
		"another type":           {`{"copied":{"command":"count"}}`, "set copies command field"},
		"into personal data":     {`{"who":{"state":"label"}}`, "personal-data field"},
		"both sides":             {`{"copied":{"state":"label","command":"by"}}`, ""},
	} {
		d, err := Load(writeDoc(t, doc(c.set)))
		if name == "both sides" {
			// the schema itself refuses it (outcomeValue: exactly one)
			if err == nil {
				_, err = Map(d, Options{})
			}
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = Map(d, Options{})
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected %v", name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: want an error containing %q, got %v", name, c.wantErr, err)
		}
	}
}

// Upstream's example of 6.4.0: the shipped parcel carries the label its state
// holds and the command's carrier under another name, on both targets, with
// the data compared (verify only notes a difference, so the test reads it).
func TestSetCopiesRun(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/outcome-copies.json"))
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goRes := goVerify(t, doc, mapped, "")
	if len(js) != 4 || len(goRes) != 4 {
		t.Fatalf("want 4 scenarios on each target, got %d and %d", len(js), len(goRes))
	}
	for _, r := range js {
		if !r.Passed || r.Hand || strings.Contains(r.Detail, "differs") {
			t.Errorf("js %s: %s", r.ScenarioID, r.Detail)
		}
	}
	for id, r := range goRes {
		if !r.Passed || r.Hand || strings.Contains(r.Detail, "differs") {
			t.Errorf("go %s: %s", id, r.Detail)
		}
	}
}
