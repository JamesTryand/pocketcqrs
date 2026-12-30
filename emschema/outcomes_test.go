package emschema

import (
	"encoding/json"
	"os"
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
		"from state":            {`{"copied":{"state":"label"}}`, ""},
		"from command":          {`{"copied":{"command":"by"}}`, ""},
		"no such state field":   {`{"copied":{"state":"nope"}}`, "which no event of aggregate"},
		"no such command field": {`{"copied":{"command":"nope"}}`, "which the command does not carry"},
		"another type":          {`{"copied":{"command":"count"}}`, "set copies command field"},
		"into personal data":    {`{"who":{"state":"label"}}`, "personal-data field"},
		"both sides":            {`{"copied":{"state":"label","command":"by"}}`, ""},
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

// Upstream's example of 6.8.0 on both targets: one more, one fewer, a number
// never set counted from 0, and one counted down to 0 kept as a number.
func TestCountingRuns(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/counting.json"))
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goRes := goVerify(t, doc, mapped, "")
	if len(js) != 8 || len(goRes) != 8 {
		t.Fatalf("want 8 scenarios on each target, got %d and %d", len(js), len(goRes))
	}
	for _, r := range js {
		if !r.Passed || r.Hand {
			t.Errorf("js %s: %s", r.ScenarioID, r.Detail)
		}
	}
	for id, r := range goRes {
		if !r.Passed || r.Hand {
			t.Errorf("go %s: %s", id, r.Detail)
		}
	}
}

// Upstream's example of 6.9.0 on both targets: what an event leaves out stays
// as it was, and what it names as null is cleared.
func TestLeftOutRuns(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/left-out.json"))
	js, err := Verify(doc, mapped, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goRes := goVerify(t, doc, mapped, "")
	if len(js) != 5 || len(goRes) != 5 {
		t.Fatalf("want 5 scenarios on each target, got %d and %d", len(js), len(goRes))
	}
	for _, r := range js {
		if !r.Passed || r.Hand {
			t.Errorf("js %s: %s", r.ScenarioID, r.Detail)
		}
	}
	for id, r := range goRes {
		if !r.Passed || r.Hand {
			t.Errorf("go %s: %s", id, r.Detail)
		}
	}
}

// Each thing a count may not be, on the example: a count of the command, of a
// number that is not whole, of a field nothing sets, of personal data, and an
// amount that is not a whole one of at least 1.
func TestCountingRefusals(t *testing.T) {
	raw, err := os.ReadFile(fixture(t, "examples/counting.json"))
	if err != nil {
		t.Fatal(err)
	}
	const was = `"left": {
                "state": "left",
                "plus": 1
              }`
	for name, c := range map[string]struct{ old, new, want string }{
		"as it is":           {was, was, ""},
		"by more than one":   {was, `"left": {"state": "left", "plus": 12}`, ""},
		"of nothing":         {was, `"left": {"state": "gone", "plus": 1}`, "no event of aggregate"},
		"of the command":     {was, `"left": {"command": "bookId", "plus": 1}`, "/slices/1/outcomes/0/set"},
		"both":               {was, `"left": {"state": "left", "plus": 1, "minus": 1}`, "/slices/1/outcomes/0/set"},
		"by nothing":         {was, `"left": {"state": "left", "plus": 0}`, "/slices/1/outcomes/0/set"},
		"by a part":          {was, `"left": {"state": "left", "plus": 0.5}`, "/slices/1/outcomes/0/set"},
		"not a whole number": {`"type": "integer"`, `"type": "decimal"`, "a count is integer or long"},
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Replace(string(raw), c.old, c.new, 1)
			if c.old != c.new && text == string(raw) {
				t.Fatal("the example no longer has what this changes")
			}
			path := t.TempDir() + "/doc.json"
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			doc, err := Load(path)
			if err == nil {
				_, err = Map(doc, Options{})
			}
			if c.want == "" && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("want a refusal saying %q, got %v", c.want, err)
			}
		})
	}
}

// The strict reader says each in words of its own, whatever the schema said.
func TestSetRefCounts(t *testing.T) {
	for in, want := range map[string]string{
		`{"state":"left","plus":2}`:           `{"plus":2,"state":"left"}`,
		`{"state":"left","minus":1}`:          `{"minus":1,"state":"left"}`,
		`{"state":"left"}`:                    `{"state":"left"}`,
		`{"command":"n","plus":1}`:            "only a number the state keeps",
		`{"state":"left","plus":1,"minus":1}`: "not both",
		`{"state":"left","minus":0}`:          "at least 1",
		`{"state":"left","plus":-1}`:          "at least 1",
	} {
		ref, err := setRef([]byte(in))
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			b, _ := json.Marshal(ref)
			got = string(b)
		}
		if !strings.Contains(got, want) {
			t.Errorf("%s: want %q, got %q", in, want, got)
		}
	}
}
