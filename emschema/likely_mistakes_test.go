package emschema

import (
	"strings"
	"testing"
)

func warningsOf(t *testing.T, body, about string) []string {
	t.Helper()
	doc, err := Load(writeDoc(t, body))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, w := range mapped.Report.Warnings {
		if strings.Contains(w, about) {
			out = append(out, w)
		}
	}
	return out
}

// A row meant for each award, kept under the round because no rowKeyField is
// named, is reported; naming it ends the report.
func TestARowKeptUnderAnothersIDIsReported(t *testing.T) {
	keyed := strings.Replace(grantRoundDoc, `"fields":[{"name":"awardId","type":"string"},{"name":"recipientId"`,
		`"fields":[{"name":"awardId","type":"string","idAttribute":true},{"name":"recipientId"`, 1)
	if keyed == grantRoundDoc {
		t.Fatal("the fixture changed")
	}
	if got := warningsOf(t, keyed, "takes it over"); len(got) != 0 {
		t.Errorf("rowKeyField is named, yet: %v", got)
	}
	got := warningsOf(t, strings.Replace(keyed, `"rowKeyField":"awardId",`, "", 1), "takes it over")
	if len(got) != 1 || !strings.Contains(got[0], "grant-awarded, award-reversed") || !strings.Contains(got[0], `"rowKeyField": ["grantRoundId","awardId"]`) ||
		!strings.Contains(got[0], "idAttribute") || !strings.Contains(got[0], "alone only if") {
		t.Errorf("want one warning naming both events and the key, got %v", got)
	}
}

const markAccountDoc = `{"eventModelingSchemaVersion":"6.4.2","id":"p","name":"P",
	"swimlanes":[{"id":"s","name":"S","kind":"team"}],
	"events":{
		"account-opened":{"name":"Account Opened","swimlaneId":"s","aggregate":"account","fields":[{"name":"accountId","type":"string","idAttribute":true}]},
		"account-marked":{"name":"Account Marked","swimlaneId":"s","aggregate":"account","fields":[{"name":"accountId","type":"string","idAttribute":true}]},
		"order-paid":{"name":"Order Paid","swimlaneId":"s","aggregate":"order","fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string"}]}},
	"commands":{
		"open-account":{"name":"Open Account","aggregate":"account","fields":[{"name":"accountId","type":"string","idAttribute":true}]},
		"mark-account":{"name":"Mark Account","aggregate":"account","fields":[{"name":"accountId","type":"string","idAttribute":true}]},
		"pay-order":{"name":"Pay Order","aggregate":"order","fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string"}]}},
	"readModels":{"orders":{"name":"Orders","builtFromEventIds":["order-paid"],"fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string"}]}},
	"automations":{"mark":{"name":"Mark"}},
	"screens":{"sc":{"name":"Sc"}},
	"slices":[
		{"id":"open","name":"Open","pattern":"stateChange","swimlaneId":"s","status":"planned","screenId":"sc","commandId":"open-account","eventIds":["account-opened"],"scenarios":[
			{"id":"opened","name":"opened","kind":"stateChange","given":[],"when":{"commandId":"open-account","data":{"accountId":"a1"}},"then":{"events":[{"eventId":"account-opened","data":{"accountId":"a1"}}]}}]},
		{"id":"pay","name":"Pay","pattern":"stateChange","swimlaneId":"s","status":"planned","screenId":"sc","commandId":"pay-order","eventIds":["order-paid"],"scenarios":[
			{"id":"paid","name":"paid","kind":"stateChange","given":[],"when":{"commandId":"pay-order","data":{"orderId":"o1","accountId":"a1"}},"then":{"events":[{"eventId":"order-paid","data":{"orderId":"o1","accountId":"a1"}}]}}]},
		{"id":"mark","name":"Mark","pattern":"automation","swimlaneId":"s","status":"planned","automationId":"mark","triggerEventIds":["order-paid"],"targetIdField":"accountId","commandId":"mark-account","resultEventIds":["account-marked"],"scenarios":[
			{"id":"marked","name":"marked","kind":"stateChange","given":[GIVEN],"when":{"commandId":"mark-account","data":{"accountId":"a1"}},"then":{"events":[{"eventId":"account-marked","data":{"accountId":"a1"}}]}}]}]}`

// An automation whose command only starts an account that another command can
// have started already is reported; a scenario that begins with the account
// there ends the report.
func TestAnAutomationThatOnlyStartsWhatAnotherStartsIsReported(t *testing.T) {
	fresh := strings.Replace(markAccountDoc, "GIVEN", "", 1)
	got := warningsOf(t, fresh, "already there")
	if len(got) != 1 || !strings.Contains(got[0], "mark-account") || !strings.Contains(got[0], "OpenAccount") {
		t.Errorf("want one warning naming both commands, got %v", got)
	}
	there := strings.Replace(markAccountDoc, "GIVEN", `{"eventId":"account-opened","data":{"accountId":"a1"}}`, 1)
	if got := warningsOf(t, there, "already there"); len(got) != 0 {
		t.Errorf("a scenario begins with the account there, yet: %v", got)
	}
	// a scenario shows it refused, so the refusal is meant
	marked := `"then":{"events":[{"eventId":"account-marked","data":{"accountId":"a1"}}]}}`
	refused := strings.Replace(fresh, marked, marked+`,{"id":"refused","name":"refused","kind":"error","given":[{"eventId":"account-opened","data":{"accountId":"a1"}}],
		"when":{"commandId":"mark-account","data":{"accountId":"a1"}},"then":{"error":{"message":"account already exists"}}}`, 1)
	if refused == fresh {
		t.Fatal("the fixture changed")
	}
	if got := warningsOf(t, refused, "already there"); len(got) != 0 {
		t.Errorf("a scenario shows the refusal, yet: %v", got)
	}
	// the account goes by the order's own id, one for each order: starting it is what the automation is for
	own := strings.ReplaceAll(fresh, `"fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string"}]`,
		`"fields":[{"name":"orderId","type":"string"},{"name":"accountId","type":"string","idAttribute":true}]`)
	if own == fresh {
		t.Fatal("the fixture changed")
	}
	if got := warningsOf(t, own, "already there"); len(got) != 0 {
		t.Errorf("the target is the order's own id, yet: %v", got)
	}
}

// A refusal shown for a request the gateway refuses before it is decided is
// reported: a caller from outside never reads the scenario's words.
func TestARefusalTheGatewayMakesFirstIsReported(t *testing.T) {
	const payRefused = `{"id":"no-account","name":"No account","kind":"error","given":[],"when":{"commandId":"pay-order","data":DATA},"then":{"error":{"message":"say whose order it is"}}},`
	about := func(change func(doc string) string, data string) []string {
		doc := strings.Replace(markAccountDoc, "GIVEN", "", 1)
		with := strings.Replace(doc, `{"id":"paid"`, strings.Replace(payRefused, "DATA", data, 1)+`{"id":"paid"`, 1)
		if with == doc {
			t.Fatal("the fixture changed")
		}
		return warningsOf(t, change(with), "is refused before")
	}
	same := func(doc string) string { return doc }
	for _, data := range []string{`{"orderId":"o1"}`, `{"orderId":"o1","accountId":null}`} {
		got := about(same, data)
		if len(got) != 1 || !strings.Contains(got[0], "pay-order") || !strings.Contains(got[0], `"accountId"`) || !strings.Contains(got[0], "no-account") {
			t.Errorf("%s: want one warning naming the command, the field and the scenario, got %v", data, got)
		}
	}
	if got := about(same, `{"orderId":"o1","accountId":""}`); len(got) != 0 {
		t.Errorf("empty words are a value, for the command's own rules: %v", got)
	}
	optional := func(doc string) string {
		return strings.Replace(doc, `"pay-order":{"name":"Pay Order","aggregate":"order","fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string"}]`,
			`"pay-order":{"name":"Pay Order","aggregate":"order","fields":[{"name":"orderId","type":"string","idAttribute":true},{"name":"accountId","type":"string","optional":true}]`, 1)
	}
	if got := about(optional, `{"orderId":"o1"}`); len(got) != 0 {
		t.Errorf("the field may be left out: %v", got)
	}
	// who may send it is asked first
	sender := func(doc string) string {
		return strings.Replace(doc, "say whose order it is", "not authorized to issue PayOrder on order", 1)
	}
	if got := about(sender, `{"orderId":"o1"}`); len(got) != 0 {
		t.Errorf("refused for its sender, before that: %v", got)
	}
	// sent by another system: no request from outside carries it
	linked := func(doc string) string {
		return strings.Replace(strings.Replace(doc, `"status":"planned","screenId":"sc","commandId":"pay-order"`, `"status":"planned","commandId":"pay-order"`, 1),
			`{"name":"Pay Order",`, `{"name":"Pay Order","public":{"version":1},`, 1)
	}
	if got := about(linked, `{"orderId":"o1"}`); len(got) != 0 {
		t.Errorf("nobody outside sends it: %v", got)
	}
}
