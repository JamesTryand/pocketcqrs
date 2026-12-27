package emschema

import (
	"os"
	"strings"
	"testing"
)

// brought-forward.json (6.6.0): a record split into years. Its scenarios are
// the same rules before a year is closed and after, on two streams.
func TestUpstreamBroughtForwardExample(t *testing.T) {
	verifyExample(t, "examples/brought-forward.json", Options{})
}

func TestGoVerifyBroughtForward(t *testing.T) {
	doc, mapped := loadMapped(t, fixture(t, "examples/brought-forward.json"))
	results := goVerify(t, doc, mapped, "")
	if len(results) != 14 {
		t.Fatalf("%d scenarios ran", len(results))
	}
	for id, r := range results {
		if !r.Passed {
			t.Errorf("%s: %s", id, r.Detail)
		}
	}
}

// The same scenarios with personal data in the state that is brought forward.
func TestBroughtForwardWithPersonalData(t *testing.T) {
	raw, err := os.ReadFile(fixture(t, "examples/brought-forward.json"))
	if err != nil {
		t.Fatal(err)
	}
	const limit = `{
          "name": "limit",
          "type": "integer"
        }`
	src := strings.Replace(string(raw), limit, limit+`, {"name": "email", "type": "string", "pii": true, "piiSubject": "ownerId"}`, 1)
	open := strings.Index(src, `"open-record": {`)
	src = src[:open] + strings.Replace(src[open:], limit, limit+`, {"name": "email", "type": "string", "pii": true, "piiSubject": "ownerId"}`, 1)
	src = strings.ReplaceAll(src, `"ownerId": "jo",`, `"ownerId": "jo", "email": "jo@example.com",`)
	path := t.TempDir() + "/doc.json"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, mapped := loadMapped(t, path)
	for id, r := range goVerify(t, doc, mapped, "") {
		if !r.Passed {
			t.Errorf("%s: %s", id, r.Detail)
		}
	}
}

// mapChanged maps the example with one text replaced.
func mapChanged(t *testing.T, from, to string) (*Mapped, error) {
	t.Helper()
	raw, err := os.ReadFile(fixture(t, "examples/brought-forward.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), from) {
		t.Fatalf("the example has no %q", from)
	}
	path := t.TempDir() + "/doc.json"
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return Map(doc, Options{})
}

func TestAContinuationMustNameAFieldBothCarry(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{`"continues": "previousId"`, `"continues": "nowhere"`, "must have it as one string field"},
		{`"carriesTo": "nextId"`, `"carriesTo": "nowhere"`, "must have it as one string field"},
		{`"continues": "previousId",`, "", "no event of \"memberRecord\" continues one"},
		{`"eventId": "books-borrowed"`, `"eventId": "books-borrowed", "stream": "x"`, "command scenario only"},
	} {
		if _, err := mapChanged(t, c.from, c.to); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want it to say %q", c.to, err, c.want)
		}
	}
}

// The version of the state follows the code that folds it, and nothing else:
// a changed refusal must not send every stream back to the year before.
func TestTheStateVersionFollowsTheFoldAlone(t *testing.T) {
	version := func(from, to, lang string) string {
		t.Helper()
		mapped, err := mapChanged(t, from, to)
		if err != nil {
			t.Fatal(err)
		}
		var src string
		if lang == "go" {
			files, err := mapped.Domains[0].GenerateGo()
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				src += f.Source
			}
		} else {
			files, err := mapped.Domains[0].Generate()
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				src += f.Source
			}
		}
		for _, mark := range []string{"//@stateVersion ", "StateVersion: "} {
			if _, rest, ok := strings.Cut(src, mark); ok {
				v, _, _ := strings.Cut(rest, "\n")
				return strings.Trim(strings.TrimSpace(v), "\",")
			}
		}
		t.Fatalf("%s: no state version", lang)
		return ""
	}
	same := `"id": "brought-forward-example"`
	for _, target := range []string{"js", "go"} {
		is := version(same, same, target)
		if len(is) != 16 {
			t.Errorf("%s: %q is not a version", target, is)
		}
		if got := version("that is more books than the limit", "too many", target); got != is {
			t.Errorf("%s: a changed refusal changed it", target)
		}
		if got := version(`"name": "Limit Changed"`, `"name": "Limit Set"`, target); got == is {
			t.Errorf("%s: a changed event did not", target)
		}
	}
}
