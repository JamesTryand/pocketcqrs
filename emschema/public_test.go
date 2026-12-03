package emschema

import (
	"strings"
	"testing"
)

// Schema 6.3.0: a read model that says public is generated readable by anyone, on both targets; one that says
// nothing keeps the signed-in default; public with personal data, or with a rule that narrows who may read, is
// refused rather than opened.

func publicDocument(mutate func(*ReadModel)) *Document {
	doc := requiredRoleDocument()
	rm := doc.ReadModels["member-directory"]
	rm.RequiredRole = nil
	rm.Public = true
	if mutate != nil {
		mutate(&rm)
	}
	doc.ReadModels["member-directory"] = rm
	return doc
}

func generatedJS(t *testing.T, doc *Document) string {
	t.Helper()
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatalf("map: %v", err)
	}
	files, err := mapped.Domains[0].Generate()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name == "memberDirectory.js" {
			return f.Source
		}
	}
	t.Fatal("no projection generated")
	return ""
}

func TestPublicIsGeneratedPublicOnTheJSTarget(t *testing.T) {
	if src := generatedJS(t, publicDocument(nil)); !strings.Contains(src, "//@rule memberDirectory public") {
		t.Fatalf("want //@rule memberDirectory public in:\n%s", src)
	}
	doc := publicDocument(nil)
	rm := doc.ReadModels["member-directory"]
	rm.Public = false
	doc.ReadModels["member-directory"] = rm
	if src := generatedJS(t, doc); !strings.Contains(src, "//@rule memberDirectory authenticated") {
		t.Fatalf("saying nothing keeps the signed-in default:\n%s", src)
	}
}

func TestPublicIsGeneratedPublicOnTheGoTarget(t *testing.T) {
	mapped, err := Map(publicDocument(nil), Options{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := mapped.Domains[0].GenerateGo()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if strings.Contains(f.Source, "queryroute.Spec{") && strings.Contains(f.Source, `"memberDirectory"`) {
			found = strings.Contains(f.Source, "Public:     true,")
		}
	}
	if !found {
		t.Fatal("the Go read route's spec does not say Public")
	}
}

func TestPublicWithPersonalDataOrANarrowingRuleIsRefused(t *testing.T) {
	cases := map[string]func(*ReadModel){
		"personal data": func(rm *ReadModel) {
			rm.Fields = append(rm.Fields, Field{Name: "email", Type: "string", PII: true, PIISubject: "memberId"})
		},
		"a required role": func(rm *ReadModel) { rm.RequiredRole = RoleList{"supervisor"} },
	}
	for name, mutate := range cases {
		if _, err := Map(publicDocument(mutate), Options{}); err == nil || !strings.Contains(err.Error(), "public") {
			t.Errorf("%s: %v, want a refusal naming public", name, err)
		}
	}
}
