package emschema

import (
	"strings"
	"testing"
)

// web-name.json (6.5.0): is webName and notWebName, whose scenarios are the
// rule's whole edge, as JavaScript and as Go.
func TestWebNameExample(t *testing.T) {
	verifyExample(t, "examples/web-name.json", Options{})
}

func TestWebNameAsGo(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/web-name.json"))
	results := goVerify(t, doc, mapped, "")
	if len(results) != 15 {
		t.Errorf("want 15 scenarios, got %d", len(results))
	}
	for id, r := range results {
		if !r.Passed {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

func TestWebNameReadsOnlyATextThatIsNotPersonal(t *testing.T) {
	for want, change := range map[string]func(*Field){
		"reads a text":        func(f *Field) { f.Type = "integer" },
		"personal-data field": func(f *Field) { f.PII, f.PIISubject = true, "name" },
	} {
		doc, err := Load(fixture(t, "examples/web-name.json"))
		if err != nil {
			t.Fatal(err)
		}
		c := doc.Commands["open-stall"]
		change(&c.Fields[0])
		doc.Commands["open-stall"] = c
		if _, err := Map(doc, Options{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want a refusal naming %q, got %v", want, err)
		}
	}
}
