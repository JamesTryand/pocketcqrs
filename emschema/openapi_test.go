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
	examplesFit(t, c, api)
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

// examplesFit puts every request example through the schema beside it: what
// the model shows being accepted, a client held to the file must be able to send.
func examplesFit(t *testing.T, c *jsonschema.Compiler, api map[string]any) {
	t.Helper()
	for path, item := range at(t, api, "paths").(map[string]any) {
		op, _ := item.(map[string]any)["post"].(map[string]any)
		body, ok := op["requestBody"].(map[string]any)
		if !ok {
			continue
		}
		media := at(t, body, "content", "application/json").(map[string]any)
		ref, ok := media["schema"].(map[string]any)["$ref"].(string)
		if !ok {
			continue
		}
		schema, err := c.Compile("described.json" + ref)
		if err != nil {
			t.Fatal(err)
		}
		examples, _ := media["examples"].(map[string]any)
		for name, e := range examples {
			if err := schema.Validate(at(t, e, "value")); err != nil {
				t.Errorf("%s: its own example %q does not fit: %v", path, name, err)
			}
		}
	}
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
	doc, err := Load(fixture(t, "v3.1.1/examples/order-fulfillment.json"))
	if err != nil {
		t.Fatal(err)
	}
	// a call to the outside comes back as one of two commands, and nobody
	// sends either
	doc.Commands["give-up-notice"] = Command{Name: "Give Up Notice", Aggregate: "shipmentNotice",
		Fields: []Field{{Name: "orderId", Type: "uuid", IDAttribute: true}}}
	doc.Events["notice-given-up"] = Event{Name: "Notice Given Up", Aggregate: "shipmentNotice", SwimlaneID: doc.Swimlanes[0].ID}
	for i, s := range doc.Slices {
		if s.CommandID == "notify-shipping-partner" {
			doc.Slices[i].Effect = &Effect{SwimlaneID: s.SwimlaneID,
				GaveUp: EffectGaveUp{CommandID: "give-up-notice", ResultEventIDs: []string{"notice-given-up"}}}
		}
	}
	got := map[string]bool{}
	for path, item := range at(t, openAPIDoc(t, doc, "go"), "paths").(map[string]any) {
		if op, ok := item.(map[string]any)["post"].(map[string]any); ok && !strings.HasPrefix(path, "/api/cqrs/rm/") {
			got[path[strings.LastIndex(path, "/")+1:]] = strings.Contains(op["description"].(string), "The system normally sends this itself")
		}
	}
	want := map[string]bool{"PlaceOrder": false, "ShipOrder": true, "NotifyShippingPartner": true, "GiveUpNotice": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent by the system: %v, want %v", got, want)
	}
}

// The refusals every program gives are there though no scenario shows them.
func TestOpenAPIHasTheRefusalsTheProgramGivesAnyway(t *testing.T) {
	years := openAPIOf(t, "examples/brought-forward.json", "go")
	n := 0
	for path, item := range at(t, years, "paths").(map[string]any) {
		if strings.HasPrefix(path, "/api/cqrs/rm/") {
			continue
		}
		n++
		closed := 0
		for m := range messagesOf(t, item.(map[string]any)["post"], "400") {
			if strings.Contains(m, "is closed: ") {
				closed++
			}
		}
		if closed != 1 {
			t.Errorf("%s says %d times that a closed stream refuses it, want once", path, closed)
		}
	}
	if n < 3 {
		t.Fatalf("only %d commands looked at", n)
	}

	doc, err := Load(fixture(t, "examples/for-each-row.json"))
	if err != nil {
		t.Fatal(err)
	}
	ended := 0
	for _, item := range at(t, openAPIDoc(t, doc, "js"), "paths").(map[string]any) {
		op, ok := item.(map[string]any)["post"]
		if !ok {
			continue
		}
		if _, ok := messagesOf(t, op, "400")["membership has ended and cannot begin again"]; ok {
			ended++
		}
	}
	if ended != 1 {
		t.Errorf("%d commands say an ended membership cannot begin again, want 1", ended)
	}
}

func TestOpenAPISaysWhoIsForbidden(t *testing.T) {
	doc, err := Load(fixture(t, "examples/refusals.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := doc.Commands["make-booking"]
	c.RequiredRole = RoleList{"host"}
	doc.Commands["make-booking"] = c
	api := openAPIDoc(t, doc, "go")
	got := messagesOf(t, at(t, api, "paths", "/api/cqrs/booking/{id}/MakeBooking", "post"), "403")
	if _, ok := got["not authorized to issue MakeBooking on booking"]; !ok || len(got) != 1 {
		t.Errorf("forbidden with %v", got)
	}
}

// The terms are what the read route compares with (queryroute's
// TestATermIsReadAsItsColumn): true or false, and a day or a moment.
func TestOpenAPITermsAreWhatTheRouteTakes(t *testing.T) {
	doc, err := Load(fixture(t, "examples/read-access.json"))
	if err != nil {
		t.Fatal(err)
	}
	rm := doc.ReadModels["tickets"]
	rm.Fields = append(rm.Fields, Field{Name: "urgent", Type: "boolean"}, Field{Name: "openedOn", Type: "date"}, Field{Name: "batchId", Type: "uuid"})
	doc.ReadModels["tickets"] = rm
	api := openAPIDoc(t, doc, "go")
	terms := at(t, api, "paths", "/api/cqrs/rm/tickets", "post", "requestBody", "content", "application/json", "schema", "properties")
	if got := at(t, terms, "urgent", "type"); got != "boolean" {
		t.Errorf("a yes or no is searched by %v, want true or false", got)
	}
	if about := at(t, terms, "openedOn", "description").(string); !strings.Contains(about, "2026-12-28`") || !strings.Contains(about, "T09:30:00Z") {
		t.Errorf("a date does not say how to write it: %s", about)
	}
	// an id nothing has set reads as empty text, which is no uuid
	row := at(t, api, "components", "schemas", "TicketsRow", "properties", "batchId").(map[string]any)
	if _, ok := row["format"]; ok {
		t.Errorf("a row's uuid promises a format: %v", row)
	}
}

func TestOpenAPIShowsPersonalDataAsItReads(t *testing.T) {
	api := openAPIOf(t, "examples/repeated-outcomes.json", "go")
	amount := at(t, api, "components", "schemas", "AwardsRow", "properties", "amount")
	if any, _ := at(t, amount, "anyOf").([]any); len(any) != 3 {
		t.Errorf("personal data reads as %v, want its value, redacted or null", amount)
	}
}

// A field is described under the name the program reads.
func TestOpenAPIUsesTheNamesTheProgramReads(t *testing.T) {
	doc, err := Load(fixture(t, "examples/refusals.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := doc.Commands["make-booking"]
	c.Fields = append(c.Fields, Field{Name: "room-size", Type: "integer"})
	doc.Commands["make-booking"] = c
	for i, s := range doc.Slices {
		if s.CommandID == "make-booking" {
			doc.Slices[i].Scenarios = append(s.Scenarios, Scenario{ID: "sized", Name: "Sized", Kind: KindStateChange,
				When: json.RawMessage(`{"commandId":"make-booking","data":{"duration":3,"room-size":4}}`),
				Then: json.RawMessage(`{"events":[{"eventId":"booking-made"}]}`)})
		}
	}
	api := openAPIDoc(t, doc, "go")
	at(t, api, "components", "schemas", "BookingMakeBooking", "properties", "roomSize")
	op := at(t, api, "paths", "/api/cqrs/booking/{id}/MakeBooking", "post")
	at(t, op, "requestBody", "content", "application/json", "examples", "sized", "value", "roomSize")
}

// Every worked example is described, in both languages where both generate it.
func TestOpenAPIDescribesEveryExample(t *testing.T) {
	for _, name := range []string{"brought-forward", "conditional-outcomes", "counting", "notes-and-questions", "for-each-row", "hand-projection", "minimal",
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
	for lang, want := range map[string]string{"js": "personal-data", "rust": "--lang wants"} {
		if _, err := OpenAPI(doc, mapped, Options{}, lang); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", lang, err, want)
		}
	}
}
