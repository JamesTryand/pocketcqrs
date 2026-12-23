package emschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forEachVerify runs one scenario of the for-each-row example, changed by
// replacements (old, new pairs, on the document's compact JSON), and returns
// it with any import error.
func forEachVerify(t *testing.T, scenario string, replace ...string) (ScenarioResult, error) {
	t.Helper()
	raw, err := os.ReadFile(fixture(t, "examples/for-each-row.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	compact, err := json.Marshal(tree) // keys sorted
	if err != nil {
		t.Fatal(err)
	}
	body := string(compact)
	for i := 0; i < len(replace); i += 2 {
		if strings.Count(body, replace[i]) != 1 {
			t.Fatalf("the example has %q %d times, not once", replace[i], strings.Count(body, replace[i]))
		}
		body = strings.Replace(body, replace[i], replace[i+1], 1)
	}
	path := filepath.Join(t.TempDir(), "doc.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		return ScenarioResult{}, err
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		return ScenarioResult{}, err
	}
	results, err := VerifyWith(doc, mapped, t.TempDir(), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.ScenarioID == scenario {
			return r, nil
		}
	}
	t.Fatalf("no scenario %q ran", scenario)
	return ScenarioResult{}, nil
}

// One command for every matching row: not another club's, not one already
// removed, and nothing when none matches.
func TestForEachSendsOneCommandPerMatchingRow(t *testing.T) {
	for _, id := range []string{"every-member", "no-members", "leaves"} {
		if r, err := forEachVerify(t, id); err != nil || !r.Passed {
			t.Errorf("%s: %v %+v", id, err, r)
		}
	}
}

// The scenario can fail: on a command it lists and the automation does not
// send, and on one sent that it does not list.
func TestAForEachScenarioThatIsWrongFails(t *testing.T) {
	r, err := forEachVerify(t, "every-member",
		`{"commandId":"end-membership","data":{"membershipId":"m4","reason":"no room"}}`,
		`{"commandId":"end-membership","data":{"membershipId":"m3","reason":"no room"}}`)
	if err != nil || r.Passed || !strings.Contains(r.Detail, "not sent: EndMembership") ||
		!strings.Contains(r.Detail, `sent but not expected: EndMembership to "m4"`) {
		t.Errorf("a wrong list must fail: %v %+v", err, r)
	}
}

func TestForEachRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		replace []string
		want    string
	}{
		"row field":   {[]string{`"match":{"clubId":"clubId"}`, `"match":{"club":"clubId"}`}, "not a field of read model"},
		"event field": {[]string{`"match":{"clubId":"clubId"}`, `"match":{"clubId":"club"}`}, "not a field of trigger event"},
		"target":      {[]string{`"targetIdField":"membershipId"`, `"targetIdField":"clubId"`}, "idAttribute"},
		"hand":        {[]string{`"question":"Who is in this club?"`, `"projection":"hand"`}, "hand-written"},
	} {
		_, err := forEachVerify(t, "every-member", c.replace...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal naming %q, got %v", name, c.want, err)
		}
	}
}
