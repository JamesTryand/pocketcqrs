package emschema

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// openAPIOf writes a document's OpenAPI description and checks what a viewer
// needs of any of them: it is valid OpenAPI 3.1, and every $ref resolves.
func openAPIOf(t *testing.T, rel, lang string) map[string]any {
	t.Helper()
	doc, err := Load(fixture(t, rel))
	if err != nil {
		t.Fatal(err)
	}
	return openAPIDoc(t, doc, lang)
}

func openAPIDoc(t *testing.T, doc *Document, lang string) map[string]any {
	t.Helper()
	opts := Options{AggregateOverrides: map[string]string{"notify-shipping-partner": "shipmentNotice", "place-order": "order"}}
	mapped, err := Map(doc, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := OpenAPI(doc, mapped, opts, lang)
	if err != nil {
		t.Fatal(err)
	}
	again, err := OpenAPI(doc, mapped, opts, lang)
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("writing it twice gives two answers (%v)", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	validOpenAPI(t, out)
	return out
}

func validOpenAPI(t *testing.T, api map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/openapi-3.1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("openapi.json", schema); err != nil {
		t.Fatal(err)
	}
	compiled, err := c.Compile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := compiled.Validate(api); err != nil {
		t.Errorf("not valid OpenAPI 3.1: %v", err)
	}
	// that schema leaves the schemas inside unchecked: they are JSON Schema's
	if err := c.AddResource("described.json", api); err != nil {
		t.Fatal(err)
	}
	for name := range at(t, api, "components", "schemas").(map[string]any) {
		if _, err := c.Compile("described.json#/components/schemas/" + name); err != nil {
			t.Errorf("schema %s: %v", name, err)
		}
	}
	var refs func(v any)
	refs = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				at(t, api, strings.Split(strings.TrimPrefix(ref, "#/"), "/")...)
			}
			for _, x := range v {
				refs(x)
			}
		case []any:
			for _, x := range v {
				refs(x)
			}
		}
	}
	refs(api)
}

// at follows keys into v, failing the test at the first one missing.
func at(t *testing.T, v any, keys ...string) any {
	t.Helper()
	for i, k := range keys {
		m, _ := v.(map[string]any)
		next, ok := m[k]
		if !ok {
			t.Fatalf("nothing at %s", strings.Join(keys[:i+1], " > "))
		}
		v = next
	}
	return v
}

func messagesOf(t *testing.T, op any, status string) map[string]string {
	t.Helper()
	out := map[string]string{}
	examples := at(t, op, "responses", status, "content", "application/problem+json", "examples").(map[string]any)
	for _, e := range examples {
		body := at(t, e, "value").(map[string]any)
		reason, _ := body["reason"].(string)
		out[body["detail"].(string)] = reason
	}
	return out
}

func TestOpenAPISaysWhatACommandTakesAndHowItIsRefused(t *testing.T) {
	api := openAPIOf(t, "examples/refusals.json", "go")
	op := at(t, api, "paths", "/api/cqrs/booking/{id}/ChangeBooking", "post")
	if got, want := messagesOf(t, op, "400"), map[string]string{
		"booking does not exist":           "does-not-exist",
		"booking is held by an event plan": "",
		"duration must be positive":        "",
		"a booking lasts at most one day":  "",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("refusals %v, want %v", got, want)
	}
	payload := at(t, api, "components", "schemas", "BookingChangeBooking")
	if got := at(t, payload, "properties", "duration", "type"); got != "number" {
		t.Errorf("duration is %v, want number", got)
	}
	if got := at(t, payload, "required"); !reflect.DeepEqual(got, []any{"duration"}) {
		t.Errorf("required %v", got)
	}
	// the examples are the model's own accepted scenarios
	examples := at(t, op, "requestBody", "content", "application/json", "examples").(map[string]any)
	if len(examples) == 0 {
		t.Error("no example, though the model has accepted scenarios")
	}
	make := at(t, api, "paths", "/api/cqrs/booking/{id}/MakeBooking", "post")
	if got := messagesOf(t, make, "400")["booking already exists"]; got != "already-exists" {
		t.Errorf("a repeated create's reason is %q", got)
	}
}

// Every refusal an error scenario shows is there, though its rule is code.
func TestOpenAPITakesAHandWrittenRefusalFromItsScenario(t *testing.T) {
	doc, err := Load(fixture(t, "examples/refusals.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range doc.Slices {
		if s.CommandID == "change-booking" {
			doc.Slices[i].Scenarios = append(s.Scenarios, Scenario{ID: "by-hand", Name: "By hand", Kind: KindError,
				When: json.RawMessage(`{"commandId":"change-booking","data":{"duration":3}}`),
				Then: json.RawMessage(`{"error":{"message":"the room is being cleaned"}}`)})
		}
	}
	api := openAPIDoc(t, doc, "go")
	got := messagesOf(t, at(t, api, "paths", "/api/cqrs/booking/{id}/ChangeBooking", "post"), "400")
	if _, ok := got["the room is being cleaned"]; !ok {
		t.Errorf("not among %v", got)
	}
}

func TestOpenAPIReadsAreTheTargetLanguagesOwn(t *testing.T) {
	api := openAPIOf(t, "examples/read-access.json", "go")
	get := at(t, api, "paths", "/api/cqrs/rm/tickets", "get")
	about := at(t, get, "description").(string)
	for _, want := range []string{"Which tickets have been opened", "supervisor", "agentId"} {
		if !strings.Contains(about, want) {
			t.Errorf("the read does not say %q: %s", want, about)
		}
	}
	names := map[string]bool{}
	for _, p := range at(t, get, "parameters").([]any) {
		if n, ok := p.(map[string]any)["name"].(string); ok {
			names[n] = true
		}
	}
	for _, want := range []string{"teamId", "mine", "sort"} {
		if !names[want] {
			t.Errorf("no %q among the terms %v", want, names)
		}
	}
	at(t, api, "paths", "/api/cqrs/rm/tickets", "post")
	at(t, api, "paths", "/api/cqrs/rm/tickets/live", "get")
	row := at(t, api, "components", "schemas", "TicketsRow", "properties")
	at(t, row, "ticketId")
	at(t, row, "estimatedEffort")

	js := openAPIOf(t, "examples/read-access.json", "js")
	at(t, js, "paths", "/api/collections/tickets/records", "get")
	if _, ok := at(t, js, "paths").(map[string]any)["/api/cqrs/rm/tickets"]; ok {
		t.Error("the JS target serves no such route")
	}
}

// It names no server and holds no credential: where the program runs is not
// the model's to say.
func TestOpenAPINamesNoServer(t *testing.T) {
	if _, ok := openAPIOf(t, "examples/refusals.json", "go")["servers"]; ok {
		t.Error("it names a server")
	}
}

func TestOpenAPISaysWhichCommandsTheSystemSendsItself(t *testing.T) {
	api := openAPIOf(t, "v3.1.1/examples/order-fulfillment.json", "go")
	said := 0
	for path, item := range at(t, api, "paths").(map[string]any) {
		if op, ok := item.(map[string]any)["post"].(map[string]any); ok && strings.HasPrefix(path, "/api/cqrs/") {
			if strings.Contains(op["description"].(string), "The system normally sends this itself") {
				said++
			}
		}
	}
	if said == 0 {
		t.Error("no automation's command says so")
	}
}

// Every worked example is described, in both languages where both generate it.
func TestOpenAPIDescribesEveryExample(t *testing.T) {
	for _, name := range []string{"brought-forward", "conditional-outcomes", "for-each-row", "hand-projection", "minimal",
		"outcome-copies", "repeated-outcomes", "rows-per-list-item", "several-key-fields",
		"state-ownership", "web-name"} {
		for _, lang := range []string{"go", "js"} {
			if name == "repeated-outcomes" && lang == "js" {
				continue // personal data: the JS target refuses it, below
			}
			t.Run(name+" "+lang, func(t *testing.T) { openAPIOf(t, "examples/"+name+".json", lang) })
		}
	}
}

func TestOpenAPIRefusesWhatTheTargetDoesNotGenerate(t *testing.T) {
	doc, err := Load(fixture(t, "examples/repeated-outcomes.json"))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"js": "personal data", "rust": "--lang wants"} {
		if _, err := OpenAPI(doc, mapped, Options{}, lang); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", lang, err, want)
		}
	}
}
