package emschema

import (
	"strings"
	"testing"
)

// A read model keyed (idAttribute) by a field that is not its events' stream,
// with no rowKeyField: the generated projections key each row by the stream,
// so the round's two awards land on one row, and the view scenario must fail
// on both targets. Before, a given event's stream was the read model's own
// key (awardId), so stream and row key were always equal and the projection
// keyed by stream passed (hub NEEDS, "pocketcqrs's Go projections key every
// row by its stream"; the payments scratch model's Press Outcome passed
// without its rowKeyField).
func TestViewScenarioEventsKeepTheirOwnStream(t *testing.T) {
	body := strings.Replace(grantRoundDoc, `"rowKeyField":"awardId",`, "", 1)
	body = strings.Replace(body, `"fields":[{"name":"awardId","type":"string"},{"name":"recipientId","type":"string"},{"name":"amount","type":"decimal"}]}},`,
		`"fields":[{"name":"awardId","type":"string","idAttribute":true},{"name":"recipientId","type":"string"},{"name":"amount","type":"decimal"}]}},`, 1)
	if body == grantRoundDoc || strings.Contains(body, "rowKeyField") {
		t.Fatal("the document was not changed as the test needs")
	}
	js := verifyDoc(t, body)
	if r, ok := js["two-awards"]; !ok {
		t.Fatalf("JS: the scenario two-awards was not run (%d results)", len(js))
	} else if r.Passed {
		t.Errorf("JS: a read model keyed by stream must not pass a scenario with two awards on one stream: %s", r.Detail)
	}
	doc, err := Load(writeDoc(t, body))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	goRes := goVerify(t, doc, mapped, "")
	if r, ok := goRes["two-awards"]; !ok {
		t.Fatalf("Go: the scenario two-awards was not run (%d results)", len(goRes))
	} else if r.Passed {
		t.Errorf("Go: a read model keyed by stream must not pass a scenario with two awards on one stream: %s", r.Detail)
	}
}

// The control: with its rowKeyField the same document passes on Go, where the
// round's stream and each award's row key differ in every given event.
func TestGoKeysRowsByRowKeyField(t *testing.T) {
	doc, err := Load(writeDoc(t, grantRoundDoc))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	results := goVerify(t, doc, mapped, "")
	if len(results) != 2 {
		t.Fatalf("want 2 scenarios, got %d", len(results))
	}
	for id, r := range results {
		if !r.Passed {
			t.Errorf("%s: %s", id, r.Detail)
		}
	}
}
