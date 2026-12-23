package emschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const questionsExample = "../testdata/eventmodelschema/examples/notes-and-questions.json"

// loadChanged loads the example after change has edited it.
func loadChanged(t *testing.T, change func(doc map[string]any)) *Document {
	t.Helper()
	raw, err := os.ReadFile(questionsExample)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	change(v)
	raw, err = json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Load(writeDoc(t, string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// An open question holds back only what waits for it: the step it starts is
// left out, the read model is built without it, both are named, and the rest
// is generated and its scenarios run.
func TestAnOpenQuestionLeavesOutWhatWaitsForIt(t *testing.T) {
	doc := loadChanged(t, func(map[string]any) {})
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	report := strings.Join(mapped.Report.Warnings, "\n")
	for _, want := range []string{`question "payment-interface-attached" is open`,
		`slice "put-shop-on-sale-slice" is left out`, `read model "shops" is built without it`} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not say %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "shop-name-changed") {
		t.Errorf("an answered question holds nothing back:\n%s", report)
	}
	shopDoc := mapped.DomainDocs["shop"]
	for _, want := range []string{"**Payment interface attached?** (open)", "**Can a shop change its name?** (answered by shop-renamed)",
		"**no-scenario-yet** (resolved, 2026-12-23)"} {
		if !strings.Contains(shopDoc, want) {
			t.Errorf("the domain doc does not say %q:\n%s", want, shopDoc)
		}
	}
	dir := t.TempDir()
	results, err := Verify(doc, mapped, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 {
		t.Errorf("want the 3 scenarios of what is generated, got %d", len(results))
	}
	for _, r := range results {
		if !r.Passed {
			t.Errorf("%s: %s", r.ScenarioID, r.Detail)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.js"))
	for _, f := range files {
		body, _ := os.ReadFile(f)
		if strings.Contains(string(body), "PutShopOnSale") || strings.Contains(string(body), "PaymentInterface") {
			t.Errorf("%s holds the step left out, or the question", filepath.Base(f))
		}
	}
}

func TestAReleaseHasNoOpenQuestion(t *testing.T) {
	doc := loadChanged(t, func(map[string]any) {})
	if got := strings.Join(doc.OpenQuestions(), ","); got != "payment-interface-attached" {
		t.Errorf("open: %q", got)
	}
	answered := loadChanged(t, func(v map[string]any) {
		delete(v["questions"].(map[string]any), "payment-interface-attached")
		v["readModels"].(map[string]any)["shops"].(map[string]any)["builtFromEventIds"] = []any{"shop-opened", "shop-renamed", "shop-put-on-sale"}
		v["slices"].([]any)[2].(map[string]any)["triggerEventIds"] = []any{"shop-opened"}
	})
	if got := answered.OpenQuestions(); len(got) != 0 {
		t.Errorf("open: %v", got)
	}
	if rep := Lint(answered); len(rep.Errors) > 0 {
		t.Errorf("answered, the document is whole: %v", rep.Errors)
	}
}

func TestAQuestionIsRefusedWhenItDoesNotHold(t *testing.T) {
	question := func(v map[string]any, id string) map[string]any {
		return v["questions"].(map[string]any)[id].(map[string]any)
	}
	for _, c := range []struct {
		name, want string
		change     func(v map[string]any)
	}{
		{"answered but still waited for", "which is answered: name the event that took its place (shop-opened)", func(v map[string]any) {
			question(v, "payment-interface-attached")["replacedBy"] = []any{"shop-opened"}
		}},
		{"after an event that is not there", `after names event "nowhere", which does not exist`, func(v map[string]any) {
			question(v, "payment-interface-attached")["after"] = []any{"nowhere"}
		}},
		{"answered by an event that is not there", `replacedBy names event "nowhere", which does not exist`, func(v map[string]any) {
			question(v, "shop-name-changed")["replacedBy"] = []any{"nowhere"}
		}},
		{"an event's id", "is both an event and a question", func(v map[string]any) {
			v["questions"].(map[string]any)["shop-opened"] = map[string]any{"name": "Q", "note": "n"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			errs := strings.Join(Lint(loadChanged(t, c.change)).Errors, "\n")
			if !strings.Contains(errs, c.want) {
				t.Errorf("want %q, got %q", c.want, errs)
			}
		})
	}
}
