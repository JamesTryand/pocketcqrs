package scaffold

import (
	"fmt"
	"go/format"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/jamestryand/pocketcqrs/decider"
)

// GoFile is one generated Go source file. Its own shape, not File{Kind:
// ...}: Kind selects a JS dry-run mode and has no Go counterpart, so
// reusing it would leave a meaningless field on Go output.
type GoFile struct {
	Name   string
	Source string
}

// namedField is one entry in the union of every field this domain's events
// declare, keyed by name — see collectEventFields.
type namedField struct {
	Name   string
	GoType string
	// PII and Subject: the field is personal data, encrypted under the
	// key of the subject named by the sibling field Subject. GoType is then
	// pii.Value[T].
	PII     bool
	Subject string
}

// goType maps a //@schema type onto the Go type a generated struct field
// gets. The five //@schema types are themselves already a fold of ten
// eventmodelschema types (docs/schema.md), so this is the second half of
// that same fold, documented at the same place this table is described:
// docs/go-guide.md's JS→Go conversion table.
func goType(schemaType string) string {
	switch schemaType {
	case "text":
		return "string"
	case "number":
		return "float64"
	case "bool":
		return "bool"
	case "date":
		// a calendar date stays one (events.Date); time.Time read only RFC 3339
		return "events.Date"
	case "json":
		return "json.RawMessage"
	default:
		// unreachable: Validate rejects any type not in schemaTypes before
		// generation ever runs.
		return "string"
	}
}

// collectEventFields unions every field every event this domain produces
// declares, in first-declared order, resolving each name to one Go type.
// The command's own Fields are deliberately excluded — same as the JS
// generator, which builds a command's payload literal from the event's own
// Fields, never the command's (see TestEventFieldsAreNotInheritedFromTheCommand).
//
// A field name declared with more than one //@schema type across different
// events is a real model ambiguity: the first type seen wins, silently, in
// the JS generator's untyped world, but a Go struct needs one field with one
// type used consistently everywhere that name appears (the State struct,
// every event's own unmarshal-target struct, every command's payload
// struct) — otherwise a later event's own type would fail to compile
// against State's. So the conflict is resolved the same way (first wins)
// and named, via the returned warning, rather than left to surface as a
// compile error somewhere else in the generated file.
func (d Domain) collectEventFields() ([]namedField, []string) {
	var order []string
	types := map[string]string{}
	firstEvent := map[string]string{}
	var warnings []string

	for _, e := range d.allEvents() {
		{
			for _, f := range e.Fields {
				existing, seen := types[f.Name]
				if !seen {
					types[f.Name] = f.Type
					firstEvent[f.Name] = e.Name
					order = append(order, f.Name)
					continue
				}
				if existing != f.Type {
					warnings = append(warnings, fmt.Sprintf(
						"field %q is declared as %q by event %q but %q by event %q; "+
							"the Go generator uses %q everywhere and keeps the first type it saw",
						f.Name, existing, firstEvent[f.Name], f.Type, e.Name, existing))
				}
			}
		}
	}

	fields := make([]namedField, 0, len(order))
	for _, name := range order {
		nf := namedField{Name: name, GoType: goType(types[name])}
		if f, ok := d.firstEventField(name); ok && f.PII {
			nf.PII, nf.Subject = true, f.PIISubject
			nf.GoType = "pii.Value[" + nf.GoType + "]"
		}
		fields = append(fields, nf)
	}
	return fields, warnings
}

// firstEventField is the first declaration of a field name across the
// domain's events.
func (d Domain) firstEventField(name string) (Field, bool) {
	for _, c := range d.Commands {
		for _, e := range c.Events {
			for _, f := range e.Fields {
				if f.Name == name {
					return f, true
				}
			}
		}
	}
	return Field{}, false
}

// piiConflicts refuses a field name that is personal data on one of the
// domain's events but not another (or under a different subject): State
// and every payload struct share one Go type per name, so the generated
// protector could neither encrypt the plaintext copy nor know whose key
// to use. Fail closed rather than pick one.
func (d Domain) piiConflicts() error {
	type seen struct {
		event, subject string
		pii            bool
	}
	first := map[string]seen{}
	var problems []string
	for _, c := range d.Commands {
		for _, e := range c.Events {
			for _, f := range e.Fields {
				prev, ok := first[f.Name]
				if !ok {
					first[f.Name] = seen{e.Name, f.PIISubject, f.PII}
					continue
				}
				if prev.pii != f.PII || prev.subject != f.PIISubject {
					problems = append(problems, fmt.Sprintf("field %q is pii=%v (subject %q) on event %q but pii=%v (subject %q) on event %q",
						f.Name, prev.pii, prev.subject, prev.event, f.PII, f.PIISubject, e.Name))
				}
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("aggregate %q: personal-data fields must be declared the same way on every event: %s",
			d.Aggregate, strings.Join(problems, "; "))
	}
	return nil
}

func hasPIIField(fields []namedField) bool {
	for _, f := range fields {
		if f.PII {
			return true
		}
	}
	return false
}

// fieldTypeConflictWarnings extends Warnings() with the Go-specific
// ambiguity collectEventFields resolves. It is folded into Warnings()
// itself (rather than a separate GoWarnings) because the underlying
// ambiguity is a property of the model, not of which language is
// generated — printing it even for a JS-only import is harmless, and it
// would be surprising for the same model to warn differently depending on
// which generator happens to run against it.
func (d Domain) fieldTypeConflictWarnings() []string {
	_, warnings := d.collectEventFields()
	return warnings
}

// ExportName renders name as an exported Go identifier: SanitizeName's
// camelCase output with its first rune upper-cased. Model field/event/
// command names are already validated identifiers (Validate's regex), so
// this only ever needs to fix casing, never punctuation. Exported for the
// same reason as GoPackageName: a caller printing a suggested constructor
// call (schema_cmd.go's printGoWiringSuggestions) must name the exact
// function GenerateGo's files declare, not a re-derived copy of the same
// transform that could drift from it.
func ExportName(name string) string {
	if name == "" {
		return name
	}
	r := []rune(name)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// GoPackageName lower-cases only the first rune of aggregate for the
// package clause GenerateGo's files declare. d.Aggregate itself is left
// untouched everywhere else (the //@trigger-equivalent registration
// string, file names) — Go package names are conventionally all-lowercase,
// but the aggregate's own identity as recorded in the model is not a Go
// concern and must not silently change because of one. Exported so a
// caller printing a suggested import/registration line (see this repo's
// own schema_cmd.go) names the same package GenerateGo's files actually
// declare, rather than re-deriving the same one-line transform and risking
// drift.
func GoPackageName(aggregate string) string {
	r := []rune(aggregate)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

// eventFields returns the Fields the FIRST event named name declares
// (across every command), for building that event's own unmarshal-target
// struct in Evolve. Events sharing a name are expected to share a shape —
// the model doesn't allow declaring the same event name twice with
// different fields on purpose, so "first" and "only" coincide in practice.
func (d Domain) eventFields(name string) []Field {
	for _, e := range d.allEvents() {
		if e.Name == name {
			return e.Fields
		}
	}
	return nil
}

// endsForGood reports whether an end is final for this aggregate: an
// event ends the stream and some create may not begin it again. Only
// such an aggregate carries the Ended flag, so every other decider
// generates exactly as before. Mirrors dotnetcqrs's DeciderGenerator.
func (d Domain) endsForGood() bool {
	ends, final := false, false
	for _, c := range d.Commands {
		for _, e := range c.Events {
			ends = ends || e.EndsStream
		}
		final = final || (c.Once && !c.CanBeginAgain)
	}
	return ends && final
}

// RefusesToBeginAgain reports whether c's generated decision refuses a stream
// that has ended (decider.EndedMessage).
func (d Domain) RefusesToBeginAgain(c Command) bool {
	return c.Once && !c.CanBeginAgain && d.endsForGood()
}

// eventEndsStream mirrors eventFields for the EndsStream flag: true when the
// FIRST event named name is tagged as closing its aggregate's stream.
func (d Domain) eventEndsStream(name string) bool {
	for _, e := range d.allEvents() {
		if e.Name == name {
			return e.EndsStream
		}
	}
	return false
}

// formatGo runs src through go/format, turning a codegen mistake into an
// error the caller sees immediately rather than a .go file that fails to
// build only once someone tries to compile it.
func formatGo(src string) (string, error) {
	out, err := format.Source([]byte(src))
	if err != nil {
		return "", fmt.Errorf("scaffold: generated Go source is invalid: %w\n---\n%s", err, src)
	}
	return string(out), nil
}

// GenerateGo produces the slice's files as compilable Go source: a decider
// beside the existing JS generator's decider(), one projection per read
// model, one reactor per reactor — same model, same Validate()/Warnings()
// gate, second output language. THE GENERATED CODE IS A STARTING POINT, NOT
// A TRANSLATION: there is deliberately no JS→Go transpiler (see
// docs/go-guide.md's "A word of caution on scope") — a live JS file's
// actual decide()/evolve() rules are the author's to re-express in Go by
// hand, using the JS as reference, exactly as the JS scaffolder's own
// output is a starting point whose rules the author writes.
//
// Every file shares one package, named after the aggregate (lower-cased
// only for the package clause — see GoPackageName): a vertical slice is
// naturally one unit, and this repo's own aggregates/projections/reactors
// split is its own tutorial's tier-per-package layout, not a convention to
// impose on a downstream consumer's repo (whose own layout is deliberately
// left to that consumer).
func (d Domain) GenerateGo() ([]GoFile, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	// self-access reveals the caller's own rows, so every personal-data
	// column must belong to the same subject the row is selected by
	for _, rm := range d.ReadModels {
		if rm.SelfAccess == nil {
			continue
		}
		for _, f := range rm.Fields {
			if f.PII && f.PIISubject != rm.SelfAccess.SubjectField {
				return nil, fmt.Errorf("read model %q: selfAccess is by %q but personal-data field %q belongs to %q",
					rm.Collection, rm.SelfAccess.SubjectField, f.Name, f.PIISubject)
			}
		}
	}
	if err := d.piiConflicts(); err != nil {
		return nil, err
	}

	pkg := GoPackageName(d.Aggregate)
	fields, _ := d.collectEventFields()

	deciderSrc, err := formatGo(d.deciderGo(pkg, fields))
	if err != nil {
		return nil, err
	}
	files := []GoFile{{Name: d.Aggregate + ".go", Source: deciderSrc}}

	if len(d.Hooks()) > 0 {
		files = append(files, GoFile{Name: d.Aggregate + "_hand.go.example", Source: d.goHandExample(pkg)})
	}

	for _, rm := range d.ReadModels {
		src, err := formatGo(d.projectionGo(pkg, rm))
		if err != nil {
			return nil, err
		}
		if rm.Hand {
			// schema 3.17.0: yours to write; New<Collection> missing is a
			// build error wherever it's registered
			files = append(files, GoFile{Name: rm.Collection + ".go.example", Source: handProjectionNote(rm, "//", rm.Collection+".go") + src})
			continue
		}
		files = append(files, GoFile{Name: rm.Collection + ".go", Source: src})
	}

	for _, rm := range d.ReadModels {
		on := rm.On
		if len(on) == 0 {
			on = d.Events()
		}
		src, err := formatGo(queryGo(pkg, rm, on))
		if err != nil {
			return nil, err
		}
		files = append(files, GoFile{Name: rm.Collection + "_query.go", Source: src})
	}

	for _, r := range d.Reactors {
		src, err := formatGo(d.reactorGo(pkg, r))
		if err != nil {
			return nil, err
		}
		files = append(files, GoFile{Name: r.Name + ".go", Source: src})
	}

	return files, nil
}

func (d Domain) deciderGo(pkg string, fields []namedField) string {
	events := d.Events()

	// Resolved per collectEventFields' first-wins rule -- used for EVERY
	// struct field emitted below (State, each command's payload struct,
	// each event's Evolve data struct), never a field's own locally
	// declared type. That is what makes a field-type conflict a warning
	// instead of a compile error: whichever event's own field disagrees
	// with the resolved type still gets unmarshaled/assigned using the
	// resolved one everywhere it's named.
	resolved := make(map[string]string, len(fields))
	for _, f := range fields {
		resolved[f.Name] = f.GoType
	}
	fieldGoType := func(name, schemaType string) string {
		if t, ok := resolved[name]; ok {
			return t
		}
		return goType(schemaType)
	}

	hasPII := hasPIIField(fields)
	piiOf := map[string]namedField{}
	for _, f := range fields {
		if f.PII {
			piiOf[f.Name] = f
		}
	}
	eventHasPII := func(e Event) bool {
		for _, f := range e.Fields {
			if _, ok := piiOf[f.Name]; ok {
				return true
			}
		}
		return false
	}

	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import (\n")
	if hasPII {
		b.WriteString("\t\"context\"\n")
	}
	b.WriteString("\t\"encoding/json\"\n")
	b.WriteString("\t\"fmt\"\n")
	b.WriteString("\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/decider\"\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/events\"\n")
	if hasPII {
		b.WriteString("\t\"github.com/jamestryand/pocketcqrs/pii\"\n")
	}
	b.WriteString(")\n\n")

	b.WriteString("// Event types this aggregate produces.\n")
	b.WriteString("const (\n")
	for _, name := range events {
		fmt.Fprintf(&b, "\t%s = %q\n", name, name)
	}
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// State is %s's generated read side for Decide/Evolve. THE SHAPE IS\n", d.Aggregate)
	b.WriteString("// RIGHT, THE RULES ARE YOURS: fields come straight from the declared event\n")
	b.WriteString("// payloads, unioned across every event this aggregate produces. Dry-run\n")
	b.WriteString("// and test this against real history before relying on it.\n")
	b.WriteString("type State struct {\n")
	b.WriteString("\tExists bool\n")
	if d.keepsKnown() {
		b.WriteString("\t// Known is every event field as folded, for the refuseWhen rules: a field\n")
		b.WriteString("\t// no event has set is absent, which a typed zero value can't say.\n")
		if continues, _ := d.continuations(); len(continues) > 0 {
			b.WriteString("\tKnown map[string]any `json:\"known\"` // kept: this state is brought forward\n")
		} else {
			b.WriteString("\tKnown map[string]any `json:\"-\"`\n")
		}
	}
	if d.endsForGood() {
		b.WriteString("\tEnded  bool\n")
	}
	for _, f := range fields {
		fmt.Fprintf(&b, "\t%s %s `json:%q`\n", ExportName(f.Name), f.GoType, f.Name)
	}
	b.WriteString("}\n\n")

	// An event carrying personal data gets a named payload type: Decide
	// returns it as a typed Payload (it can't marshal fresh plaintext
	// itself), and the generated Protector encrypts it by type.
	emitted := map[string]bool{}
	for _, c := range d.Commands {
		for _, e := range c.Events {
			if !eventHasPII(e) || emitted[e.Name] {
				continue
			}
			emitted[e.Name] = true
			fmt.Fprintf(&b, "// %sData is %s's payload. Its pii.Value fields are personal data:\n", ExportName(e.Name), e.Name)
			b.WriteString("// encrypted by Protector before append, never readable in the log.\n")
			fmt.Fprintf(&b, "type %sData struct {\n", ExportName(e.Name))
			for _, f := range e.Fields {
				fmt.Fprintf(&b, "\t%s %s `json:%q`\n", ExportName(f.Name), fieldGoType(f.Name, f.Type), f.Name)
			}
			b.WriteString("}\n\n")
		}
	}

	ctor := ExportName(d.Aggregate)
	fmt.Fprintf(&b, "// %s builds the generated decider. Register it at bootstrap, next to\n", ctor)
	b.WriteString("// this project's own domains, not inside example wiring:\n")
	if hasPII {
		fmt.Fprintf(&b, "//\n//\tdecider.RegisterProtected(registry, %q, %s(), NewProtector(piiDeps))\n", d.Aggregate, ctor)
		b.WriteString("//\n// It carries personal data, so it must be registered with its Protector\n")
		b.WriteString("// (piiDeps from pii.Wire); without one, every command writing personal data\n")
		b.WriteString("// fails rather than store plaintext.\n")
	} else {
		fmt.Fprintf(&b, "//\n//\tdecider.Register(registry, %q, %s())\n", d.Aggregate, ctor)
	}
	fmt.Fprintf(&b, "func %s() *decider.Decider[State] {\n", ctor)
	b.WriteString("\treturn &decider.Decider[State]{\n")
	b.WriteString("\t\tInitialState: func() State { return State{} },\n")
	fmt.Fprintf(&b, "\t\tCommands:     []string{%s},\n", quotedList(commandNames(d.Commands)))
	continues, carries := d.continuations()
	for _, m := range []struct {
		field string
		names map[string]string
	}{{"Continues", continues}, {"CarriesTo", carries}} {
		if len(m.names) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\t\t%s: map[string]string{", m.field)
		for i, name := range sortedNames(m.names) {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%q: %q", name, m.names[name])
		}
		b.WriteString("},\n")
	}
	if len(continues) > 0 {
		fmt.Fprintf(&b, "\t\tStateVersion: %q,\n", stateVersionMark)
	}
	if len(d.Hooks()) > 0 {
		b.WriteString("\t\tDecide: func(cmd decider.Command, s State) (_ []events.NewEvent, refused error) {\n")
		b.WriteString("\t\t\tdefer decider.CatchHookRefusal(&refused) // a hook refuses with decider.RefuseFromHook\n")
	} else {
		b.WriteString("\t\tDecide: func(cmd decider.Command, s State) ([]events.NewEvent, error) {\n")
	}
	b.WriteString("\t\t\tswitch cmd.Name {\n")
	for _, c := range d.Commands {
		fmt.Fprintf(&b, "\t\t\tcase %q:\n", c.Name)
		if c.Once {
			fmt.Fprintf(&b, "\t\t\t\tif s.Exists {\n\t\t\t\t\treturn nil, fmt.Errorf(%q)\n\t\t\t\t}\n", decider.AlreadyExistsMessage(d.Aggregate))
		}
		if d.RefusesToBeginAgain(c) {
			fmt.Fprintf(&b, "\t\t\t\tif s.Ended {\n\t\t\t\t\treturn nil, fmt.Errorf(%q)\n\t\t\t\t}\n", decider.EndedMessage(d.Aggregate))
		}
		if c.RequiresExisting {
			fmt.Fprintf(&b, "\t\t\t\tif !s.Exists {\n\t\t\t\t\treturn nil, fmt.Errorf(%q)\n\t\t\t\t}\n", decider.DoesNotExistMessage(d.Aggregate))
		}
		writeGoOwnership(&b, c)
		writeGoRefusals(&b, c, fieldGoType)
		if len(c.Outcomes) > 0 {
			writeGoOutcomes(&b, c, fieldGoType, func(name string) bool { _, ok := piiOf[name]; return ok })
			continue
		}
		if len(c.Events) > 1 {
			names := eventNames(c.Events)
			b.WriteString("\t\t\t\t// THIS COMMAND CAN RESULT IN MORE THAN ONE EVENT:\n")
			fmt.Fprintf(&b, "\t\t\t\t//   %s\n", strings.Join(names, ", "))
			b.WriteString("\t\t\t\t// Which one applies is the domain rule, and only you can write it.\n")
			b.WriteString("\t\t\t\t// The code below returns the first as a placeholder so the slice\n")
			b.WriteString("\t\t\t\t// runs; replace it with the real decision.\n")
		}
		e := c.Events[0]
		if eventHasPII(e) {
			fmt.Fprintf(&b, "\t\t\t\tvar payload %sData\n", ExportName(e.Name))
			b.WriteString("\t\t\t\tif err := json.Unmarshal(cmd.Payload, &payload); err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
			b.WriteString("\t\t\t\t// A sealed value only becomes readable if this decision reads it\n")
			b.WriteString("\t\t\t\t// (Get asks the shell to reveal it); copying it forward costs nothing.\n")
			for _, f := range e.Fields {
				if _, ok := piiOf[f.Name]; ok {
					fmt.Fprintf(&b, "\t\t\t\tif err := pii.ResolveIn(cmd, &payload.%s); err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n", ExportName(f.Name))
				}
			}
			fmt.Fprintf(&b, "\t\t\t\treturn []events.NewEvent{{Type: %s, Payload: &payload, Trim: func(data []byte) ([]byte, error) {\n\t\t\t\t\treturn unsetKeep(data, func(k string) (bool, bool) { return unsetSaid(cmd.Payload, k) })\n\t\t\t\t}}}, nil\n", e.Name)
		} else if len(e.Fields) == 0 {
			fmt.Fprintf(&b, "\t\t\t\treturn []events.NewEvent{{Type: %s, Data: json.RawMessage(\"{}\")}}, nil\n", e.Name)
		} else {
			b.WriteString("\t\t\t\tvar payload struct {\n")
			for _, f := range e.Fields {
				fmt.Fprintf(&b, "\t\t\t\t\t%s %s `json:%q`\n", ExportName(f.Name), fieldGoType(f.Name, f.Type), f.Name)
			}
			b.WriteString("\t\t\t\t}\n")
			b.WriteString("\t\t\t\tif err := json.Unmarshal(cmd.Payload, &payload); err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
			b.WriteString("\t\t\t\tdata, err := json.Marshal(payload)\n\t\t\t\tif err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
			// a field the command did not give stays out (schema 6.4.0)
			b.WriteString("\t\t\t\tif data, err = unsetKeep(data, func(k string) (bool, bool) { return unsetSaid(cmd.Payload, k) }); err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
			fmt.Fprintf(&b, "\t\t\t\treturn []events.NewEvent{{Type: %s, Data: data}}, nil\n", e.Name)
		}
	}
	b.WriteString("\t\t\tdefault:\n")
	b.WriteString("\t\t\t\treturn nil, fmt.Errorf(\"unknown command: %s\", cmd.Name)\n")
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t},\n")

	evolve := b.Len()
	b.WriteString("\t\tEvolve: func(s State, ev events.Event) (State, error) {\n")
	b.WriteString("\t\t\tswitch ev.Type {\n")
	for _, name := range events {
		ef := d.eventFields(name)
		// endsStream events (an unassign, a removal) reset Exists instead of
		// setting it -- otherwise the generic fold only ever sets state and
		// never retracts it, permanently blocking a later create-shaped
		// command on the same stream once it has ever fired once.
		// Where a create may not begin again, the end also sets Ended, which
		// that create refuses.
		existsAfter := "true"
		if d.eventEndsStream(name) {
			existsAfter = "false"
			if d.endsForGood() {
				existsAfter = "false\n\t\t\t\ts.Ended = true"
			}
		}
		fmt.Fprintf(&b, "\t\t\tcase %s:\n", name)
		if d.keepsKnown() {
			b.WriteString("\t\t\t\ts.Known = refusalFold(s.Known, ev.Data)\n")
		}
		if len(ef) == 0 {
			fmt.Fprintf(&b, "\t\t\t\ts.Exists = %s\n", existsAfter)
			continue
		}
		b.WriteString("\t\t\t\tvar data struct {\n")
		for _, f := range ef {
			fmt.Fprintf(&b, "\t\t\t\t\t%s %s `json:%q`\n", ExportName(f.Name), fieldGoType(f.Name, f.Type), f.Name)
		}
		b.WriteString("\t\t\t\t}\n")
		b.WriteString("\t\t\t\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\t\t\t\treturn s, err\n\t\t\t\t}\n")
		// a field the event leaves out keeps its folded value, as the JS
		// fold (Object.assign) does; one it names as null is cleared (6.9.0)
		b.WriteString("\t\t\t\tgiven := unsetGiven(ev.Data)\n")
		for _, f := range ef {
			fmt.Fprintf(&b, "\t\t\t\tif _, named := given[%q]; named {\n\t\t\t\t\ts.%s = data.%s\n\t\t\t\t}\n", f.Name, ExportName(f.Name), ExportName(f.Name))
		}
		fmt.Fprintf(&b, "\t\t\t\ts.Exists = %s\n", existsAfter)
	}
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t\treturn s, nil\n")
	b.WriteString("\t\t},\n")
	b.WriteString("\t}\n}\n")
	if d.keepsKnown() {
		b.WriteString(goRefusalHelpers)
	}
	b.WriteString(goUnsetHelpers)
	src := b.String()
	state := src[strings.Index(src, "type State struct {"):]
	src = markStateVersion(src, state[:strings.Index(state, "\n}\n")], src[evolve:])
	if hasPII {
		var p strings.Builder
		d.writeProtectorGo(&p, fields, eventHasPII)
		src += p.String()
	}
	return src
}

// writeProtectorGo emits the aggregate's decider.Protector (and Sealer):
// reveal the state's and command's sealed values in one batch, encrypt
// fresh values in each typed payload under its piiSubject, and seal a
// command's personal data at batching intake.
func (d Domain) writeProtectorGo(b *strings.Builder, fields []namedField, eventHasPII func(Event) bool) {
	b.WriteString("\n// Protector is this aggregate's personal-data hook (package pii does the\n")
	b.WriteString("// work; this only names the fields). Generated: regenerate rather than edit.\n")
	b.WriteString("type Protector struct{ deps pii.Deps }\n\n")
	b.WriteString("// NewProtector takes the Deps pii.Wire returns.\n")
	b.WriteString("func NewProtector(deps pii.Deps) *Protector { return &Protector{deps: deps} }\n\n")

	b.WriteString("// Reveal decrypts State's personal data and the command's sealed values in\n")
	b.WriteString("// one batch, for a decide that read them.\n")
	b.WriteString("func (p *Protector) Reveal(ctx context.Context, s State, cmd decider.Command) (State, decider.Command, error) {\n")
	b.WriteString("\tbuf := pii.NewBuffer(p.deps.KMS, p.deps.Cache)\n")
	for _, f := range fields {
		if f.PII {
			fmt.Fprintf(b, "\tif err := pii.Reveal(buf, &s.%s); err != nil {\n\t\treturn s, cmd, err\n\t}\n", ExportName(f.Name))
		}
	}
	b.WriteString("\tcr := pii.QueueCommand(buf, cmd)\n")
	b.WriteString("\tif err := buf.Flush(ctx); err != nil {\n\t\treturn s, cmd, err\n\t}\n")
	b.WriteString("\treturn s, cr.Apply(cmd), nil\n}\n\n")

	b.WriteString("// Protect encrypts every fresh personal-data value under its subject's key.\n")
	b.WriteString("func (p *Protector) Protect(ctx context.Context, _ string, evs []events.NewEvent) ([]events.NewEvent, error) {\n")
	b.WriteString("\tfor i := range evs {\n")
	b.WriteString("\t\tswitch pl := evs[i].Payload.(type) {\n")
	emitted := map[string]bool{}
	for _, c := range d.Commands {
		for _, e := range c.Events {
			if !eventHasPII(e) || emitted[e.Name] {
				continue
			}
			emitted[e.Name] = true
			fmt.Fprintf(b, "\t\tcase *%sData:\n", ExportName(e.Name))
			b.WriteString("\t\t\tvar err error\n")
			for _, f := range e.Fields {
				if !f.PII {
					continue
				}
				fmt.Fprintf(b, "\t\t\tif pl.%s, err = pii.ProtectField(ctx, p.deps, pl.%s, pl.%s, %q, %q); err != nil {\n\t\t\t\treturn nil, err\n\t\t\t}\n",
					ExportName(f.Name), ExportName(f.Name), ExportName(f.PIISubject), e.Name+"."+f.Name, f.PIISubject)
			}
		}
	}
	b.WriteString("\t\t}\n\t}\n\treturn evs, nil\n}\n\n")

	b.WriteString("// Seal encrypts a command's personal data before it is queued (batching\n")
	b.WriteString("// intake), so the command queue never holds plaintext.\n")
	b.WriteString("func (p *Protector) Seal(ctx context.Context, cmd decider.Command) (json.RawMessage, error) {\n")
	b.WriteString("\tswitch cmd.Name {\n")
	for _, c := range d.Commands {
		var seal []string
		seen := map[string]bool{}
		for _, e := range c.Events {
			for _, f := range e.Fields {
				if f.PII && !seen[f.Name] {
					seen[f.Name] = true
					seal = append(seal, fmt.Sprintf("{Field: %q, Subject: %q}", f.Name, f.PIISubject))
				}
			}
		}
		if len(seal) == 0 {
			continue
		}
		fmt.Fprintf(b, "\tcase %q:\n", c.Name)
		fmt.Fprintf(b, "\t\treturn pii.SealPayload(ctx, p.deps, cmd.Payload, []pii.SealField{%s})\n", strings.Join(seal, ", "))
	}
	b.WriteString("\t}\n\treturn cmd.Payload, nil\n}\n")
}

// projectionGo is the Go projection for rm, keyed by a rowKeyField
// (schema 3.14.0) where there is one; see projection.
func (d Domain) projectionGo(pkg string, rm ReadModel) string {
	return goCommit(d.projectionGoShape(pkg, rm), rm)
}

// goCommit gives a Go projection Commit and Checkpoints: each event's
// row writes and its position in data.db commit in one transaction, Apply
// running on the transaction's app.
func goCommit(src string, rm ReadModel) string {
	typeName := ExportName(rm.Collection) + "Projection"
	src = strings.Replace(src, "\t\"github.com/jamestryand/pocketcqrs/events\"\n",
		"\t\"github.com/jamestryand/pocketcqrs/consumers\"\n\t\"github.com/jamestryand/pocketcqrs/events\"\n\t\"github.com/jamestryand/pocketcqrs/projections\"\n", 1)
	return src + fmt.Sprintf(`
// Commit applies ev and records its position in data.db in one transaction:
// a failure part-way leaves neither, so no event is applied twice or
// half. The engine calls it in place of Apply.
func (p *%[1]s) Commit(ctx context.Context, ev events.Event) error {
	return projections.Commit(ctx, p.app, p.Name(), ev.Position, func(tx core.App) error {
		return (&%[1]s{app: tx}).Apply(ctx, ev)
	})
}

// Checkpoints is where the projection's position lives: data.db, beside its
// rows.
func (p *%[1]s) Checkpoints() consumers.CheckpointStore { return projections.Positions{App: p.app} }
`, typeName)
}

// projectionGoShape is the Go projection for rm, before Commit.
func (d Domain) projectionGoShape(pkg string, rm ReadModel) string {
	if rm.RowsPerListItem != nil {
		return d.itemRowsProjectionGo(pkg, rm)
	}
	src := d.projectionGoBody(pkg, rm)
	if values := byEventValues(rm); len(values) > 0 {
		src = goByEvent(src, rm, values)
	}
	if len(rm.RowKeyField) == 0 {
		return src
	}
	several := len(rm.RowKeyField) > 1
	typeName := ExportName(rm.Collection) + "Projection"
	src = strings.ReplaceAll(src, "ev.AggregateID", "p.rowKey(ev)")
	if several {
		src = strings.Replace(src, "\t\"github.com/jamestryand/pocketcqrs/events\"\n", "\t\"github.com/jamestryand/pocketcqrs/edges\"\n\t\"github.com/jamestryand/pocketcqrs/events\"\n", 1)
	} else {
		src = strings.Replace(src, "\t\"errors\"\n", "\t\"errors\"\n\t\"strconv\"\n", 1)
	}
	if !strings.Contains(src, "\"encoding/json\"") {
		src = strings.Replace(src, "\t\"errors\"\n", "\t\"encoding/json\"\n\t\"errors\"\n", 1)
	}
	handled := append(append([]string{}, rm.On...), rm.RemovedBy...)
	guard := fmt.Sprintf("func (p *%s) Apply(ctx context.Context, ev events.Event) error {\n", typeName)
	src = strings.Replace(src, guard, guard+fmt.Sprintf(
		"\tswitch ev.Type {\n\tcase %s:\n\t\tif p.rowKey(ev) == \"\" {\n\t\t\treturn errors.New(\"event \" + ev.Type + \" carries no %s to key its row\")\n\t\t}\n\t}\n",
		quotedList(dedupe(handled)), strings.Join(rm.RowKeyField, " and ")), 1)
	if several {
		return src + fmt.Sprintf(`
// rowKey is the row an event updates (rowKeyField, schema 6.7.0): its %[2]s,
// joined so that two different sets of values never make one key. "" when the
// event doesn't carry them all.
func (p *%[1]s) rowKey(ev events.Event) string {
	var data map[string]any
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return ""
	}
	var parts []string
	for _, name := range []string{%[3]s} {
		part, err := edges.TargetID(data[name])
		if err != nil {
			return ""
		}
		parts = append(parts, part)
	}
	return edges.JoinTarget(parts)
}
`, typeName, strings.Join(rm.RowKeyField, " and "), quotedList(rm.RowKeyField))
	}
	return src + fmt.Sprintf(`
// rowKey is the row an event updates (rowKeyField, schema 3.14.0): its %[2]s,
// not its stream. "" when the event doesn't carry it.
func (p *%[1]s) rowKey(ev events.Event) string {
	var data map[string]any
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return ""
	}
	switch key := data[%[2]q].(type) {
	case string:
		return key
	case float64:
		return strconv.FormatFloat(key, 'f', -1, 64)
	}
	return ""
}
`, typeName, rm.RowKeyField[0])
}

// goByEvent wraps a Go projection's Apply with its byEvent fields (schema
// 3.16.0): after the event's own row op, each field it names is set to its
// literal on the same row (a removal stays a removal).
func goByEvent(src string, rm ReadModel, values map[string]map[string]any) string {
	typeName := ExportName(rm.Collection) + "Projection"
	src = strings.Replace(src, fmt.Sprintf("func (p *%s) Apply(ctx context.Context, ev events.Event) error {", typeName),
		fmt.Sprintf("func (p *%s) applyEvent(ctx context.Context, ev events.Event) error {", typeName), 1)
	events := make([]string, 0, len(values))
	for ev := range values {
		if !contains(rm.RemovedBy, ev) {
			events = append(events, ev)
		}
	}
	sort.Strings(events)
	var b strings.Builder
	b.WriteString("\n// Apply is applyEvent, then the byEvent fields (schema 3.16.0): a field set\n")
	b.WriteString("// to a literal per event; an event not named leaves it as it was.\n")
	fmt.Fprintf(&b, "func (p *%s) Apply(ctx context.Context, ev events.Event) error {\n", typeName)
	b.WriteString("\tif err := p.applyEvent(ctx, ev); err != nil {\n\t\treturn err\n\t}\n")
	b.WriteString("\tvar values map[string]any\n\tswitch ev.Type {\n")
	for _, ev := range events {
		fields := make([]string, 0, len(values[ev]))
		for f := range values[ev] {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		parts := make([]string, len(fields))
		for i, f := range fields {
			parts[i] = fmt.Sprintf("%q: %s", f, goLiteral(values[ev][f]))
		}
		fmt.Fprintf(&b, "\tcase %q:\n\t\tvalues = map[string]any{%s}\n", ev, strings.Join(parts, ", "))
	}
	b.WriteString("\tdefault:\n\t\treturn nil\n\t}\n")
	// a plain projection's merge has just written the row; a derived one
	// may not have (its triggers skip the merge), so it creates it here
	if strings.Contains(src, ") getOrCreate(rowKey string)") {
		b.WriteString("\trec, err := p.getOrCreate(ev.AggregateID)\n")
	} else {
		fmt.Fprintf(&b, "\trec, err := p.app.FindFirstRecordByData(%q, %q, ev.AggregateID)\n", rm.Collection, rm.Key)
	}
	b.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
	b.WriteString("\tfor field, value := range values {\n\t\trec.Set(field, value)\n\t}\n")
	b.WriteString("\treturn p.app.SaveWithContext(writeguard.MarkInternal(ctx), rec)\n}\n")
	return src + b.String()
}

// toggleEvents is the events a toggle derives from: on the row's own
// stream, so they also merge their fields onto it.
func toggleEvents(derived map[string][]derivedAction) map[string]bool {
	out := map[string]bool{}
	for ev, acts := range derived {
		for _, a := range acts {
			if a.kind == DerivationToggle && !a.isGroupBy {
				out[ev] = true
			}
		}
	}
	return out
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (d Domain) projectionGoBody(pkg string, rm ReadModel) string {
	on := rm.On
	if len(on) == 0 {
		on = d.Events()
	}
	// a removal does only that (schema 3.9.0): it leaves every other case
	on = without(on, rm.RemovedBy)

	derived, order := collectDerivedActions(rm.Fields, rm.Key)
	order = without(order, rm.RemovedBy)

	typeName := ExportName(rm.Collection) + "Projection"
	ctor := "New" + ExportName(rm.Collection)

	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkg)

	if len(derived) == 0 {
		writeProjectionImports(&b, true)
		writeProjectionHeader(&b, d, rm, ctor, typeName)
		writeProjectionPlainApply(&b, rm, on, typeName)
		writeProjectionRemove(&b, rm, typeName)
		writeProjectionScopes(&b, rm, typeName)
		return b.String()
	}

	// At least one field is a fold over named events (a toggle,
	// a count or a sum) rather than a same-named payload copy. Those
	// trigger events are pulled OUT of the generic merge entirely and
	// routed to dedicated per-kind helpers instead — an event that feeds a
	// derived field is treated as a derivation trigger only, never also
	// merged generically, which is the one simplification this generator
	// makes (see the codegen-handwrite-gaps write-up for the rationale).
	mergeEvents := subtractStrings(on, derived)
	seeds := toggleEvents(derived) // they merge too: see projectionBody
	plainColumns := plainColumnNames(rm.Fields, rm.Key)
	usesToggle, usesCount, usesSum := false, false, false
	usesGroupByCount, usesGroupBySum := false, false
	for _, acts := range derived {
		for _, a := range acts {
			switch {
			case a.isGroupBy && a.kind == DerivationCount:
				usesGroupByCount = true
			case a.isGroupBy && a.kind == DerivationSum:
				usesGroupBySum = true
			case a.kind == DerivationToggle:
				usesToggle = true
			case a.kind == DerivationCount:
				usesCount = true
			case a.kind == DerivationSum:
				usesSum = true
			}
		}
	}
	usesJSON := len(mergeEvents) > 0 || len(seeds) > 0 || usesCount || usesSum || usesGroupByCount || usesGroupBySum

	writeProjectionImports(&b, usesJSON)
	writeProjectionHeader(&b, d, rm, ctor, typeName)

	fmt.Fprintf(&b, "func (p *%s) Apply(ctx context.Context, ev events.Event) error {\n", typeName)
	b.WriteString("\tswitch ev.Type {\n")
	writeRemovalCase(&b, rm)
	// String literals, not the aggregate's own event constants: On may
	// legitimately name another aggregate's events entirely (read models
	// are cross-cutting -- see Warnings' "intended if it folds another
	// aggregate's events" note), which this package's decider.go would not
	// have declared a constant for.
	if len(mergeEvents) > 0 {
		fmt.Fprintf(&b, "\tcase %s:\n", quotedList(mergeEvents))
		b.WriteString("\t\treturn p.applyMerge(ctx, ev)\n")
	}
	for _, evName := range order {
		fmt.Fprintf(&b, "\tcase %q:\n", evName)
		calls := make([]string, 0, len(derived[evName])+1)
		if seeds[evName] {
			calls = append(calls, "p.applyMerge(ctx, ev)")
		}
		for _, a := range derived[evName] {
			calls = append(calls, a.call())
		}
		for i, call := range calls {
			if i == len(calls)-1 {
				fmt.Fprintf(&b, "\t\treturn %s\n", call)
			} else {
				fmt.Fprintf(&b, "\t\tif err := %s; err != nil {\n\t\t\treturn err\n\t\t}\n", call)
			}
		}
	}
	b.WriteString("\tdefault:\n\t\treturn nil\n\t}\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (p *%s) getOrCreate(rowKey string) (*core.Record, error) {\n", typeName)
	fmt.Fprintf(&b, "\trec, err := p.app.FindFirstRecordByData(%q, %q, rowKey)\n", rm.Collection, rm.Key)
	b.WriteString("\tif err != nil && !errors.Is(err, sql.ErrNoRows) {\n\t\treturn nil, err\n\t}\n")
	b.WriteString("\tif rec != nil {\n\t\treturn rec, nil\n\t}\n")
	fmt.Fprintf(&b, "\tcol, err := p.app.FindCollectionByNameOrId(%q)\n", rm.Collection)
	b.WriteString("\tif err != nil {\n\t\treturn nil, err\n\t}\n")
	b.WriteString("\trec = core.NewRecord(col)\n")
	fmt.Fprintf(&b, "\trec.Set(%q, rowKey)\n", rm.Key)
	for _, def := range derivedInitDefaults(rm.Fields) {
		fmt.Fprintf(&b, "\trec.Set(%q, %s)\n", def.name, def.literal)
	}
	b.WriteString("\treturn rec, nil\n}\n\n")

	if len(mergeEvents) > 0 || len(seeds) > 0 {
		fmt.Fprintf(&b, "func (p *%s) applyMerge(ctx context.Context, ev events.Event) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\tvar data map[string]any\n")
		b.WriteString("\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trec, err := p.getOrCreate(ev.AggregateID)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		if len(plainColumns) > 0 {
			writeColumnMerge(&b, rm, plainColumns)
		}
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	if usesToggle {
		b.WriteString("// setToggle sets a toggle-derivation field, keyed by the triggering\n")
		b.WriteString("// event's own aggregate id (toggle events are always on the read model's\n")
		b.WriteString("// own stream, per eventmodelschema's fieldDerivation shape).\n")
		fmt.Fprintf(&b, "func (p *%s) setToggle(ctx context.Context, rowKey, field string, value bool) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\trec, err := p.getOrCreate(rowKey)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trec.Set(field, value)\n")
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	if usesCount {
		b.WriteString("// bumpCount adjusts a count-derivation field. rowKeyField names the\n")
		b.WriteString("// payload field on the triggering event carrying the TARGET row's key —\n")
		b.WriteString("// the event is usually on a different stream than this read model's own\n")
		b.WriteString("// (an assignment event rolling up onto its team), so the row can't be\n")
		b.WriteString("// found by ev.AggregateID the way a same-aggregate field can.\n")
		fmt.Fprintf(&b, "func (p *%s) bumpCount(ctx context.Context, ev events.Event, field, rowKeyField string, delta int) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\tvar data map[string]any\n\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trowKey, _ := data[rowKeyField].(string)\n")
		b.WriteString("\trec, err := p.getOrCreate(rowKey)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trec.Set(field, rec.GetInt(field)+delta)\n")
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	if usesSum {
		b.WriteString("// bumpSum is bumpCount's sibling for a running total: amountField names\n")
		b.WriteString("// the numeric payload field to add or subtract, sign is +1/-1.\n")
		fmt.Fprintf(&b, "func (p *%s) bumpSum(ctx context.Context, ev events.Event, field, amountField, rowKeyField string, sign float64) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\tvar data map[string]any\n\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trowKey, _ := data[rowKeyField].(string)\n")
		b.WriteString("\tamount, _ := data[amountField].(float64)\n")
		b.WriteString("\trec, err := p.getOrCreate(rowKey)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trec.Set(field, rec.GetFloat(field)+sign*amount)\n")
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	if usesGroupByCount || usesGroupBySum {
		b.WriteString("// groupByEntry finds-or-creates the ROW WITHIN field's own nested JSON\n")
		b.WriteString("// list matching groupKeyField/groupKeyValue, so bumpGroupByCount/\n")
		b.WriteString("// bumpGroupBySum share one read-modify-write instead of repeating it per\n")
		b.WriteString("// kind. The returned entry is already the last element of rows (or was\n")
		b.WriteString("// just appended as one) — since a map is a reference type, the caller's\n")
		b.WriteString("// mutations to entry are visible through rows without any index bookkeeping.\n")
		fmt.Fprintf(&b, "func (p *%s) groupByEntry(rec *core.Record, field, groupKeyField string, groupKeyValue any) (map[string]any, []map[string]any) {\n", typeName)
		b.WriteString("\tvar rows []map[string]any\n")
		b.WriteString("\t_ = rec.UnmarshalJSONField(field, &rows)\n")
		b.WriteString("\tfor _, entry := range rows {\n")
		b.WriteString("\t\tif entry[groupKeyField] == groupKeyValue {\n\t\t\treturn entry, rows\n\t\t}\n")
		b.WriteString("\t}\n")
		b.WriteString("\tentry := map[string]any{groupKeyField: groupKeyValue}\n")
		b.WriteString("\treturn entry, append(rows, entry)\n")
		b.WriteString("}\n\n")
	}

	if usesGroupByCount {
		b.WriteString("// bumpGroupByCount is bumpCount's nested-list sibling (schema 2.3.0's\n")
		b.WriteString("// groupBy derivation): rowKeyField names the payload field on the\n")
		b.WriteString("// triggering event carrying the TOP-LEVEL row's key (unrelated to\n")
		b.WriteString("// groupKeyField, which only picks the entry WITHIN that row's own list).\n")
		fmt.Fprintf(&b, "func (p *%s) bumpGroupByCount(ctx context.Context, ev events.Event, field, groupKeyField, subfield, rowKeyField string, delta int) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\tvar data map[string]any\n\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trowKey, _ := data[rowKeyField].(string)\n")
		b.WriteString("\trec, err := p.getOrCreate(rowKey)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\tentry, rows := p.groupByEntry(rec, field, groupKeyField, data[groupKeyField])\n")
		b.WriteString("\tcurrent, _ := entry[subfield].(float64)\n")
		b.WriteString("\tentry[subfield] = current + float64(delta)\n")
		b.WriteString("\trec.Set(field, rows)\n")
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	if usesGroupBySum {
		b.WriteString("// bumpGroupBySum is bumpGroupByCount's sibling for a running total within\n")
		b.WriteString("// a group entry: amountField names the numeric payload field to add or\n")
		b.WriteString("// subtract, sign is +1/-1.\n")
		fmt.Fprintf(&b, "func (p *%s) bumpGroupBySum(ctx context.Context, ev events.Event, field, groupKeyField, subfield, amountField, rowKeyField string, sign float64) error {\n", typeName)
		b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n")
		b.WriteString("\tvar data map[string]any\n\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\trowKey, _ := data[rowKeyField].(string)\n")
		b.WriteString("\tamount, _ := data[amountField].(float64)\n")
		b.WriteString("\trec, err := p.getOrCreate(rowKey)\n\tif err != nil {\n\t\treturn err\n\t}\n")
		b.WriteString("\tentry, rows := p.groupByEntry(rec, field, groupKeyField, data[groupKeyField])\n")
		b.WriteString("\tcurrent, _ := entry[subfield].(float64)\n")
		b.WriteString("\tentry[subfield] = current + sign*amount\n")
		b.WriteString("\trec.Set(field, rows)\n")
		b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n}\n\n")
	}

	writeProjectionRemove(&b, rm, typeName)
	writeProjectionScopes(&b, rm, typeName)
	return b.String()
}

// without is list minus every name in drop, in list's order.
func without(list, drop []string) []string {
	if len(drop) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		keep := true
		for _, d := range drop {
			keep = keep && s != d
		}
		if keep {
			out = append(out, s)
		}
	}
	return out
}

// writeRemovalCase routes the read model's removals (schema 3.9.0) to
// remove, ahead of every other case.
func writeRemovalCase(b *strings.Builder, rm ReadModel) {
	if len(rm.RemovedBy) == 0 {
		return
	}
	fmt.Fprintf(b, "\tcase %s:\n", quotedList(rm.RemovedBy))
	b.WriteString("\t\treturn p.remove(ctx, ev.AggregateID) // removedByEventIds (schema 3.9.0)\n")
}

// writeProjectionRemove emits the helper a removal calls: delete the row
// with this key, if there is one.
func writeProjectionRemove(b *strings.Builder, rm ReadModel, typeName string) {
	if len(rm.RemovedBy) == 0 {
		return
	}
	fmt.Fprintf(b, "\n// remove deletes the row a removal targets (schema 3.9.0). A row that\n")
	b.WriteString("// isn't there is already removed: a redelivery does nothing.\n")
	fmt.Fprintf(b, "func (p *%s) remove(ctx context.Context, rowKey string) error {\n", typeName)
	fmt.Fprintf(b, "\trec, err := p.app.FindFirstRecordByData(%q, %q, rowKey)\n", rm.Collection, rm.Key)
	b.WriteString("\tif errors.Is(err, sql.ErrNoRows) {\n\t\treturn nil\n\t}\n")
	b.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
	b.WriteString("\treturn p.app.DeleteWithContext(writeguard.MarkInternal(ctx), rec)\n}\n")
}

// writeProjectionImports emits the import block every generated projection
// shares. json is only used by the generic merge path and by count/sum
// derivations — a read model with ONLY a toggle derivation and no plain
// merge events needs it emitted conditionally, or the generated file fails
// to compile with an unused import.
func writeProjectionImports(b *strings.Builder, usesJSON bool) {
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n")
	b.WriteString("\t\"database/sql\"\n")
	if usesJSON {
		b.WriteString("\t\"encoding/json\"\n")
	}
	b.WriteString("\t\"errors\"\n\n")
	b.WriteString("\t\"github.com/pocketbase/pocketbase/core\"\n\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/events\"\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/writeguard\"\n")
	b.WriteString(")\n\n")
}

func writeProjectionHeader(b *strings.Builder, d Domain, rm ReadModel, ctor, typeName string) {
	fmt.Fprintf(b, "// %s projects %s events into the %q collection, one row per %s\n", ctor, d.Aggregate, rm.Collection, d.Aggregate)
	b.WriteString("// stream keyed by the aggregate id — a generic field-merge, the same shape\n")
	b.WriteString("// the JS scaffolder's project() produces. Port your own per-event rules\n")
	b.WriteString("// once they've settled; the collection itself becomes an ordinary\n")
	b.WriteString("// PocketBase migration (see migrations/1754200000_tasks_collection.go for\n")
	b.WriteString("// the shape) — this file does not create it.\n")
	if len(rm.RequiredRole) > 0 {
		fmt.Fprintf(b, "// requiredRole (schema 2.7.0): %s must be able to read %q. This target has\n",
			strings.Join(rm.RequiredRole, " or "), rm.Collection)
		b.WriteString("// no generated collection/rule step (unlike the JS target's //@rule) --\n")
		b.WriteString("// set ListRule/ViewRule yourself in that hand-written migration.\n")
	}
	fmt.Fprintf(b, "func %s(app core.App) *%s { return &%s{app: app} }\n\n", ctor, typeName, typeName)
	fmt.Fprintf(b, "type %s struct {\n\tapp core.App\n}\n\n", typeName)
	fmt.Fprintf(b, "func (p *%s) Name() string { return %q }\n", typeName, rm.Collection)
	fmt.Fprintf(b, "func (p *%s) Collections() []string { return []string{%q} }\n\n", typeName, rm.Collection)
}

// writeProjectionPlainApply is the original, pre-Finding-3 generic
// field-merge Apply — kept byte-for-byte unchanged for a read model with no
// derived fields, so an existing generated file only changes when the
// model actually asks for a fold.
func writeProjectionPlainApply(b *strings.Builder, rm ReadModel, on []string, typeName string) {
	columns := make([]string, 0, len(rm.Fields))
	for _, f := range rm.Fields {
		if f.Name != rm.Key {
			columns = append(columns, f.Name)
		}
	}
	sort.Strings(columns)

	fmt.Fprintf(b, "func (p *%s) Apply(ctx context.Context, ev events.Event) error {\n", typeName)
	b.WriteString("\tswitch ev.Type {\n")
	writeRemovalCase(b, rm)
	fmt.Fprintf(b, "\tcase %s:\n", quotedList(on))
	b.WriteString("\tdefault:\n\t\treturn nil\n\t}\n")
	b.WriteString("\tctx = writeguard.MarkInternal(ctx)\n\n")
	b.WriteString("\tvar data map[string]any\n")
	b.WriteString("\tif err := json.Unmarshal(ev.Data, &data); err != nil {\n\t\treturn err\n\t}\n\n")
	fmt.Fprintf(b, "\trec, err := p.app.FindFirstRecordByData(%q, %q, ev.AggregateID)\n", rm.Collection, rm.Key)
	b.WriteString("\tif err != nil && !errors.Is(err, sql.ErrNoRows) {\n\t\treturn err\n\t}\n")
	b.WriteString("\tif rec == nil {\n")
	fmt.Fprintf(b, "\t\tcol, err := p.app.FindCollectionByNameOrId(%q)\n", rm.Collection)
	b.WriteString("\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n")
	b.WriteString("\t\trec = core.NewRecord(col)\n")
	fmt.Fprintf(b, "\t\trec.Set(%q, ev.AggregateID)\n", rm.Key)
	b.WriteString("\t}\n")
	if len(columns) > 0 {
		writeColumnMerge(b, rm, columns)
	}
	b.WriteString("\treturn p.app.SaveWithContext(ctx, rec)\n")
	b.WriteString("}\n")
}

// QuerySpecName is the generated queryroute.Spec variable for a read model.
func QuerySpecName(rm ReadModel) string { return ExportName(rm.Collection) + "Query" }

// queryGo emits a read model's route spec (package queryroute serves it):
// its columns, which are personal data and under whose subject, its
// requiredRole, and the shared subject column self-access needs.
func queryGo(pkg string, rm ReadModel, on []string) string {
	cols := []string{rm.Key}
	seen := map[string]bool{rm.Key: true}
	piiSubject := map[string]string{}
	for _, f := range rm.Fields {
		if !seen[f.Name] {
			seen[f.Name] = true
			cols = append(cols, f.Name)
		}
		if f.PII {
			piiSubject[f.Name] = f.PIISubject
		}
	}
	// self-access comes from the read model's own declaration (schema
	// 3.2.0), never from its personal data: a model that doesn't declare it
	// gives a caller without the role nothing
	self := ""
	if rm.SelfAccess != nil {
		self = rm.SelfAccess.SubjectField
	}

	name := QuerySpecName(rm)
	var matches []ReadModelFilter
	for _, filt := range rm.Filters {
		if filt.Kind == FilterMatch {
			matches = append(matches, filt)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	if len(matches) > 0 {
		b.WriteString("import (\n\t\"github.com/jamestryand/pocketcqrs/queryroute\"\n\t\"github.com/jamestryand/pocketcqrs/searchindex\"\n)\n\n")
		search := SearchSpecName(rm)
		fmt.Fprintf(&b, "// %s is %q's match filters, indexed in search.db (package\n", search, rm.Collection)
		b.WriteString("// searchindex). Register it before the read route, after the store's startup\n// purge:\n//\n")
		fmt.Fprintf(&b, "//\tidx, err := searchindex.Register(ctx, engine, searchStore, %s, &piiDeps, indexKey)\n", search)
		fmt.Fprintf(&b, "var %s = searchindex.Spec{\n", search)
		fmt.Fprintf(&b, "\tCollection: %q,\n\tEvents: []string{%s},\n", rm.Collection, quotedList(on))
		if len(rm.RowKeyField) > 0 {
			fmt.Fprintf(&b, "\tRowKey: []string{%s},\n", quotedList(rm.RowKeyField))
		}
		b.WriteString("\tFields: []searchindex.Field{\n")
		for _, filt := range matches {
			fmt.Fprintf(&b, "\t\t{Param: %q, Field: %q, Mode: %q", filt.Param, filt.Field, filt.Mode)
			if filt.Normalize != "" {
				fmt.Fprintf(&b, ", Normalize: %q", filt.Normalize)
			}
			if filt.MinPrefixLength > 0 {
				fmt.Fprintf(&b, ", MinPrefix: %d", filt.MinPrefixLength)
			}
			if _, isPII := piiSubject[filt.Field]; isPII {
				b.WriteString(", PII: true")
			}
			b.WriteString("},\n")
		}
		b.WriteString("\t},\n}\n\n")
	} else {
		b.WriteString("import \"github.com/jamestryand/pocketcqrs/queryroute\"\n\n")
	}
	fmt.Fprintf(&b, "// %s is the generated read route for %q: GET %s%s.\n", name, rm.Collection, "/api/cqrs/rm/", rm.Collection)
	b.WriteString("// Register it once the app serves (it fails rather than serve a\n// misconfigured route):\n//\n")
	fmt.Fprintf(&b, "//\tqueryroute.Register(se, %s, readCfg)\n", name)
	if len(piiSubject) > 0 {
		b.WriteString("//\n// It holds personal data: values are revealed per page, erased ones read\n")
		b.WriteString("// {\"$redacted\":true}, pii columns can't be filtered or sorted on, and\n")
		b.WriteString("// registering locks PocketBase's own record API for the collection to\n// superusers.")
		if len(rm.RequiredRole) == 0 && rm.SelfAccess == nil && !hasGrant(rm) {
			b.WriteString(" No requiredRole or selfAccess is declared,\n// so nobody but superusers can read it.")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "var %s = queryroute.Spec{\n", name)
	fmt.Fprintf(&b, "\tCollection: %q,\n", rm.Collection)
	fmt.Fprintf(&b, "\tKey:        %q,\n", rm.Key)
	fmt.Fprintf(&b, "\tColumns:    []string{%s},\n", quotedList(cols))
	if len(piiSubject) > 0 {
		keys := make([]string, 0, len(piiSubject))
		for k := range piiSubject {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, len(keys))
		for i, k := range keys {
			pairs[i] = fmt.Sprintf("%q: %q", k, piiSubject[k])
		}
		fmt.Fprintf(&b, "\tPII:        map[string]string{%s},\n", strings.Join(pairs, ", "))
	}
	if rm.Public {
		b.WriteString("\tPublic:     true,\n")
	}
	if len(rm.RequiredRole) > 0 {
		fmt.Fprintf(&b, "\tRequiredRole: []string{%s},\n", quotedList(rm.RequiredRole))
	}
	if self != "" {
		fmt.Fprintf(&b, "\tSelfSubject: %q,\n", self)
		if rm.SelfAccess.Param != "" {
			fmt.Fprintf(&b, "\tSelfParam: %q,\n", rm.SelfAccess.Param)
		}
	}
	if hasGrant(rm) {
		b.WriteString("\tGrants: []queryroute.Grant{\n")
		for _, sc := range rm.Scopes {
			if sc.GrantsAccess {
				fmt.Fprintf(&b, "\t\t{Collection: %q, MatchField: %q, SelectField: %q, LocalField: %q},\n",
					sc.Via.Collection, sc.Via.MatchParamTo, sc.Via.SelectField, sc.Via.FilterLocalField)
			}
		}
		b.WriteString("\t},\n")
	}
	if len(matches) > 0 {
		fmt.Fprintf(&b, "\tMatch: %s.Fields,\n", SearchSpecName(rm))
	}
	b.WriteString("}\n")
	return b.String()
}

// SearchSpecName is the generated searchindex.Spec variable for a read model
// with match filters.
func SearchSpecName(rm ReadModel) string { return ExportName(rm.Collection) + "Search" }

// writeColumnMerge copies payload fields into same-named columns. A
// personal-data column stores the envelope's JSON text as it is, never a
// revealed value: what can't forget holds ciphertext, so a rebuild stays a
// pure function of the log and erasure needs nothing done here. A read model
// with no personal data gets exactly the loop it always had.
func writeColumnMerge(b *strings.Builder, rm ReadModel, columns []string) {
	piiCol := map[string]bool{}
	for _, f := range rm.Fields {
		if f.PII {
			piiCol[f.Name] = true
		}
	}
	var plain, personal []string
	for _, c := range columns {
		if piiCol[c] {
			personal = append(personal, c)
		} else {
			plain = append(plain, c)
		}
	}
	if len(plain) > 0 {
		fmt.Fprintf(b, "\tfor _, name := range []string{%s} {\n", quotedList(plain))
		b.WriteString("\t\tif v, ok := data[name]; ok {\n\t\t\trec.Set(name, v)\n\t\t}\n\t}\n")
	}
	if len(personal) > 0 {
		b.WriteString("\t// personal data: the $pii envelope's JSON text, stored as is and never\n")
		b.WriteString("\t// revealed here (a text column; the generated query route reveals it)\n")
		fmt.Fprintf(b, "\tfor _, name := range []string{%s} {\n", quotedList(personal))
		b.WriteString("\t\tif v, ok := data[name]; ok && v == nil {\n\t\t\trec.Set(name, \"\") // cleared\n\t\t} else if ok {\n")
		b.WriteString("\t\t\tenv, err := json.Marshal(v)\n\t\t\tif err != nil {\n\t\t\t\treturn err\n\t\t\t}\n")
		b.WriteString("\t\t\trec.Set(name, string(env))\n\t\t}\n\t}\n")
	}
}

// writeProjectionScopes appends one Resolve<Param> helper per declared
// scope, independent of whether the read model has any derived fields.
// There is no generated query function anywhere in this package for a
// stateView read (reads go straight through PocketBase's own API in
// consumer code) — so a scoped query has nowhere existing to plug into.
// This generates the resolution half of the semi-join instead: the set of
// this read model's own key values the param allows, which the caller folds
// into whatever filter they build (see the recomputeTotals-style
// FindRecordsByFilter precedent in projections/orders.go).
func writeProjectionScopes(b *strings.Builder, rm ReadModel, typeName string) {
	for _, sc := range rm.Scopes {
		fmt.Fprintf(b, "// Resolve%s resolves the %q scope: %s on %q selects which\n",
			ExportName(sc.Param), sc.Param, sc.Via.MatchParamTo, sc.Via.Collection)
		fmt.Fprintf(b, "// %s values are in scope for a given %s. Build your own %q-IN-(...)\n",
			sc.Via.SelectField, sc.Param, sc.Via.FilterLocalField)
		b.WriteString("// PocketBase filter from the returned values.\n")
		fmt.Fprintf(b, "func (p *%s) Resolve%s(value string) ([]string, error) {\n", typeName, ExportName(sc.Param))
		fmt.Fprintf(b, "\trows, err := p.app.FindRecordsByFilter(%q, %q, \"\", -1, 0, map[string]any{\"v\": value})\n",
			sc.Via.Collection, sc.Via.MatchParamTo+" = {:v}")
		b.WriteString("\tif err != nil {\n\t\treturn nil, err\n\t}\n")
		b.WriteString("\tids := make([]string, 0, len(rows))\n")
		b.WriteString("\tfor _, r := range rows {\n")
		fmt.Fprintf(b, "\t\tids = append(ids, r.GetString(%q))\n", sc.Via.SelectField)
		b.WriteString("\t}\n\treturn ids, nil\n}\n\n")
	}
}

// derivedAction is one event's effect on one derived field, resolved from a
// FieldDerivation's split on/off/increment/decrement/add/subtract id lists
// into a single per-event, per-field operation.
type derivedAction struct {
	field     string
	kind      string
	boolValue bool

	delta       int
	sign        float64
	amountField string
	rowKeyField string // count/sum only; "" is unused by toggle

	// isGroupBy marks an action that bumps a SUBFIELD nested within field's
	// own grouped-rollup list (schema 2.3.0), rather than field itself as a
	// plain scalar column. kind/delta/sign/amountField above still describe
	// the SUBFIELD's own count/sum derivation; rowKeyField above is
	// unchanged too — it still resolves the TOP-LEVEL row, exactly as it
	// does for a plain count/sum column. groupKeyField/subfield below are
	// meaningful only when isGroupBy is true.
	isGroupBy bool
	// groupKeyField names the entry property, WITHIN field's own nested
	// list, that carries the group key (the parent Field.Derivation's own
	// GroupByField).
	groupKeyField string
	// subfield names the entry property this action bumps.
	subfield string
}

func (a derivedAction) call() string {
	if a.isGroupBy {
		switch a.kind {
		case DerivationCount:
			return fmt.Sprintf("p.bumpGroupByCount(ctx, ev, %q, %q, %q, %q, %d)",
				a.field, a.groupKeyField, a.subfield, a.rowKeyField, a.delta)
		case DerivationSum:
			return fmt.Sprintf("p.bumpGroupBySum(ctx, ev, %q, %q, %q, %q, %q, %g)",
				a.field, a.groupKeyField, a.subfield, a.amountField, a.rowKeyField, a.sign)
		default:
			return "nil" // unreachable: mapping/Validate reject a groupBy subfield of any other kind
		}
	}
	switch a.kind {
	case DerivationToggle:
		return fmt.Sprintf("p.setToggle(ctx, ev.AggregateID, %q, %t)", a.field, a.boolValue)
	case DerivationCount:
		return fmt.Sprintf("p.bumpCount(ctx, ev, %q, %q, %d)", a.field, a.rowKeyField, a.delta)
	case DerivationSum:
		return fmt.Sprintf("p.bumpSum(ctx, ev, %q, %q, %q, %g)", a.field, a.amountField, a.rowKeyField, a.sign)
	default:
		return "nil" // unreachable: Validate rejects any other kind before generation runs
	}
}

// collectDerivedActions indexes every derived field's trigger events into
// per-event action lists, plus the events in FIRST-SEEN order across fields
// (declaration order) so the generated switch is deterministic across
// regenerations of the same model — map iteration order is not.
func collectDerivedActions(fields []Field, rmKey string) (map[string][]derivedAction, []string) {
	actions := map[string][]derivedAction{}
	var order []string
	add := func(ev string, a derivedAction) {
		if _, ok := actions[ev]; !ok {
			order = append(order, ev)
		}
		actions[ev] = append(actions[ev], a)
	}
	for _, f := range fields {
		dv := f.Derivation
		if dv == nil {
			continue
		}
		switch dv.Kind {
		case DerivationToggle:
			for _, ev := range dv.OnEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationToggle, boolValue: true})
			}
			for _, ev := range dv.OffEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationToggle, boolValue: false})
			}
		case DerivationCount:
			rowKey := dv.RowKeyField
			if rowKey == "" {
				rowKey = rmKey
			}
			for _, ev := range dv.IncrementOnEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationCount, delta: 1, rowKeyField: rowKey})
			}
			for _, ev := range dv.DecrementOnEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationCount, delta: -1, rowKeyField: rowKey})
			}
		case DerivationSum:
			rowKey := dv.RowKeyField
			if rowKey == "" {
				rowKey = rmKey
			}
			for _, ev := range dv.AddOnEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationSum, sign: 1, amountField: dv.AmountField, rowKeyField: rowKey})
			}
			for _, ev := range dv.SubtractOnEventIDs {
				add(ev, derivedAction{field: f.Name, kind: DerivationSum, sign: -1, amountField: dv.AmountField, rowKeyField: rowKey})
			}
		case DerivationGroupBy:
			// f itself carries no trigger events of its own -- every action
			// comes from a SUBFIELD's own count/sum derivation, computed
			// within its group rather than across the whole read model. A
			// toggle subfield is rejected upstream (mapping.go / Validate),
			// so there is nothing to collect for one here; the subfield
			// named by dv.GroupByField carries no derivation at all (its
			// value is the group key itself), so it is skipped too.
			for _, sf := range f.Subfields {
				sdv := sf.Derivation
				if sdv == nil {
					continue
				}
				switch sdv.Kind {
				case DerivationCount:
					rowKey := sdv.RowKeyField
					if rowKey == "" {
						rowKey = rmKey
					}
					for _, ev := range sdv.IncrementOnEventIDs {
						add(ev, derivedAction{field: f.Name, kind: DerivationCount, delta: 1, rowKeyField: rowKey,
							isGroupBy: true, groupKeyField: dv.GroupByField, subfield: sf.Name})
					}
					for _, ev := range sdv.DecrementOnEventIDs {
						add(ev, derivedAction{field: f.Name, kind: DerivationCount, delta: -1, rowKeyField: rowKey,
							isGroupBy: true, groupKeyField: dv.GroupByField, subfield: sf.Name})
					}
				case DerivationSum:
					rowKey := sdv.RowKeyField
					if rowKey == "" {
						rowKey = rmKey
					}
					for _, ev := range sdv.AddOnEventIDs {
						add(ev, derivedAction{field: f.Name, kind: DerivationSum, sign: 1, amountField: sdv.AmountField, rowKeyField: rowKey,
							isGroupBy: true, groupKeyField: dv.GroupByField, subfield: sf.Name})
					}
					for _, ev := range sdv.SubtractOnEventIDs {
						add(ev, derivedAction{field: f.Name, kind: DerivationSum, sign: -1, amountField: sdv.AmountField, rowKeyField: rowKey,
							isGroupBy: true, groupKeyField: dv.GroupByField, subfield: sf.Name})
					}
				}
			}
		}
	}
	return actions, order
}

// plainColumnNames is columnNames restricted to fields with no derivation —
// a derived field is never generically copied from a same-named payload
// key, it is only ever set by its own dedicated helper.
func plainColumnNames(fields []Field, key string) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f.Name != key && f.Derivation == nil {
			out = append(out, f.Name)
		}
	}
	sort.Strings(out)
	return out
}

// derivedFieldDefault is one derived field's zero-state initializer, applied
// when getOrCreate creates a brand new row so a field a fixture never
// exercises still reads as its declared initial value rather than a bare
// PocketBase zero-value gap.
type derivedFieldDefault struct{ name, literal string }

func derivedInitDefaults(fields []Field) []derivedFieldDefault {
	var out []derivedFieldDefault
	for _, f := range fields {
		dv := f.Derivation
		if dv == nil {
			continue
		}
		switch dv.Kind {
		case DerivationToggle:
			out = append(out, derivedFieldDefault{f.Name, fmt.Sprintf("%t", dv.Initial)})
		case DerivationCount:
			out = append(out, derivedFieldDefault{f.Name, "0"})
		case DerivationSum:
			out = append(out, derivedFieldDefault{f.Name, "0.0"})
		case DerivationGroupBy:
			// an empty list, not a nil field: a stateView read before any
			// contributing event has landed should see "no rows yet", not a
			// missing/null column.
			out = append(out, derivedFieldDefault{f.Name, "[]any{}"})
		}
	}
	return out
}

// subtractStrings returns from's entries that are not a key of the derived
// actions map, preserving from's own order.
func subtractStrings(from []string, derived map[string][]derivedAction) []string {
	out := make([]string, 0, len(from))
	for _, s := range from {
		if _, ok := derived[s]; !ok {
			out = append(out, s)
		}
	}
	return out
}

// forEachReactorGo is forEachReactor as Go: the rows' rules as data, which
// package reactors makes the rows by.
func (d Domain) forEachReactorGo(pkg string, r Reactor) string {
	f, ctor := r.ForEach, ExportName(r.Name)
	typeName, spec := lowerFirst(ctor)+"Reactor", lowerFirst(ctor)+"Rows"
	// as projectionBody has it: an event a count or a sum is made from copies
	// no fields, unless a toggle also reads it
	derived, _ := collectDerivedActions(f.Rows.Fields, f.Rows.Key)
	seeds := toggleEvents(derived)
	var copies []string
	for _, e := range f.Rows.On {
		if (derived[e] == nil || seeds[e]) && !slices.Contains(f.Rows.RemovedBy, e) {
			copies = append(copies, e)
		}
	}
	used := map[string]bool{r.IDField: true}
	for _, m := range f.Match {
		used[m.Row] = true
	}
	for _, n := range f.FromRow {
		used[n] = true
	}
	var fields []string
	for _, c := range plainColumnNames(f.Rows.Fields, f.Rows.Key) {
		if used[c] {
			fields = append(fields, c)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import (\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/events\"\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/reactors\"\n")
	b.WriteString(")\n\n")
	fmt.Fprintf(&b, "// %s dispatches one %s/%s for every matching row of %s — generated\n", ctor, r.Aggregate, r.Command, f.Collection)
	b.WriteString("// automation (the model's forEach, schema 6.5.0). The rows are made from the\n")
	b.WriteString("// events before the triggering one; the read model itself is never read. Each\n")
	b.WriteString("// command can be refused on its own and the others still go.\n")
	fmt.Fprintf(&b, "func %s() reactors.Reactor { return %s{} }\n\n", ctor, typeName)
	fmt.Fprintf(&b, "var %s = reactors.ForEach{\n", spec)
	fmt.Fprintf(&b, "\tKey: %q,\n", f.Rows.Key)
	switch keys := f.Rows.RowKeyField; {
	case len(keys) == 1:
		fmt.Fprintf(&b, "\tRowKeyField: %q,\n", keys[0])
	case len(keys) > 1:
		fmt.Fprintf(&b, "\tRowKeyFields: []string{%s},\n", quotedList(keys))
	}
	list := func(name string, v []string) {
		if len(v) > 0 {
			fmt.Fprintf(&b, "\t%s: []string{%s},\n", name, quotedList(v))
		}
	}
	list("Events", f.Rows.On)
	list("Copies", copies)
	list("Removes", f.Rows.RemovedBy)
	if values := byEventValues(f.Rows); len(values) > 0 {
		b.WriteString("\tSets: map[string]map[string]any{\n")
		for _, e := range f.Rows.On {
			if values[e] == nil {
				continue
			}
			names := make([]string, 0, len(values[e]))
			for n := range values[e] {
				names = append(names, n)
			}
			sort.Strings(names)
			fmt.Fprintf(&b, "\t\t%q: {", e)
			for i, n := range names {
				if i > 0 {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "%q: %#v", n, values[e][n])
			}
			b.WriteString("},\n")
		}
		b.WriteString("\t},\n")
	}
	list("Fields", fields)
	b.WriteString("\tMatch: [][2]string{")
	for i, m := range f.Match {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "{%q, %q}", m.Row, m.Event)
	}
	b.WriteString("},\n")
	fmt.Fprintf(&b, "\tAggregate: %q,\n\tID: %q,\n\tCommand: %q,\n", r.Aggregate, r.IDField, r.Command)
	list("FromRow", f.FromRow)
	list("FromEvent", f.FromEvent)
	b.WriteString("}\n\n")
	fmt.Fprintf(&b, "type %s struct{}\n\n", typeName)
	fmt.Fprintf(&b, "func (%s) Name() string { return %q }\n\n", typeName, r.Name)
	b.WriteString("// React sends nothing: the runtime calls ReactOver, with the rows' events.\n")
	fmt.Fprintf(&b, "func (%s) React(events.Event) []reactors.Reaction { return nil }\n\n", typeName)
	fmt.Fprintf(&b, "func (%s) Triggers(ev events.Event) bool {\n\tswitch ev.Type {\n\tcase %s:\n\t\treturn true\n\t}\n\treturn false\n}\n\n", typeName, quotedList(r.On))
	fmt.Fprintf(&b, "func (%s) RowEvents() []string { return %s.Events }\n\n", typeName, spec)
	fmt.Fprintf(&b, "func (%s) ReactOver(ev events.Event, history []events.Event) ([]reactors.Reaction, error) {\n\treturn %s.Reactions(ev, history)\n}\n\n", typeName, spec)
	fmt.Fprintf(&b, "var _ reactors.RowReactor = %s{}\n", typeName)
	return b.String()
}

func (d Domain) reactorGo(pkg string, r Reactor) string {
	if r.ForEach != nil {
		return d.forEachReactorGo(pkg, r)
	}
	typeName := lowerFirst(ExportName(r.Name)) + "Reactor"
	ctor := ExportName(r.Name)

	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import (\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/decider\"\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/events\"\n")
	b.WriteString("\t\"github.com/jamestryand/pocketcqrs/reactors\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %s reacts to %s's events by dispatching %s/%s — generated\n", ctor, d.Aggregate, r.Aggregate, r.Command)
	b.WriteString("// automation matching the JS scaffolder's reactTo(): one reaction per\n")
	b.WriteString("// triggering event, its payload the causing event's own data untouched.\n")
	fmt.Fprintf(&b, "// The command goes to the %s stream named by the event's %s (the\n", r.Aggregate, r.IDField)
	b.WriteString("// model's targetIdField). Delivery is at-least-once; a redelivery reaches the\n")
	b.WriteString("// same stream, and the runtime skips a reaction already applied.\n")
	fmt.Fprintf(&b, "func %s() reactors.Reactor { return %s{} }\n\n", ctor, typeName)
	fmt.Fprintf(&b, "type %s struct{}\n\n", typeName)
	fmt.Fprintf(&b, "func (%s) Name() string { return %q }\n\n", typeName, r.Name)
	fmt.Fprintf(&b, "func (%s) React(ev events.Event) []reactors.Reaction {\n", typeName)
	b.WriteString("\tswitch ev.Type {\n")
	fmt.Fprintf(&b, "\tcase %s:\n", quotedList(r.On))
	b.WriteString("\tdefault:\n\t\treturn nil\n\t}\n")
	b.WriteString("\treturn []reactors.Reaction{{\n")
	fmt.Fprintf(&b, "\t\tAggregate: %q,\n", r.Aggregate)
	fmt.Fprintf(&b, "\t\tID:        reactors.TargetID(ev, %q),\n", r.IDField)
	b.WriteString("\t\tCommand:   decider.Command{Name: ")
	fmt.Fprintf(&b, "%q, Payload: ev.Data},\n", r.Command)
	b.WriteString("\t}}\n")
	b.WriteString("}\n")
	return b.String()
}

func eventNames(evs []Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Name)
	}
	return out
}

// quotedList renders names as a comma-separated list of Go string literals,
// e.g. []string{"a", "b"} -> `"a", "b"` — used both for []string{...}
// literals and for switch-case lists (a switch case is just a
// comma-separated expression list, so the same rendering serves both).
func quotedList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(quoted, ", ")
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

// goUnsetHelpers: a field nobody gave stays out of an event, on the Go target
// as on the JS one (schema 6.4.0: unset stays unset). Given empty, it is kept;
// given as null, it is written as null, which clears it (schema 6.9.0).
const goUnsetHelpers = `
// unsetGiven is the fields a payload names: true with a value, false as null.
// A field it leaves out is not there.
func unsetGiven(raw json.RawMessage) map[string]bool {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	given := make(map[string]bool, len(fields))
	for k, v := range fields {
		given[k] = string(v) != "null"
	}
	return given
}

// unsetSaid is what a payload says of one field: whether it gives it a value,
// and whether it names it at all.
func unsetSaid(raw json.RawMessage, field string) (given, named bool) {
	given, named = unsetGiven(raw)[field]
	return given, named
}

// unsetKeep drops from an event's data each field nobody named, which stays
// as it was, and writes null for each named as null, which is cleared.
func unsetKeep(data []byte, said func(field string) (given, named bool)) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	changed := false
	for k := range fields {
		given, named := said(k)
		if given {
			continue
		}
		changed = true
		if named {
			fields[k] = json.RawMessage("null")
		} else {
			delete(fields, k)
		}
	}
	if !changed {
		return data, nil
	}
	return json.Marshal(fields)
}
`
