package emschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/scaffold"
)

// OpenAPIVersion is the OpenAPI ("Swagger") version OpenAPI writes.
const OpenAPIVersion = "3.1.0"

// OpenAPI describes the HTTP surface of the program a document generates, as
// an OpenAPI document: one operation per command on the gateway, and one read
// (and its live stream) per read model, with the refusals and examples the
// document gives. It is for whoever writes a client.
//
// Everything in it comes from the document and from the frozen gateway
// contract (docs/reference/gateway.md). It names no server and no credential:
// where the program runs is its deployment's to say. A refusal decided in
// hand-written code is known only from the error scenario that shows it.
//
// lang is the target the reads belong to: "go" serves /api/cqrs/rm/, "js" is
// read through PocketBase's own record API.
func OpenAPI(doc *Document, mapped *Mapped, opts Options, lang string) ([]byte, error) {
	if lang != "go" && lang != "js" {
		return nil, fmt.Errorf("--lang wants \"js\" or \"go\", got %q", lang)
	}
	w := &openAPI{doc: doc, opts: opts, lang: lang}
	paths, tags := object{}, []any{}
	reads := object{}
	for _, d := range mapped.Domains {
		// what the target refuses to generate has no API to describe
		if err := generates(d, lang); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, c := range d.Commands {
			if seen[c.Name] {
				continue // sent by several slices, taken once
			}
			seen[c.Name] = true
			paths.set("/api/cqrs/"+d.Aggregate+"/{id}/"+c.Name, object{{"post", w.command(d, c)}})
		}
		if len(seen) > 0 {
			tags = append(tags, object{{"name", d.Aggregate}, {"description", "Commands on one " + decider.AggregateWords(d.Aggregate) + "."}})
		}
		for _, rm := range d.ReadModels {
			w.read(&reads, rm)
		}
	}
	if len(reads) > 0 {
		tags = append(tags, object{{"name", readTag}, {"description", "Views to read, and to follow as they change."}})
	}
	about := paragraphs(doc.Description, "Written from the model by `pocketcqrs schema openapi`: change the model, not this file.")
	info := object{{"title", doc.Name}, {"description", about}, {"version", "0.0.0"}}
	schemas := append(object{}, w.schemas...)
	schemas = append(schemas, openAPISchemas(lang)...)
	api := object{
		{"openapi", OpenAPIVersion},
		{"info", info},
		{"security", []any{object{{"token", []any{}}}}},
		{"tags", tags},
		{"paths", append(paths, reads...)},
		{"components", object{
			{"securitySchemes", object{{"token", object{{"type", "http"}, {"scheme", "bearer"},
				{"description", "The signed-in caller's own token: one this program issued or, where its deployment names a sign-in server, that server's access token."}}}}},
			{"parameters", object{{"IdempotencyKey", object{
				{"name", "Idempotency-Key"}, {"in", "header"}, {"required", false},
				{"description", "Your own key for this request. Once a request with it has been accepted, " +
					"sending the same one again gives that answer again instead of doing it twice. Without it, a retry can apply twice."},
				{"schema", object{{"type", "string"}, {"maxLength", 200}}}}}}},
			{"responses", openAPIResponses()},
			{"schemas", schemas},
		}},
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(api); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

const readTag = "views"

func generates(d scaffold.Domain, lang string) (err error) {
	if lang == "go" {
		_, err = d.GenerateGo()
	} else {
		_, err = d.Generate()
	}
	if err != nil {
		return fmt.Errorf("--lang %s cannot generate %s: %w", lang, d.Aggregate, err)
	}
	return nil
}

type openAPI struct {
	doc     *Document
	opts    Options
	lang    string
	schemas object
}

// object is a JSON object that keeps its order: a field's place in the
// document is worth more to a reader than its place in the alphabet, and the
// same document is always written the same way.
type object []member

type member struct {
	key   string
	value any
}

// set replaces key's value, or adds it at the end.
func (o *object) set(key string, value any) {
	for i := range *o {
		if (*o)[i].key == key {
			(*o)[i].value = value
			return
		}
	}
	*o = append(*o, member{key, value})
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := enc.Encode(m.key); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := enc.Encode(m.value); err != nil {
			return nil, fmt.Errorf("%s: %w", m.key, err)
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func ref(kind, name string) object { return object{{"$ref", "#/components/" + kind + "/" + name}} }

func paragraphs(parts ...string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}

// ---- commands ----

func (w *openAPI) command(d scaffold.Domain, c scaffold.Command) object {
	agg := d.Aggregate
	id, def := w.commandDef(agg, c.Name)
	words := decider.AggregateWords(agg)
	fields := w.commandFields(id, def)

	types := make([]any, 0, len(c.Events))
	for _, e := range c.Events {
		types = append(types, e.Name)
	}
	recorded := object{{"allOf", []any{ref("schemas", "RecordedEvent"),
		object{{"properties", object{{"type", object{{"enum", types}}}}}}}}}
	name := scaffold.ExportName(agg) + c.Name
	w.schemas.set(name, objectSchema(fields, false))

	body := object{{"schema", ref("schemas", name)}}
	if ex := w.accepted(id, def); len(ex) > 0 {
		body.set("examples", ex)
	}
	needsBody := false
	for _, f := range fields {
		needsBody = needsBody || !f.Optional
	}
	refused, forbidden := w.refusals(id, d, c)
	responses := object{
		{"200", object{{"description", "Done. What was recorded, or an empty list when there was nothing to record."},
			{"content", object{{"application/json", object{{"schema", object{{"type", "object"}, {"required", []any{"events"}},
				{"properties", object{{"events", object{{"type", "array"}, {"items", recorded}}}}}}}}}}}}},
		{"400", problemResponse("Refused, or not a request this command can read. Sending it again gives the same answer until something changes. "+
			"Decide on `reason` where there is one, never on the words.", 400, refused)},
		{"401", ref("responses", "NotSignedIn")},
		{"403", problemResponse("This caller may not send it.", 403, forbidden)},
	}
	for _, r := range []member{{"404", "NoSuchAddress"}, {"409", "Overtaken"}, {"410", "Erased"}, {"422", "KeyReused"},
		{"500", "Failed"}, {"503", "NotTaken"}, {"504", "NotKnown"}} {
		responses.set(r.key, ref("responses", r.value.(string)))
	}
	return object{
		{"operationId", agg + "_" + c.Name},
		{"tags", []any{agg}},
		{"summary", orElse(def.Name, c.Name)},
		{"description", paragraphs(def.Description, def.Reason, w.sentItself(id), w.whoMaySend(def, c))},
		{"parameters", []any{
			object{{"name", "id"}, {"in", "path"}, {"required", true}, {"description", "Which " + words + "." + idFieldNote(fields)},
				{"schema", object{{"type", "string"}}}},
			ref("parameters", "IdempotencyKey"),
		}},
		{"requestBody", object{{"required", needsBody}, {"content", object{{"application/json", body}}}}},
		{"responses", responses},
	}
}

// commandDef finds the document's command behind a generated one, by the
// names the generated code registers.
func (w *openAPI) commandDef(agg, name string) (string, Command) {
	for _, id := range sortedKeys(w.doc.Commands) {
		c := w.doc.Commands[id]
		owner := orElse(c.Aggregate, w.opts.AggregateOverrides[id])
		if TypeName(c.Name, id) == name && LowerFirst(scaffold.SanitizeName(owner)) == agg {
			return id, c
		}
	}
	return "", Command{Name: name}
}

// commandFields are the command's fields by the names the program reads. One an
// accepted scenario leaves out is not required, whatever the document says: the
// program takes the command without it.
func (w *openAPI) commandFields(id string, def Command) []Field {
	out := append([]Field{}, def.Fields...)
	whens := acceptedWhens(w.doc, id)
	for i, f := range out {
		out[i].Name = scaffold.SanitizeName(f.Name)
		out[i].Optional = mayBeLeftOut(f, whens)
	}
	return out
}

// mayBeLeftOut: the document calls the field optional, or shows the command
// accepted without it.
func mayBeLeftOut(f Field, whens []acceptedWhen) bool {
	return f.Optional || slices.ContainsFunc(whens, func(w acceptedWhen) bool {
		_, sent := w.fields[f.Name]
		return !sent
	})
}

func idFieldNote(fields []Field) string {
	for _, f := range fields {
		if f.IDAttribute {
			return " The same value as `" + f.Name + "` in the body."
		}
	}
	return ""
}

// sentItself says so for a command only automations send: the gateway takes
// it, but no client is meant to send it.
func (w *openAPI) sentItself(id string) string {
	var by []string
	for _, s := range w.doc.Slices {
		switch {
		case s.CommandID == id && s.Pattern != PatternAutomation:
			return ""
		case s.CommandID == id, s.Effect != nil && s.Effect.GaveUp.CommandID == id:
			by = append(by, s.Name)
		}
	}
	if len(by) == 0 {
		return ""
	}
	return "The system normally sends this itself (" + strings.Join(by, ", ") + ")."
}

func roles(list []string) string {
	quoted := make([]string, len(list))
	for i, r := range list {
		quoted[i] = "`" + r + "`"
	}
	if len(quoted) == 1 {
		return "the role " + quoted[0]
	}
	return "one of the roles " + strings.Join(quoted, ", ")
}

func (w *openAPI) whoMaySend(def Command, c scaffold.Command) string {
	var rules []string
	if len(def.RequiredRole) > 0 {
		rules = append(rules, "a caller with "+roles(def.RequiredRole))
	}
	if g := def.FieldGatedRole; g != nil {
		value, _ := json.Marshal(g.Value)
		rules = append(rules, fmt.Sprintf("when `%s` is `%s`, a caller with %s", g.Field, value, roles(g.RequiredRole)))
	}
	if c.OwnedBy != nil {
		rules = append(rules, "the one named in its `"+c.OwnedBy.StateField+"`")
	}
	if o := def.RequiredOwnership; o != nil && o.Via != nil {
		rules = append(rules, "the owner, `"+o.Via.OwnerField+"` in "+w.viewName(o.Via.ReadModelID)+orRole(o.BypassRoles))
	}
	if s := def.Scope; s != nil {
		rules = append(rules, "a member, `"+s.MemberOfVia.ActorField+"` in "+w.viewName(s.MemberOfVia.ReadModelID)+orRole(s.BypassRoles))
	}
	switch len(rules) {
	case 0:
		return "**Who may send it:** any signed-in caller."
	case 1:
		return "**Who may send it:** " + rules[0] + "."
	}
	return "**Who may send it**, all of these holding:\n\n- " + strings.Join(rules, "\n- ")
}

func orRole(bypass []string) string {
	if len(bypass) == 0 {
		return ""
	}
	return ", or a caller with " + roles(bypass)
}

func (w *openAPI) viewName(id string) string { return orElse(w.doc.ReadModels[id].Name, id) }

type acceptedWhen struct {
	scenario Scenario
	data     json.RawMessage
	fields   map[string]json.RawMessage
}

// acceptedWhens are the document's own examples of the command being accepted
// that say what it carried.
func acceptedWhens(doc *Document, id string) (out []acceptedWhen) {
	for _, s := range doc.Slices {
		for _, sc := range s.Scenarios {
			if sc.Kind != KindStateChange {
				continue
			}
			when, err := sc.CommandRef()
			if err != nil || when.CommandID != id || len(when.Data) == 0 {
				continue
			}
			a := acceptedWhen{scenario: sc, data: when.Data}
			if json.Unmarshal(when.Data, &a.fields) == nil {
				out = append(out, a)
			}
		}
	}
	return out
}

func (w *openAPI) accepted(id string, def Command) object {
	out := object{}
	var seen []any
	for _, a := range acceptedWhens(w.doc, id) {
		var v any
		if json.Unmarshal(a.data, &v) != nil || containsEqual(seen, v) {
			continue
		}
		seen = append(seen, v)
		out.set(a.scenario.ID, object{{"summary", a.scenario.Name}, {"value", asRead(a, def.Fields)}})
	}
	return out
}

// asRead is an example's data by the names the program reads: as written,
// unless the document names a field in a way no program can.
func asRead(a acceptedWhen, fields []Field) any {
	renamed := false
	for _, f := range fields {
		if to := scaffold.SanitizeName(f.Name); to != f.Name {
			if v, ok := a.fields[f.Name]; ok {
				delete(a.fields, f.Name)
				a.fields[to], renamed = v, true
			}
		}
	}
	if renamed {
		return a.fields
	}
	return a.data
}

func containsEqual(list []any, v any) bool {
	for _, x := range list {
		if reflect.DeepEqual(x, v) {
			return true
		}
	}
	return false
}

// quoted is what a refusal quotes: an id, which is each program's own.
var quoted = regexp.MustCompile(`"[^"]*"`)

type refusal struct{ reason, message string }

// refusals are the command's own answers of 400 and of 403: the generated
// ones, the document's declared ones, and then any other its error scenarios
// show, whose rule is hand-written.
func (w *openAPI) refusals(id string, d scaffold.Domain, c scaffold.Command) (refused, forbidden []refusal) {
	agg, said, naming := d.Aggregate, map[string]bool{}, map[string]bool{}
	add := func(to *[]refusal, r refusal) {
		if r.message != "" && !said[r.message] {
			said[r.message] = true
			*to = append(*to, r)
		}
	}
	if c.OwnedBy != nil {
		add(&forbidden, refusal{message: c.OwnedBy.Message})
	}
	if p := c.Authorize; p != nil {
		if p.Scope != nil {
			add(&forbidden, refusal{message: p.Scope.Message})
		}
		if len(p.RequiredRole) > 0 || p.FieldGatedRole != nil || p.Ownership != nil || p.Scope != nil && p.Scope.Message == "" {
			add(&forbidden, refusal{message: cmdauth.NotAuthorized(c.Name, agg)})
		}
	}
	if c.RequiresExisting {
		add(&refused, refusal{decider.ReasonDoesNotExist, decider.DoesNotExistMessage(agg)})
	}
	if c.Once {
		add(&refused, refusal{decider.ReasonAlreadyExists, decider.AlreadyExistsMessage(agg)})
	}
	if d.RefusesToBeginAgain(c) {
		add(&refused, refusal{message: decider.EndedMessage(agg)})
	}
	// the registry's own, of a stream continued by another: they name ids, so a
	// scenario showing one is the same refusal
	for _, e := range eventsOf(d) {
		if e.CarriesTo != "" {
			m := decider.ClosedMessage(agg, "this one", "the next")
			naming[quoted.ReplaceAllString(m, "")] = true
			add(&refused, refusal{message: m})
		}
	}
	for _, e := range c.Events {
		if e.Continues != "" {
			m := decider.ContinuedMessage(agg, "that one", "another")
			naming[quoted.ReplaceAllString(m, "")] = true
			add(&refused, refusal{message: m})
		}
	}
	for _, r := range c.Refusals {
		add(&refused, refusal{message: r.Message})
	}
	for _, s := range w.doc.Slices {
		for _, sc := range s.Scenarios {
			if sc.Kind != KindError {
				continue
			}
			when, err := sc.CommandRef()
			if err != nil || when.CommandID != id {
				continue
			}
			if then, err := sc.ErrorThen(); err == nil && !naming[quoted.ReplaceAllString(then.Error.Message, "")] {
				add(&refused, refusal{message: then.Error.Message})
			}
		}
	}
	return refused, forbidden
}

func eventsOf(d scaffold.Domain) []scaffold.Event {
	out := append([]scaffold.Event{}, d.Folds...)
	for _, c := range d.Commands {
		out = append(out, c.Events...)
	}
	return out
}

func problemResponse(about string, status int, refusals []refusal) object {
	media := object{{"schema", ref("schemas", "Problem")}}
	if len(refusals) > 0 {
		title := map[int]string{400: "Bad Request", 403: "Forbidden"}[status]
		examples := object{}
		for i, r := range refusals {
			body := object{{"status", status}, {"title", title}, {"detail", r.message}}
			key := fmt.Sprintf("refusal-%d", i+1)
			if r.reason != "" {
				body.set("reason", r.reason)
				key = r.reason
			}
			examples.set(key, object{{"summary", r.message}, {"value", body}})
		}
		media.set("examples", examples)
	}
	return object{{"description", about}, {"content", object{{"application/problem+json", media}}}}
}

// ---- reads ----

func (w *openAPI) read(paths *object, rm scaffold.ReadModel) {
	def := w.readDef(rm.Collection)
	row := scaffold.ExportName(rm.Collection) + "Row"
	fields := def.Fields
	if !hasField(fields, rm.Key) {
		fields = append([]Field{{Name: rm.Key, Type: "string", Description: "Names the row."}}, fields...)
	}
	w.schemas.set(row, objectSchema(fields, true))

	summary := orElse(def.Name, rm.Collection)
	about := []string{def.Question, def.Description, w.whoMayRead(def, rm)}
	op := func(name, summary string, extra ...string) object {
		o := object{{"operationId", name}, {"tags", []any{readTag}}, {"summary", summary},
			{"description", paragraphs(append(append([]string{}, about...), extra...)...)}}
		if rm.Public {
			o.set("security", []any{})
		}
		return o
	}
	if w.lang == "js" {
		get := op(rm.Collection+"_read", summary, "To follow it as it changes, subscribe to the collection with PocketBase's realtime API.")
		get.set("parameters", []any{
			pageParam("page", 1, 0), pageParam("perPage", 30, 1000),
			queryParam("sort", "A field to order by; `-` before it for descending.", object{{"type", "string"}}),
			queryParam("filter", "PocketBase's filter syntax, such as `"+rm.Key+" = \"...\"`.", object{{"type", "string"}}),
		})
		get.set("responses", object{
			{"200", jsonResponse("The rows this caller may see; none when there are none they may.", pageSchema(row, "totalItems", "totalPages"))},
			{"400", jsonResponse("A filter or sort it cannot read.", ref("schemas", "ReadProblem"))},
		})
		paths.set("/api/collections/"+rm.Collection+"/records", object{{"get", get}})
		return
	}

	var params []any
	terms := object{}
	term := func(name, about string, schema object) {
		params = append(params, queryParam(name, about, schema))
		described := append(object{}, schema...)
		described.set("description", about)
		terms.set(name, described)
	}
	searched := map[string]bool{}
	for _, f := range rm.Filters {
		if f.Kind == scaffold.FilterMatch {
			searched[f.Param] = true
			how := map[string]string{MatchModeExact: "is exactly", MatchModePrefix: "starts with", MatchModeContains: "contains"}[f.Mode]
			schema := object{{"type", "string"}}
			if f.MinPrefixLength > 0 {
				schema.set("minLength", f.MinPrefixLength)
			}
			term(f.Param, "Only rows whose `"+f.Field+"` "+how+" this.", schema)
		}
	}
	if rm.SelfAccess != nil && rm.SelfAccess.Param != "" {
		term(rm.SelfAccess.Param, "Only the caller's own rows, whatever value it is given.", object{{"type", "string"}})
		searched[rm.SelfAccess.Param] = true
	}
	for _, f := range fields {
		if f.PII || searched[f.Name] || FoldType(f) == "json" {
			continue // encrypted, already a term, or a list: nothing to compare with
		}
		about, schema := "Only rows whose `"+f.Name+"` is this.", fieldType(f, true)
		switch f.Type { // what the route compares with, not what a row shows
		case "boolean":
			about, schema = about+" true or false.", object{{"type", "boolean"}}
		case "date", "dateTime":
			about += " A day (`2026-12-28`) finds all of that day, in UTC; a moment (`2026-12-28T09:30:00Z`) finds that moment."
		}
		term(f.Name, about, schema)
	}
	term("sort", "A field to order by; `-` before it for descending.", object{{"type", "string"}})
	live := append([]any{}, params...)
	for _, p := range []struct {
		name     string
		def, max int
	}{{"page", 1, 0}, {"perPage", 50, 500}} {
		params, live = append(params, pageParam(p.name, p.def, p.max)), append(live, pageParam(p.name, p.def, p.max))
		terms.set(p.name, pageSchemaOf(p.def, p.max))
	}

	readProblem := func(about string) object { return jsonResponse(about, ref("schemas", "ReadProblem")) }
	responses := func(ok object) object {
		out := object{{"200", ok}, {"400", readProblem("A term it does not know, or cannot read.")}}
		if !rm.Public {
			out.set("401", readProblem("Not signed in."))
			out.set("403", readProblem("This caller may read none of it."))
		}
		out.set("500", readProblem("The read failed."))
		out.set("503", readProblem("A part it needs is not answering. Try again after `Retry-After` seconds."))
		return out
	}
	ok := jsonResponse("A page of rows.", pageSchema(row))
	get := op(rm.Collection+"_read", summary, "The HTTP `QUERY` method answers the same, its terms in the body.")
	get.set("parameters", params)
	get.set("responses", responses(ok))
	post := op(rm.Collection+"_search", summary+", its terms in the body",
		"The same as reading it. Use this to search by anything personal, so it is never in an address.")
	post.set("requestBody", object{{"required", false}, {"content", object{{"application/json", object{{"schema",
		object{{"type", "object"}, {"properties", terms}, {"additionalProperties", false}}}}}}}})
	answers := responses(ok)
	answers.set("413", readProblem("The body is too large."))
	post.set("responses", answers)
	paths.set("/api/cqrs/rm/"+rm.Collection, object{{"get", get}, {"post", post}})

	follow := op(rm.Collection+"_follow", summary+", as it changes",
		"A stream of server-sent events. Each `view` event holds the same body as reading it, sent at once and again whenever it changes. "+
			"An `expired` event says the caller's sign-in has ended.")
	follow.set("parameters", live)
	follow.set("responses", responses(object{{"description", "The stream."},
		{"content", object{{"text/event-stream", object{{"schema", object{{"type", "string"}}}}}}}}))
	paths.set("/api/cqrs/rm/"+rm.Collection+"/live", object{{"get", follow}})
}

func (w *openAPI) readDef(collection string) ReadModel {
	for _, id := range sortedKeys(w.doc.ReadModels) {
		rm := w.doc.ReadModels[id]
		if scaffold.SanitizeName(ReadModelCollectionName(rm.Name, id)) == collection {
			return rm
		}
	}
	return ReadModel{Name: collection}
}

func (w *openAPI) whoMayRead(def ReadModel, rm scaffold.ReadModel) string {
	if rm.Public {
		return "**Who may read it:** anyone, signed in or not."
	}
	var rules []string
	if len(rm.RequiredRole) > 0 {
		rules = append(rules, "a caller with "+roles(rm.RequiredRole)+" sees every row")
	}
	if rm.SelfAccess != nil {
		rules = append(rules, "a caller sees the rows whose `"+rm.SelfAccess.SubjectField+"` is their own")
	}
	for _, s := range def.Scopes {
		if s.GrantsAccess {
			rules = append(rules, fmt.Sprintf("a caller sees the rows whose `%s` is one of theirs in %s",
				s.Via.FilterLocalField, w.viewName(s.Via.ReadModelID)))
		}
	}
	personal := false
	for _, f := range rm.Fields {
		personal = personal || f.PII
	}
	switch {
	case len(rules) == 0 && personal:
		return "**Who may read it:** administrators only, since it holds personal data and names nobody else."
	case len(rules) == 0:
		return "**Who may read it:** any signed-in caller."
	}
	return "**Who may read it:** " + strings.Join(rules, "; ") + "."
}

func queryParam(name, about string, schema object) object {
	return object{{"name", name}, {"in", "query"}, {"required", false}, {"description", about}, {"schema", schema}}
}

func pageParam(name string, def, max int) object {
	return queryParam(name, map[string]string{"page": "Which page.", "perPage": "Rows on a page."}[name], pageSchemaOf(def, max))
}

func pageSchemaOf(def, max int) object {
	out := object{{"type", "integer"}, {"minimum", 1}, {"default", def}}
	if max > 0 {
		out.set("maximum", max)
	}
	return out
}

func pageSchema(row string, totals ...string) object {
	props := object{{"items", object{{"type", "array"}, {"items", ref("schemas", row)}}},
		{"page", object{{"type", "integer"}}}, {"perPage", object{{"type", "integer"}}}}
	required := []any{"items", "page", "perPage"}
	for _, t := range totals {
		props.set(t, object{{"type", "integer"}})
		required = append(required, t)
	}
	return object{{"type", "object"}, {"required", required}, {"properties", props}}
}

func jsonResponse(about string, schema object) object {
	return object{{"description", about}, {"content", object{{"application/json", object{{"schema", schema}}}}}}
}

// ---- fields ----

// objectSchema is the shape of a payload, a nested item, or (row) a read
// model's row, every column of which is always there.
func objectSchema(fields []Field, row bool) object {
	props, required := object{}, []any{}
	for _, f := range fields {
		name := f.Name
		if row {
			name = scaffold.SanitizeName(name)
		}
		props.set(name, fieldSchema(f, row))
		if row || !f.Optional {
			required = append(required, name)
		}
	}
	out := object{{"type", "object"}}
	if len(required) > 0 {
		out.set("required", required)
	}
	out.set("properties", props)
	return out
}

func fieldSchema(f Field, row bool) object {
	out := fieldType(f, row)
	about := []string{f.Description}
	if f.IDAttribute && !row {
		about = append(about, "The same value as `{id}` in the address.")
	}
	if f.NewID {
		about = append(about, "A new id, made by the caller.")
	}
	if row && (f.Type == "date" || f.Type == "dateTime") && cardinality(f) != "list" {
		about = append(about, "As `2026-12-28 09:00:00.000Z`; empty when it is not set.")
	}
	switch {
	case f.PII && row:
		about = append(about, "Personal data: `{\"$redacted\": true}` once the person is erased.")
		out = object{{"anyOf", []any{out, ref("schemas", "Redacted"), object{{"type", "null"}}}}}
	case f.PII:
		about = append(about, "Personal data: send it as it is, and it is kept encrypted.")
	case row && FoldType(f) == "json" && len(out) > 0:
		// a list or an object no event has set yet
		out = object{{"anyOf", []any{out, object{{"type", "null"}}}}}
	}
	if text := strings.Join(nonEmpty(about), " "); text != "" {
		out.set("description", text)
	}
	return out
}

func nonEmpty(in []string) (out []string) {
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// fieldType is a field's bare JSON type. A row's own dates are PocketBase's,
// not RFC 3339, so they carry no format; inside a list they are as sent.
func fieldType(f Field, row bool) object {
	var one object
	switch f.Type {
	case "uuid":
		one = object{{"type", "string"}}
		if !row || cardinality(f) == "list" { // a column nothing has set reads as empty text
			one.set("format", "uuid")
		}
	case "boolean":
		one = object{{"type", "boolean"}}
	case "integer":
		one = object{{"type", "integer"}}
	case "long":
		one = object{{"type", "integer"}, {"format", "int64"}}
	case "decimal", "double":
		one = object{{"type", "number"}}
	case "date", "dateTime":
		one = object{{"type", "string"}}
		if !row || cardinality(f) == "list" {
			one.set("format", map[string]string{"date": "date", "dateTime": "date-time"}[f.Type])
		}
	case "custom":
		one = object{} // any JSON, unless its subfields say
	default:
		one = object{{"type", "string"}}
	}
	if len(f.Subfields) > 0 {
		one = objectSchema(f.Subfields, false)
	}
	if cardinality(f) == "list" {
		return object{{"type", "array"}, {"items", one}}
	}
	return one
}

// ---- what every program answers ----

func openAPIResponses() object {
	problem := func(about string) object {
		return object{{"description", about}, {"content", object{{"application/problem+json", object{{"schema", ref("schemas", "Problem")}}}}}}
	}
	return object{
		{"NotSignedIn", problem("Not signed in, or the token does not hold.")},
		{"NoSuchAddress", problem("Nothing here takes that command.")},
		{"Overtaken", problem("Something else changed it at the same moment. Nothing was applied: send it again.")},
		{"Erased", problem("The person it is about has been erased.")},
		{"KeyReused", problem("That `Idempotency-Key` was used for a different request.")},
		{"Failed", problem("It failed part way, and may or may not have been applied. Send it again with the same `Idempotency-Key`.")},
		{"NotTaken", object{{"description", "Not taken, and nothing was applied. Send it again after `Retry-After` seconds."},
			{"headers", object{{"Retry-After", object{{"schema", object{{"type", "integer"}}}}}}},
			{"content", object{{"application/problem+json", object{{"schema", ref("schemas", "Problem")}}}}}}},
		{"NotKnown", problem("It took too long, and may or may not have been applied. Send it again with the same `Idempotency-Key`.")},
	}
}

func openAPISchemas(lang string) object {
	text, whole := object{{"type", "string"}}, object{{"type", "integer"}}
	out := object{
		{"Problem", object{{"type", "object"}, {"required", []any{"status", "title"}}, {"properties", object{
			{"status", whole}, {"title", text},
			{"detail", object{{"type", "string"}, {"description", "Why, in words."}}},
			{"reason", object{{"type", "string"}, {"description", "Why, for a program to decide on: `does-not-exist`, `already-exists`, or a refusal's own."}}},
			{"hint", text},
		}}}},
		{"RecordedEvent", object{{"type", "object"}, {"required", []any{"type", "aggregate", "aggregateId", "data"}}, {"properties", object{
			{"position", whole}, {"id", text}, {"aggregate", text}, {"aggregateId", text}, {"sequence", whole}, {"type", text},
			{"data", object{{"type", "object"}}}, {"metadata", object{{"type", "object"}}}, {"version", whole}, {"created", text},
		}}}},
	}
	if lang == "js" {
		return append(out, member{"ReadProblem", object{{"type", "object"}, {"properties", object{
			{"status", whole}, {"message", text}, {"data", object{{"type", "object"}}}}}}})
	}
	return append(out,
		member{"ReadProblem", object{{"type", "object"}, {"properties", object{
			{"error", object{{"type", "string"}, {"description", "Why, in words."}}},
			{"message", object{{"type", "string"}, {"description", "Why, when it was refused for not being signed in."}}}}}}},
		member{"Redacted", object{{"type", "object"}, {"required", []any{"$redacted"}},
			{"properties", object{{"$redacted", object{{"const", true}}}}}}})
}

func orElse(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
