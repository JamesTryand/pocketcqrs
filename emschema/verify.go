package emschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/functions"
	"github.com/jamestryand/pocketcqrs/match"
	"github.com/jamestryand/pocketcqrs/scaffold"
	"github.com/jamestryand/pocketcqrs/verifyharness/wire"
)

// nowFunc is time.Now, overridable in tests so last7Days/lastCalendarMonth
// resolve against a fixed reference instant instead of the real clock.
var nowFunc = time.Now

// scenarioStream is the aggregate id every scenario runs against.
//
// A scenario describes one instance's story — "given these events, when this
// command" — without naming an id, so one is fixed here. Using the same id
// for every scenario is safe because each runs against its own scratch store.
const scenarioStream = "scenario"

// ScenarioResult is one scenario checked against the generated code.
type ScenarioResult struct {
	SliceID    string
	ScenarioID string
	Name       string
	Kind       string
	Passed     bool
	Skipped    bool
	// Hand: the result is chosen by a hand-written hook (schema 3.12.0
	// "hand", 3.13.0 repeated), which only a host's own hooks can decide.
	// The expected events fit one of the command's declared alternatives,
	// so it is not a failure; it isn't a pass either.
	Hand bool
	// Detail says what happened: why it failed, or why it was skipped.
	Detail string
	// Produced is what an accepted command would append, as its stream would
	// hold it (Sequence counts on from the given events); nil when the command
	// was refused, not run, or its outcome is a hand hook's.
	Produced []events.Event
}

// Verify runs a document's scenarios against the code the import generated.
//
// This is what turns a scenario from documentation into a check. A document
// says "given these events, when this command, then these events" — which is
// exactly the shape of a decide dry run — so an import can tell the operator
// whether the code it just generated actually behaves as the model claims,
// before any of it is saved.
//
// Nothing is appended and no decider is registered: every run happens in a
// scratch store under dir, against source held in memory.
//
// A FAILING scenario is not an import error. The generated decider is a
// starting point whose rules are the author's job, so a scenario failing is
// usually the document describing behaviour nobody has written yet — the
// useful output is the list, not a verdict.
func Verify(doc *Document, mapped *Mapped, dir string) ([]ScenarioResult, error) {
	return VerifyWith(doc, mapped, dir, VerifyOptions{})
}

// VerifyOptions says what Verify runs the scenarios against.
type VerifyOptions struct {
	// Host is a functions directory (a host's pb_functions): its own
	// deciders, hand files and projections run in place of the generated
	// ones, matched by file name, so the hooks really decide and a hand
	// projection (schema 3.17.0) really builds its rows. A file the host
	// doesn't have is a skip that says so. Empty: the generated code.
	// With Lang "go" it is a directory of Go packages, one per aggregate
	// (the layout `schema import --lang go` writes).
	Host string
	// Lang "go" runs the scenarios against Go code: the Go the import
	// generates (or the host's), compiled with package verifyharness into a
	// scratch module and run once. Empty or "js": the JS dry run.
	Lang string
	// Pocketcqrs is a checkout of pocketcqrs the Go harness builds against;
	// empty: the version this binary was built from.
	Pocketcqrs string
}

// VerifyWith is Verify against what opts names.
func VerifyWith(doc *Document, mapped *Mapped, dir string, opts VerifyOptions) ([]ScenarioResult, error) {
	v := &verifier{doc: doc, dir: dir, sources: map[string]scaffold.File{}}
	if err := v.indexSources(mapped); err != nil {
		return nil, err
	}
	if opts.Lang == "go" {
		return v.verifyGo(mapped, opts)
	}
	if opts.Host != "" {
		if err := v.useHost(opts.Host); err != nil {
			return nil, err
		}
	}

	var out []ScenarioResult
	for _, s := range doc.Slices {
		for _, sc := range s.Scenarios {
			out = append(out, v.run(s, sc))
		}
	}
	return out, nil
}

type verifier struct {
	doc *Document
	dir string
	// sources maps a generated file name to its content, so a scenario can
	// find the decider or projection it needs to exercise.
	sources map[string]scaffold.File
	// aggregateOf maps a command id to the aggregate that owns it.
	aggregateOf map[string]string
	// collectionOf maps a read model id to its generated collection.
	collectionOf map[string]string
	// eventAggregate maps a generated event TYPE to the aggregate whose
	// decider handles it, so a scenario's `given` can be sorted into the
	// stream it belongs to.
	eventAggregate map[string]string
	// readModels maps a generated collection to its read model, for the
	// rule sandbox's column types.
	readModels map[string]scaffold.ReadModel
	// handStandIns maps an aggregate with hand-written hooks to a hand file
	// whose hooks throw scaffold.HandMarker; outcomes maps a command to its
	// alternatives, to tell a HAND result from a failure.
	handStandIns map[string]string
	outcomes     map[string][]scaffold.Outcome
	// roleField and subjectField are the auth-record fields the generated
	// read rules read (the import's --roleField/--subjectField).
	roleField, subjectField string
	// host is VerifyOptions.Host: sources are the host's own files.
	host string
	// goRun answers decides and projection runs from Go code (Lang "go").
	goRun *goRun
}

// verifyGo is Verify against Go code: a first pass records what every
// scenario asks, one harness run answers it, and a second pass compares.
func (v *verifier) verifyGo(mapped *Mapped, opts VerifyOptions) ([]ScenarioResult, error) {
	dir := filepath.Join(v.dir, "go")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, s := range v.doc.Slices {
		for _, sc := range s.Scenarios {
			if sc.Kind == KindAutomation {
				wanted[reactorName(s)] = true
			}
		}
	}
	packages, projections, reactors, err := goModule(dir, mapped, opts, wanted)
	if err != nil {
		return nil, err
	}
	v.host = opts.Host
	v.goRun = &goRun{collecting: true, views: map[string]*wire.View{}, packages: packages, projections: projections, reactors: reactors}
	v.goRun.in.Collections = goCollections(mapped)
	v.goRun.pii = v.carriedPII()
	for _, s := range v.doc.Slices {
		for _, sc := range s.Scenarios {
			v.run(s, sc)
		}
	}
	v.goRun.collecting = false
	v.goRun.answer(dir)
	var out []ScenarioResult
	for _, s := range v.doc.Slices {
		for _, sc := range s.Scenarios {
			out = append(out, v.run(s, sc))
		}
	}
	return out, nil
}

// collecting is the Go check's first pass, which only records.
func (v *verifier) collecting() bool { return v.goRun != nil && v.goRun.collecting }

// decide folds a command scenario's own events and decides its command,
// nothing appended: the JS dry run, or the Go harness's answer. The bool is
// "there is no decider for aggregate".
func (v *verifier) decide(id, aggregate, stream string, own []EventRef, cmd decider.Command, meta map[string]any) (*functions.DecideDryRun, string, bool) {
	if v.goRun != nil {
		return v.goRun.decide(id, aggregate, stream, v.givenEvents(aggregate, stream, own), cmd, meta)
	}
	file, ok := v.sources[aggregate+".js"]
	if !ok {
		return nil, "", true
	}
	spec, err := functions.LoadDeciderSourceWithHand(functions.NewGojaRuntime(nil), aggregate+".js", file.Source, v.handStandIns[aggregate])
	if err != nil {
		return nil, "the " + v.which() + " decider did not load: " + err.Error(), false
	}
	run, err := functions.DryRunDecideOver(spec, v.givenEvents(aggregate, stream, own), stream, cmd, meta)
	if err != nil {
		return nil, "the dry run could not be answered: " + err.Error(), false
	}
	return run, "", false
}

// givenEvents is a command scenario's own events, each on its stream.
func (v *verifier) givenEvents(aggregate, stream string, own []EventRef) []events.Event {
	out := make([]events.Event, 0, len(own))
	for i, g := range own {
		data := g.Data
		if len(data) == 0 {
			data = json.RawMessage(`{}`)
		}
		ev := events.Event{Position: int64(i + 1), ID: fmt.Sprintf("given-%d", i+1), Aggregate: aggregate,
			AggregateID: stream, Sequence: int64(i + 1), Type: v.eventType(g.EventID), Data: data, Version: 1,
			Created: "1970-01-01 00:00:00.000Z"}
		if g.Stream != "" {
			ev.AggregateID = g.Stream
		}
		if field := v.doc.Events[g.EventID].Continues; field != "" {
			ev.Metadata, _ = json.Marshal(map[string]string{events.ContinuesField: stringField(data, field)})
		}
		out = append(out, ev)
	}
	return out
}

// project folds fixture through collection's projection: the JS dry run,
// or the Go harness's answer. The problem reads after "the ... projection";
// the bool is "there is no projection for collection".
func (v *verifier) project(id, collection string, fixture []events.Event) (map[string]map[string]any, string, bool) {
	if v.goRun != nil {
		return v.goRun.project(id, collection, fixture)
	}
	file, ok := v.sources[collection+".js"]
	if !ok {
		return nil, "", true
	}
	spec, err := functions.LoadProjectionSource(functions.NewGojaRuntime(nil), nil, collection+".js", file.Source)
	if err != nil {
		return nil, "did not load: " + err.Error(), false
	}
	run, err := functions.DryRunProjectionOver(spec, fixture)
	if err != nil {
		return nil, "failed over the fixture: " + err.Error(), false
	}
	return run.Rows[collection], "", false
}

// useHost replaces the generated sources with the host's own .js files,
// and each hand stand-in with the host's hand file (none: the decider
// doesn't load, as it wouldn't live).
func (v *verifier) useHost(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("reading the host's functions: %w", err)
	}
	v.host = dir
	v.sources = map[string]scaffold.File{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".js" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		v.sources[e.Name()] = scaffold.File{Name: e.Name(), Source: string(raw)}
	}
	for agg := range v.handStandIns {
		v.handStandIns[agg] = v.sources[agg+".hand.js"].Source
	}
	return nil
}

// missing says a scenario's file isn't there: not generated, or (host mode)
// not in the host's functions.
func (v *verifier) missing(what, name string) string {
	if v.goRun != nil {
		if v.host != "" {
			return fmt.Sprintf("the host has no Go %s for %s", what, name)
		}
		return fmt.Sprintf("no Go %s was generated for %q", what, name)
	}
	if v.host != "" {
		return fmt.Sprintf("the host has no %s (%s.js)", what, name)
	}
	return fmt.Sprintf("no %s was generated for %q", what, name)
}

// which is "generated" or "host's", for load and run messages.
func (v *verifier) which() string {
	if v.goRun != nil {
		return "Go"
	}
	if v.host != "" {
		return "host's"
	}
	return "generated"
}

func (v *verifier) indexSources(mapped *Mapped) error {
	v.aggregateOf = map[string]string{}
	v.collectionOf = map[string]string{}
	v.eventAggregate = map[string]string{}
	v.readModels = map[string]scaffold.ReadModel{}
	v.handStandIns = map[string]string{}
	v.outcomes = map[string][]scaffold.Outcome{}
	for _, d := range mapped.Domains {
		if len(d.Hooks()) > 0 {
			v.handStandIns[d.Aggregate] = d.JSHandStandIn()
		}
		for _, c := range d.Commands {
			if len(c.Outcomes) > 0 {
				v.outcomes[c.Name] = c.Outcomes
			}
		}
		v.roleField, v.subjectField = d.RoleField, d.SubjectField
		files, err := d.GenerateForDryRun()
		if err != nil {
			return fmt.Errorf("generating %s for verification: %w", d.Aggregate, err)
		}
		for _, f := range files {
			v.sources[f.Name] = f
		}
		for _, c := range d.Commands {
			v.aggregateOf[c.Name] = d.Aggregate
		}
		for _, rm := range d.ReadModels {
			v.collectionOf[rm.Collection] = d.Aggregate
			v.readModels[rm.Collection] = rm
		}
		for _, t := range d.Events() {
			v.eventAggregate[t] = d.Aggregate
		}
	}
	return nil
}

// automationTarget is the stream an automation scenario's command goes to:
// the value of the slice's targetIdField on the scenario's trigger event (the
// last given event that is one of the slice's triggers). It is a problem when
// the scenario shows no trigger, the trigger has no value for the field, or
// the command carries another value for it.
func automationTarget(s Slice, sc Scenario, ref CommandRef) (string, string) {
	field := s.TargetIDField
	var trigger *EventRef
	for i := range sc.Given {
		if slices.Contains(s.TriggerEventIDs, sc.Given[i].EventID) {
			trigger = &sc.Given[i]
		}
	}
	if trigger == nil {
		return "", fmt.Sprintf("an automation scenario gives none of its trigger events (%s): "+
			"the trigger names the stream the command goes to", strings.Join(s.TriggerEventIDs, ", "))
	}
	want := stringField(trigger.Data, field)
	if want == "" {
		return "", fmt.Sprintf("the trigger event %q gives no %s: it names the stream the command goes to "+
			"(the automation's targetIdField)", trigger.EventID, field)
	}
	if got := stringField(ref.Data, field); got != want {
		return "", fmt.Sprintf("the command goes to the stream its trigger names, %s %q, but the scenario's "+
			"command carries %s %q", field, want, field, got)
	}
	return want, ""
}

func stringField(raw json.RawMessage, field string) string {
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	s, _ := data[field].(string)
	return s
}

// namedStream is the command's own stream in a scenario whose given events
// say which streams they are on (schema 6.6.0 eventRef.stream): the id the
// command carries, or else the one its own events do. ok is false when no
// given event names a stream: any id does then.
func (v *verifier) namedStream(ref CommandRef, given []EventRef) (string, bool) {
	var own []EventRef
	for _, g := range given {
		if g.Stream == "" {
			own = append(own, g)
		}
	}
	if len(own) == len(given) {
		return "", false
	}
	for _, f := range v.doc.Commands[ref.CommandID].Fields {
		if id := stringField(ref.Data, f.Name); f.IDAttribute && id != "" {
			return id, true
		}
	}
	return v.streamID(own), true
}

// streamID picks the aggregate id a scenario runs against.
//
// `idAttribute: true` names the field carrying instance identity, so when the
// fixture supplies it the scenario runs against THAT id. It matters: a
// stateView scenario queries by the same value, and a fixed placeholder id
// would make every such query miss for a reason that has nothing to do with
// the projection under test.
func (v *verifier) streamID(given []EventRef) string {
	for _, g := range given {
		ev, ok := v.doc.Events[g.EventID]
		if !ok || len(g.Data) == 0 {
			continue
		}
		var data map[string]any
		if json.Unmarshal(g.Data, &data) != nil {
			continue
		}
		for _, f := range ev.Fields {
			if !f.IDAttribute {
				continue
			}
			if val, present := data[f.Name]; present {
				if str, isStr := val.(string); isStr && str != "" {
					return str
				}
			}
		}
	}
	return scenarioStream
}

// handResult reports a scenario whose result a hand-written hook chose
// (dotnetcqrs reports the same HAND): an error scenario fails (no declared
// rule refused, and a hook can't be what an error scenario is about); a
// stateChange scenario is HAND when its expected events fit one of the
// command's declared alternatives, and fails when they fit none.
func (v *verifier) handResult(sc Scenario, cmdName, hook string, res *ScenarioResult) {
	if sc.Kind == KindError {
		res.Detail = fmt.Sprintf("expected a refusal, but no declared rule refused and the result is the hand-written %s's", hook)
		return
	}
	then, err := sc.EventsThen()
	if err != nil {
		res.Detail = err.Error()
		return
	}
	var want []string
	for _, e := range then.Events {
		want = append(want, v.eventType(e.EventID))
	}
	for _, o := range v.outcomes[cmdName] {
		if fitsOutcome(want, o) {
			res.Hand = true
			res.Detail = fmt.Sprintf("HAND: chosen by the hand-written %s; the expected events fit a declared "+
				"alternative, and a host's own hooks decide it", hook)
			return
		}
	}
	res.Detail = fmt.Sprintf("expected [%s], which fits none of the command's alternatives", strings.Join(want, ", "))
}

// fitsOutcome reports whether events are what alternative o can emit: its
// events in order, each repeated one any number of times (none included).
func fitsOutcome(events []string, o scaffold.Outcome) bool {
	i := 0
	for _, name := range o.Events {
		repeated := false
		for _, r := range o.Repeated {
			repeated = repeated || r == name
		}
		if repeated {
			for i < len(events) && events[i] == name {
				i++
			}
			continue
		}
		if i >= len(events) || events[i] != name {
			return false
		}
		i++
	}
	return i == len(events)
}

// The actor and time a command scenario runs as when it names neither.
const (
	defaultScenarioActor = "schema-import"
	defaultScenarioNow   = "scenario"
)

// commandMeta is who and when a command scenario runs as: its own
// when.actor and when.at (schema 3.10.0), or the defaults.
func commandMeta(ref CommandRef) map[string]any {
	meta := map[string]any{"now": defaultScenarioNow, "actor": defaultScenarioActor}
	if ref.Actor != "" {
		meta["actor"] = ref.Actor
	}
	if ref.At != "" {
		meta["now"] = ref.At
	}
	return meta
}

func (v *verifier) run(s Slice, sc Scenario) ScenarioResult {
	res := ScenarioResult{SliceID: s.ID, ScenarioID: sc.ID, Name: sc.Name, Kind: sc.Kind}
	switch sc.Kind {
	case KindStateChange, KindError:
		v.runCommandScenario(s, sc, &res)
	case KindStateView:
		v.runViewScenario(s, sc, &res)
	case KindAutomation:
		v.runAutomationScenario(s, sc, &res)
	default:
		res.Skipped = true
		res.Detail = "unknown scenario kind"
	}
	return res
}

// runCommandScenario covers stateChange and error: both are a command applied
// to a folded stream, differing only in what they assert about the answer.
//
// The error kind fits `mode=decide` exactly as directly as stateChange does —
// which is only true because a refusal is a VERDICT rather than an error. If
// a rejection were still a bare failure, "the decider correctly refused" and
// "the candidate is broken" would be the same result here.
func (v *verifier) runCommandScenario(s Slice, sc Scenario, res *ScenarioResult) {
	ref, err := sc.CommandRef()
	if err != nil {
		res.Detail = err.Error()
		return
	}
	cmdName := v.commandName(ref.CommandID)
	aggregate, ok := v.aggregateOf[cmdName]
	if !ok {
		res.Skipped = true
		res.Detail = fmt.Sprintf("command %q was not generated (its slice may have been skipped)", cmdName)
		return
	}
	// `given` may name events from ANOTHER aggregate: an automation
	// scenario's history is the trigger event, which lives on the stream
	// that caused the reaction, not on the one the command targets. Seeding
	// those here would make the decider fold an event it does not handle —
	// a failure about the fixture, not about the domain.
	own, foreign := v.splitGiven(aggregate, sc.Given)
	stream := v.streamID(sc.Given)
	if s.Pattern == PatternAutomation {
		// The command goes where the trigger's targetIdField says (schema
		// 5.0.0), so that is the stream the scenario runs on, and a command
		// naming any other id is the model's mistake. Without this check
		// every scenario passed with its command going to the wrong stream.
		// With forEach (6.5.0) the row names it, which an automation scenario
		// checks: here it is the command's own id.
		target, problem := stringField(ref.Data, s.TargetIDField), ""
		if s.ForEach == nil {
			target, problem = automationTarget(s, sc, ref)
		} else if target == "" {
			problem = fmt.Sprintf("the command gives no %s: it names the stream it goes to", s.TargetIDField)
		}
		if problem != "" {
			res.Detail = problem
			return
		}
		stream = target
	}
	if named, ok := v.namedStream(ref, sc.Given); ok {
		stream = named
	}
	if sc.stream != "" {
		stream = sc.stream
	}
	payload := json.RawMessage(`{}`)
	if len(ref.Data) > 0 {
		payload = ref.Data
	}
	meta := commandMeta(ref)
	actor, _ := meta["actor"].(string)
	refusal, authProblem := v.authorize(sc, ref.CommandID, stream, actor, ref.Role, payload)
	run, problem, missing := v.decide(sc.ID, aggregate, stream, own, decider.Command{Name: cmdName, Payload: payload}, meta)
	switch {
	case missing:
		res.Skipped = true
		res.Detail = v.missing("decider", aggregate)
		return
	case problem != "":
		res.Detail = problem
		return
	case authProblem != "":
		res.Detail = authProblem
		return
	case v.collecting():
		return
	}

	// the gateway refuses before the decider is asked
	if refusal != nil {
		message := refusal.Message
		if message == "" {
			message = cmdauth.NotAuthorized(cmdName, aggregate)
		}
		if sc.Kind != KindError {
			res.Detail = "the command's authorization refused it: " + message
			return
		}
		then, terr := sc.ErrorThen()
		if terr != nil {
			res.Detail = terr.Error()
			return
		}
		if message != then.Error.Message {
			res.Detail = fmt.Sprintf("the command's authorization refused it for another reason: expected %q, got %q",
				then.Error.Message, message)
			return
		}
		res.Passed = true
		res.Detail = "refused by the command's authorization: " + message
		return
	}

	if hook, ok := strings.CutPrefix(run.Message, scaffold.HandMarker); run.Rejected && ok {
		v.handResult(sc, cmdName, hook, res)
		return
	}

	if sc.Kind == KindError {
		then, terr := sc.ErrorThen()
		if terr != nil {
			res.Detail = terr.Error()
			return
		}
		if !run.Rejected {
			res.Detail = fmt.Sprintf("expected a refusal (%q) but the command was accepted and would append %d event(s)",
				then.Error.Message, len(run.Produced))
			return
		}
		// An error scenario passes only on ITS refusal (T2): any refusal used
		// to pass, so a rule the model declares and the code lacks was
		// reported as working whenever some other rule refused first.
		if run.Message != then.Error.Message {
			res.Detail = fmt.Sprintf("refused for another reason: expected %q, got %q", then.Error.Message, run.Message)
			return
		}
		res.Passed = true
		res.Detail = "refused: " + run.Message
		return
	}

	if run.Rejected {
		res.Detail = "the decider refused the command: " + run.Message
		return
	}
	res.Produced = make([]events.Event, 0, len(run.Produced))
	for i, p := range run.Produced {
		seq := int64(len(own) + i + 1)
		res.Produced = append(res.Produced, events.Event{Position: seq, ID: fmt.Sprintf("%s-%d", sc.ID, i+1),
			Aggregate: aggregate, AggregateID: stream, Sequence: seq, Type: p.Type, Data: p.Data, Version: 1})
	}
	then, terr := sc.EventsThen()
	if terr != nil {
		res.Detail = terr.Error()
		return
	}
	var want []string
	for _, e := range then.Events {
		want = append(want, v.eventType(e.EventID))
	}
	var got []string
	for _, e := range run.Produced {
		got = append(got, e.Type)
	}
	if strings.Join(want, ",") != strings.Join(got, ",") {
		res.Detail = fmt.Sprintf("expected [%s], got [%s]", strings.Join(want, ", "), strings.Join(got, ", "))
		return
	}
	// The event types, then the example data: each field a scenario's event
	// names must equal what the generated code wrote, a field named null must
	// be unset (left out, or null), and a field it does not name is not
	// compared. A scenario whose data the code does not write fails: the
	// model says something the system would not do (before v0.38.0 this was
	// only a note, so a model missing a copy still passed).
	res.Passed = true
	res.Detail = fmt.Sprintf("would append %s", strings.Join(got, ", "))
	if len(got) == 0 {
		// an empty then (schema 6.2.0): accepted, and nothing recorded
		res.Detail = "accepted, nothing recorded"
	}
	// a given event of another aggregate is an automation's trigger: said,
	// but it is not a difference in the example data
	if len(foreign) > 0 {
		types := make([]string, 0, len(foreign))
		for _, g := range foreign {
			types = append(types, v.eventType(g.EventID))
		}
		res.Detail += fmt.Sprintf(" (given %s, of another aggregate, as the trigger rather than this stream's history)",
			strings.Join(types, ", "))
	}
	var notes []string
	for i, e := range then.Events {
		if diff := saidDiff(e.Data, e.Unset, run.Produced[i].Data); diff != "" {
			notes = append(notes, fmt.Sprintf("%s payload %s", got[i], diff))
		}
	}
	if len(notes) > 0 {
		res.Passed = false
		res.Detail += " — but the example data differs: " + strings.Join(notes, "; ") +
			". The generated decider fills the fields the EVENT declares from the command payload's fields " +
			"of the same name and from its outcome's set (a literal, or a copy of a state or command field, schema 6.4.0); " +
			"anything else is a rule to write."
	}
}

// react is what an automation's reactor sends for the last event of fixture:
// the JS dry run, or the Go harness's answer. The bool is "there is no such
// reactor".
func (v *verifier) react(id, name string, fixture []events.Event) ([]functions.DispatchPreview, string, bool) {
	if v.goRun != nil {
		return v.goRun.react(id, name, fixture)
	}
	file, ok := v.sources[name+".js"]
	if !ok {
		return nil, "", true
	}
	spec, err := functions.LoadReactorSource(functions.NewGojaRuntime(nil), name, file.Source)
	if err != nil {
		return nil, "the " + v.which() + " reactor did not load: " + err.Error(), false
	}
	run, err := functions.DryRunReactorOver(spec, fixture)
	if err != nil {
		return nil, err.Error(), false
	}
	return run.Dispatches, "", false
}

// runAutomationScenario checks what an automation sends (schema 6.5.0): the
// reactor runs over the last given event, the ones before it being the
// history its rows are made of, and every command it sends must be one the
// scenario lists, and the other way round, in any order.
func (v *verifier) runAutomationScenario(s Slice, sc Scenario, res *ScenarioResult) {
	then, err := sc.CommandsThen()
	if err != nil {
		res.Detail = err.Error()
		return
	}
	idField := ""
	if s.ForEach != nil {
		idField = idAttributeField(v.doc.ReadModels[s.ForEach.ReadModelID])
	}
	sent, problem, missing := v.react(sc.ID, reactorName(s), v.buildFixture(sc.Given, idField, scenarioStream))
	switch {
	case missing:
		res.Skipped = true
		res.Detail = v.missing("reactor", reactorName(s))
		return
	case problem != "":
		res.Detail = problem
		return
	case v.collecting():
		return
	}
	left := slices.Clone(sent)
	var unsent []string
	for _, want := range then.Commands {
		name := v.commandName(want.CommandID)
		at := slices.IndexFunc(left, func(d functions.DispatchPreview) bool {
			id := stringField(want.Data, s.TargetIDField)
			return d.Command == name && d.Aggregate == v.aggregateOf[name] && (id == "" || id == d.ID) &&
				saidDiff(want.Data, want.Unset, d.Payload) == ""
		})
		if at < 0 {
			unsent = append(unsent, strings.TrimSpace(name+" "+string(want.Data)+unsetWords(want.Unset)))
			continue
		}
		left = slices.Delete(left, at, at+1)
	}
	if len(unsent) == 0 && len(left) == 0 {
		res.Passed = true
		res.Detail = fmt.Sprintf("would send %d command(s)", len(then.Commands))
		return
	}
	var problems []string
	if len(unsent) > 0 {
		problems = append(problems, "not sent: "+strings.Join(unsent, "; "))
	}
	for _, d := range left {
		problems = append(problems, fmt.Sprintf("sent but not expected: %s to %q %s", d.Command, d.ID, d.Payload))
	}
	res.Detail = strings.Join(problems, "; ")
}

// authorize runs a command scenario's declared authorization before its
// decider, as the gateway does (cmdauth), over read models built from the
// scenario's given events.
//
// A scenario naming its actor's role (schema 4.1.0 when.role) runs every
// declaration with it: the role declarations must admit it, and a bypass
// role skips its own declaration. Without one, like a view scenario naming
// no caller, it runs as a caller holding the command's required roles and
// none of its bypass roles, so the checks that can refuse are the ones about
// who the actor is: ownership through a read model, and scope. The problem
// is a read model that could not be built.
func (v *verifier) authorize(sc Scenario, commandID, stream, actor, role string, payload []byte) (*cmdauth.Refusal, string) {
	policy, declared, err := CommandPolicy(v.doc, commandID)
	if err != nil {
		return nil, err.Error()
	}
	if !declared {
		return nil, ""
	}
	rows := func(collection string) (map[string]map[string]any, error) {
		rm := v.readModelOf(collection)
		got, problem, missing := v.project(sc.ID, collection, v.buildFixture(sc.Given, idAttributeField(rm), stream))
		switch {
		case missing:
			return nil, errors.New(v.missing("projection", collection))
		case problem != "":
			return nil, fmt.Errorf("the %s projection %s", v.which(), problem)
		}
		return got, nil
	}
	if v.collecting() {
		// the Go check's first pass answers nothing, so a hop that finds no
		// row would never ask for the next: ask for every one now
		for _, collection := range policyCollections(policy) {
			if _, err := rows(collection); err != nil {
				return nil, ""
			}
		}
		return nil, ""
	}
	find := func(collection string, match ...cmdauth.Match) (cmdauth.Row, error) {
		got, err := rows(collection)
		if err != nil {
			return nil, err
		}
		return firstMatch(got, match), nil
	}
	var refusal *cmdauth.Refusal
	if role != "" {
		refusal, err = cmdauth.Evaluate(policy, role, actor, stream, payload, find)
	} else {
		refusal, err = cmdauth.CheckState(policy, "", actor, stream, find)
	}
	if err != nil {
		return nil, "the command's authorization could not be checked: " + err.Error()
	}
	return refusal, ""
}

// policyCollections is every read model a policy's checks read.
func policyCollections(p cmdauth.Policy) []string {
	var out []string
	if p.Ownership != nil {
		out = append(out, p.Ownership.Collection)
	}
	if p.Scope != nil {
		out = append(out, p.Scope.ResolveCollection, p.Scope.MemberOfCollection)
	}
	return out
}

// readModelOf is the read model a generated collection is named for.
func (v *verifier) readModelOf(collection string) ReadModel {
	for id, rm := range v.doc.ReadModels {
		if scaffold.SanitizeName(ReadModelCollectionName(rm.Name, id)) == collection {
			return rm
		}
	}
	return ReadModel{}
}

// projectedRow is a projected row as a cmdauth.Row.
type projectedRow map[string]any

func (r projectedRow) GetString(field string) string {
	switch val := r[scaffold.SanitizeName(field)].(type) {
	case nil:
		return ""
	case string:
		return val
	default:
		return fmt.Sprint(val)
	}
}

// firstMatch is the first row, in key order, holding every match; nil when
// none does.
func firstMatch(rows map[string]map[string]any, match []cmdauth.Match) cmdauth.Row {
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		row := projectedRow(rows[k])
		ok := true
		for _, m := range match {
			ok = ok && row.GetString(m.Field) == m.Value
		}
		if ok {
			return row
		}
	}
	return nil
}

// runViewScenario covers stateView: fold the fixture through the generated
// projection, then ask the resulting rows what the query asks.
//
// This is the two-step decided for stateView rather than a server-side
// `mode=view`: the projection run is isolated from live collections, and the
// query semantics live here, in the tool that knows what a scenario is.
func (v *verifier) runViewScenario(s Slice, sc Scenario, res *ScenarioResult) {
	q, err := sc.ReadModelQuery()
	if err != nil {
		res.Detail = err.Error()
		return
	}
	ref := nowFunc()
	if q.AsOf != nil {
		ref, err = parseFilterDateString(*q.AsOf)
		if err != nil {
			res.Detail = fmt.Sprintf("asOf %q: %v", *q.AsOf, err)
			return
		}
	}
	rm, ok := v.doc.ReadModels[q.ReadModelID]
	if !ok {
		res.Detail = fmt.Sprintf("read model %q does not exist", q.ReadModelID)
		return
	}
	collection := scaffold.SanitizeName(ReadModelCollectionName(rm.Name, q.ReadModelID))
	if rm.Projection == ProjectionHand && v.host == "" {
		// schema 3.17.0: the rows are the host's own projection's to build,
		// which only a host check can run
		res.Hand = true
		res.Detail = fmt.Sprintf("%q is built by a hand-written projection; only a host check can run it", collection)
		return
	}
	// Each given event needs its OWN row key for THIS projection, not one key
	// shared by the whole scenario (the earlier design): an unscoped
	// "supervisor sees every flagged ticket" scenario deliberately seeds two
	// DIFFERENT tickets and expects two DIFFERENT rows out, which one shared
	// synthesized id can never produce (every given event would collapse onto
	// the same row). See rowKey's doc comment for the resolution rule.
	sharedDefault := v.streamID(sc.Given)
	fixture := v.buildFixture(sc.Given, idAttributeField(rm), sharedDefault)
	rows, problem, missing := v.project(sc.ID, collection, fixture)
	switch {
	case missing:
		res.Skipped = true
		res.Detail = v.missing("projection", collection)
		return
	case problem != "":
		res.Detail = "the " + v.which() + " projection " + problem
		return
	}
	then, terr := sc.ResultThen()
	if terr != nil {
		res.Detail = terr.Error()
		return
	}

	// who reads: a named caller sees what the generated rule lets them
	if q.Caller != nil {
		visible, detail := v.visibleTo(*q.Caller, collection, rows, sc.Given, sharedDefault, sc.ID)
		if detail != "" {
			res.Detail = detail
			return
		}
		rows = visible
	}
	rows, queryParams := bindCaller(rm, rows, q.QueryParams, q.Caller)
	scopedRows, remainingParams, scopeErr := v.filterByScopes(rm, rows, queryParams, sc.Given, sharedDefault, sc.ID)
	if scopeErr != "" {
		res.Detail = scopeErr
		return
	}
	if v.collecting() {
		return
	}
	filteredRows, remainingParams, filterErr := filterByFilters(rm, scopedRows, remainingParams, ref)
	if filterErr != "" {
		res.Detail = filterErr
		return
	}
	matches := selectRows(filteredRows, remainingParams)

	// Two `then.result` shapes are supported. A single-property object whose
	// value is a JSON array (e.g. `{"entries": [...]}`) is a NAMED-LIST
	// result: the query may return any number of rows, and each element of
	// the array must match exactly one of them, with none left over on either
	// side -- this is the shape every real scenario in practice uses (a view
	// is a list of rows, even when there's only one). Anything else is a flat
	// single-row result (the original, pre-Finding-3 shape, still used by
	// this package's own order-fulfillment.json regression test): the query
	// must match EXACTLY one row, compared directly.
	if expectedRows, isList := tryUnwrapExpectedList(then.Result); isList {
		if diff := listDiff(expectedRows, matches); diff != "" {
			res.Detail = "result: " + diff
			return
		}
		res.Passed = true
		res.Detail = fmt.Sprintf("the projected rows match (%d)", len(matches))
		return
	}

	if len(matches) != 1 {
		if len(matches) == 0 {
			res.Detail = fmt.Sprintf("no row matched the query; the projection produced %d row(s)", len(rows))
		} else {
			res.Detail = fmt.Sprintf("the query is ambiguous: %d rows matched", len(matches))
		}
		return
	}
	encoded, _ := json.Marshal(matches[0])
	if diff := rowDiff(then.Result, encoded); diff != "" {
		res.Detail = "result: " + diff
		return
	}
	res.Passed = true
	res.Detail = "the projected row matches"
}

// idAttributeField returns the field a read model itself declares
// `idAttribute: true` on — its own key/id column, as opposed to streamID's
// EVENT-level idAttribute (only present on an aggregate's own creation
// event).
func idAttributeField(rm ReadModel) string {
	for _, f := range rm.Fields {
		if f.IDAttribute {
			return f.Name
		}
	}
	return ""
}

// givenStream is a given event's own stream: the value in its data of its
// aggregate's id field (the field an event of that aggregate, or one of its
// commands, marks idAttribute). A projection keyed by stream is then checked
// against the streams its events really have, so a read model that needs a
// rowKeyField and lacks one fails. Before v0.38.0 an event's stream was the
// read model's own key, which made stream and row key always equal and hid
// that. Where the model names no id field, or the data does not carry it,
// the read model's key stands in, as before (rowKey).
func (v *verifier) givenStream(eventID string, data json.RawMessage, idField, fallback string) string {
	if f := v.aggregateIDField(eventID); f != "" {
		if s := rowKey(f, data, ""); s != "" {
			return s
		}
	}
	return rowKey(idField, data, fallback)
}

// aggregateIDField is the field naming an event's stream: the event's own
// idAttribute field, else one an event or a command of the same aggregate
// marks (an aggregate's later events often leave the mark off).
func (v *verifier) aggregateIDField(eventID string) string {
	ev, ok := v.doc.Events[eventID]
	if !ok {
		return ""
	}
	for _, f := range ev.Fields {
		if f.IDAttribute {
			return f.Name
		}
	}
	if ev.Aggregate == "" {
		return ""
	}
	ids := make([]string, 0, len(v.doc.Events))
	for id := range v.doc.Events {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if e := v.doc.Events[id]; e.Aggregate == ev.Aggregate {
			for _, f := range e.Fields {
				if f.IDAttribute {
					return f.Name
				}
			}
		}
	}
	cmds := make([]string, 0, len(v.doc.Commands))
	for id := range v.doc.Commands {
		cmds = append(cmds, id)
	}
	sort.Strings(cmds)
	for _, id := range cmds {
		if c := v.doc.Commands[id]; c.Aggregate == ev.Aggregate {
			for _, f := range c.Fields {
				if f.IDAttribute {
					return f.Name
				}
			}
		}
	}
	return ""
}

// rowKey resolves one given event's row key for one target projection: if
// the event's own payload names that read model's own id field, use that
// value (lets two given events about two different entities land on two
// different rows); otherwise fall back to the scenario-wide default (keeps
// every given event on the SAME row when the scenario doesn't distinguish
// them — the common case, and the pre-Finding-3 behaviour every existing
// flat-result scenario already relies on).
func rowKey(idField string, data json.RawMessage, fallback string) string {
	if idField == "" || len(data) == 0 {
		return fallback
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return fallback
	}
	if val, ok := m[idField]; ok {
		if str, isStr := val.(string); isStr && str != "" {
			return str
		}
	}
	return fallback
}

// buildFixture folds a scenario's given events into event fixtures for ONE
// target projection, each event on its own stream (see givenStream) rather
// than one id shared by the whole scenario.
func (v *verifier) buildFixture(given []EventRef, idField, fallback string) []events.Event {
	fixture := make([]events.Event, 0, len(given))
	for i, g := range given {
		data := g.Data
		if len(data) == 0 {
			data = json.RawMessage(`{}`)
		}
		fixture = append(fixture, events.Event{
			Position: int64(i + 1), ID: fmt.Sprintf("scenario-%d", i+1),
			Aggregate: v.doc.Events[g.EventID].Aggregate, AggregateID: v.givenStream(g.EventID, data, idField, fallback),
			Sequence: int64(i + 1), Type: v.eventType(g.EventID), Data: data,
			Created: "1970-01-01 00:00:00.000Z",
		})
	}
	return fixture
}

// filterByScopes applies a read model's declared `scopes` (schema 2.2.0)
// to a stateView scenario's rows: a scoped query param resolves
// through another read model's own row (a semi-join) rather than matching a
// plain column, so it must be handled BEFORE selectRow's plain field-match
// runs — a param scopes declares has no matching column on this read model
// at all (e.g. `leadAgentId` on `escalated-tickets`), so leaving it in the
// remaining params would make selectRow fail to find it and reject every
// row.
//
// The via read model is folded over the SAME given events as the target,
// through its own buildFixture call (so it gets its OWN row keys, per its
// own idAttribute field — see rowKey), and its rows carry whatever
// `matchParamTo`/`selectField` values the fixture's events gave them. This
// mirrors the real semi-join (`WHERE filterLocalField IN (SELECT selectField
// FROM via WHERE matchParamTo = :param)`) at verify-scenario grain: one via
// row set, checked against one candidate target row set.
func (v *verifier) filterByScopes(rm ReadModel, rows map[string]map[string]any, queryParams json.RawMessage, given []EventRef, sharedDefault, scenarioID string) (map[string]map[string]any, json.RawMessage, string) {
	if len(rm.Scopes) == 0 || len(queryParams) == 0 {
		return rows, queryParams, ""
	}
	var params map[string]any
	if err := json.Unmarshal(queryParams, &params); err != nil {
		return rows, queryParams, ""
	}
	remaining := map[string]any{}
	for k, val := range params {
		remaining[k] = val
	}

	filtered := rows
	for _, scope := range rm.Scopes {
		paramVal, present := params[scope.Param]
		if !present {
			continue
		}
		delete(remaining, scope.Param)

		via, ok := v.doc.ReadModels[scope.Via.ReadModelID]
		if !ok {
			return nil, nil, fmt.Sprintf("scope %q names via read model %q, which does not exist",
				scope.Param, scope.Via.ReadModelID)
		}
		viaCollection := scaffold.SanitizeName(ReadModelCollectionName(via.Name, scope.Via.ReadModelID))
		viaRows, problem, missing := v.project(scenarioID, viaCollection, v.buildFixture(given, idAttributeField(via), sharedDefault))
		switch {
		case missing:
			return nil, nil, fmt.Sprintf("scope %q's via read model %q was not generated", scope.Param, viaCollection)
		case problem != "":
			return nil, nil, "the scope's via projection " + problem
		}

		matchTo := scaffold.SanitizeName(scope.Via.MatchParamTo)
		selectField := scaffold.SanitizeName(scope.Via.SelectField)
		var allowed []any
		for _, viaRow := range viaRows {
			if jsonEq(viaRow[matchTo], paramVal) {
				allowed = append(allowed, viaRow[selectField])
			}
		}

		localField := scaffold.SanitizeName(scope.Via.FilterLocalField)
		next := map[string]map[string]any{}
		for key, row := range filtered {
			for _, av := range allowed {
				if jsonEq(row[localField], av) {
					next[key] = row
					break
				}
			}
		}
		filtered = next
	}

	encoded, _ := json.Marshal(remaining)
	return filtered, encoded, ""
}

// filterByFilters applies a read model's declared `filters` (schema 2.4.0,
// the dateRange filter) to a stateView scenario's rows, mirroring
// filterByScopes' shape: a declared filter param has no matching column on
// this read model (its param name, e.g. `dateRange`, is not itself a field —
// the range applies to a DIFFERENT field, named by filt.Field), so it must
// be resolved and removed from queryParams BEFORE selectRows' plain
// field-equality match runs, exactly like a scope param.
//
// This is the direct Go-side fix for the gap Findings 1-3 confirmed in both
// the .NET harness and this one: a queryParams value that is a JSON object
// (a dateRange param's own {"kind": ...} shape) was previously deleted by
// selectRows rather than turned into a predicate, because there was no
// column or declared filter for it to become one against. A read model that
// declares the param in Filters now gets a real range predicate instead.
//
// ref is what a dateRangePreset resolves "today" against — nowFunc() by
// default, or a scenario's own readModelQuery.asOf when it declares one
// (schema 2.6.0), resolved by the caller (runViewScenario) before this is
// called. Passed explicitly rather than read from nowFunc() here, so this
// function has no live-clock dependency of its own to reason about.
// applyMatch is a match filter's meaning, applied to plain rows: both sides
// normalized by the filter's rule, then exact, prefix or contains. The same
// result search.db gives, without an index (a dry run holds every value in
// the clear).
func applyMatch(filt ReadModelFilter, rows map[string]map[string]any, term string) (map[string]map[string]any, error) {
	want, err := match.Normalize(filt.Normalize, term)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for k, row := range rows {
		v, _ := row[filt.Field].(string)
		got, err := match.Normalize(filt.Normalize, v)
		if err != nil {
			return nil, err
		}
		keep := false
		switch filt.Mode {
		case MatchModeExact:
			keep = got == want
		case MatchModePrefix:
			keep = strings.HasPrefix(got, want)
		case MatchModeContains:
			keep = strings.Contains(got, want)
		}
		if keep {
			out[k] = row
		}
	}
	return out, nil
}

func filterByFilters(rm ReadModel, rows map[string]map[string]any, queryParams json.RawMessage, ref time.Time) (map[string]map[string]any, json.RawMessage, string) {
	if len(rm.Filters) == 0 || len(queryParams) == 0 {
		return rows, queryParams, ""
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(queryParams, &params); err != nil {
		return rows, queryParams, ""
	}
	remaining := map[string]json.RawMessage{}
	for k, v := range params {
		remaining[k] = v
	}

	filtered := rows
	for _, filt := range rm.Filters {
		raw, present := params[filt.Param]
		if !present {
			continue
		}
		delete(remaining, filt.Param)

		if filt.Kind == FilterMatch {
			var term string
			if err := json.Unmarshal(raw, &term); err != nil {
				return nil, nil, fmt.Sprintf("match filter %q's queryParams value must be a string, got %s", filt.Param, raw)
			}
			kept, err := applyMatch(filt, filtered, term)
			if err != nil {
				return nil, nil, fmt.Sprintf("match filter %q: %v", filt.Param, err)
			}
			filtered = kept
			continue
		}
		if filt.Kind != FilterDateRange {
			return nil, nil, fmt.Sprintf("filter %q has kind %q, which this verifier does not know how to apply",
				filt.Param, filt.Kind)
		}
		var val map[string]any
		if err := json.Unmarshal(raw, &val); err != nil {
			return nil, nil, fmt.Sprintf(
				"filter %q's queryParams value must be an object like {\"kind\": \"last7Days\"}, got %s", filt.Param, raw)
		}
		preset, _ := val["kind"].(string)
		allowed := false
		for _, p := range filt.Presets {
			if p == preset {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, nil, fmt.Sprintf("filter %q: preset %q is not one of this filter's declared presets %v",
				filt.Param, preset, filt.Presets)
		}
		from, to, err := resolveDateRangeFilter(preset, val, ref)
		if err != nil {
			return nil, nil, fmt.Sprintf("filter %q: %v", filt.Param, err)
		}

		next := map[string]map[string]any{}
		for key, row := range filtered {
			t, ok := parseFilterDate(row[filt.Field])
			if ok && !t.Before(from) && !t.After(to) {
				next[key] = row
			}
		}
		filtered = next
	}

	encoded, err := json.Marshal(remaining)
	if err != nil {
		return nil, nil, "encoding the remaining query params: " + err.Error()
	}
	return filtered, encoded, ""
}

// resolveDateRangeFilter resolves a dateRange filter's runtime queryParams
// value to concrete, inclusive [from, to] bounds in UTC.
//
// last7Days and lastCalendarMonth are computed relative to ref (nowFunc()
// at call time, a fixed instant in tests); custom uses the caller-supplied
// from/to literally. This is the documented (not schema-enforced) runtime
// convention Stage 1 recorded: {"kind": "last7Days"} or
// {"kind": "custom", "from": "2026-08-01", "to": "2026-08-31"}.
func resolveDateRangeFilter(preset string, val map[string]any, ref time.Time) (from, to time.Time, err error) {
	ref = ref.UTC()
	switch preset {
	case DateRangePresetLast7Days:
		to = startOfDay(ref)
		from = to.AddDate(0, 0, -6)
	case DateRangePresetLastCalendarMonth:
		firstOfThisMonth := time.Date(ref.Year(), ref.Month(), 1, 0, 0, 0, 0, time.UTC)
		lastMonthEnd := firstOfThisMonth.AddDate(0, 0, -1)
		from = time.Date(lastMonthEnd.Year(), lastMonthEnd.Month(), 1, 0, 0, 0, 0, time.UTC)
		to = startOfDay(lastMonthEnd)
	case DateRangePresetCustom:
		fromStr, _ := val["from"].(string)
		toStr, _ := val["to"].(string)
		if fromStr == "" || toStr == "" {
			return time.Time{}, time.Time{}, fmt.Errorf("a custom dateRange needs both \"from\" and \"to\"")
		}
		from, err = parseFilterDateString(fromStr)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("\"from\" %q: %w", fromStr, err)
		}
		to, err = parseFilterDateString(toStr)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("\"to\" %q: %w", toStr, err)
		}
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("unsupported dateRange preset %q", preset)
	}
	return from, to, nil
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// dateFilterLayouts are the formats a fixture's date field or a custom
// bound may use. "2006-01-02" is what every real scenario in this repo's
// own testdata uses; RFC3339 is accepted too since a real PocketBase "date"
// column round-trips through that format.
var dateFilterLayouts = []string{"2006-01-02", time.RFC3339, "2006-01-02 15:04:05.000Z"}

func parseFilterDateString(s string) (time.Time, error) {
	for _, layout := range dateFilterLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("not a recognized date (want YYYY-MM-DD or RFC3339)")
}

// parseFilterDate reads a row's field value as a date. A row whose value
// isn't a string, or doesn't parse, is excluded rather than guessed at —
// same "no vacuous pass" posture the rest of this verifier takes.
func parseFilterDate(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok || s == "" {
		return time.Time{}, false
	}
	t, err := parseFilterDateString(s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// splitGiven separates a scenario's history into the events this aggregate
// handles and those belonging elsewhere.
func (v *verifier) splitGiven(aggregate string, given []EventRef) (own, foreign []EventRef) {
	for _, g := range given {
		if owner, ok := v.eventAggregate[v.eventType(g.EventID)]; ok && owner != aggregate {
			foreign = append(foreign, g)
			continue
		}
		own = append(own, g)
	}
	return own, foreign
}

func (v *verifier) eventType(id string) string {
	ev, ok := v.doc.Events[id]
	if !ok {
		return TypeName("", id)
	}
	return TypeName(ev.Name, id)
}

func (v *verifier) commandName(id string) string {
	c, ok := v.doc.Commands[id]
	if !ok {
		return TypeName("", id)
	}
	return TypeName(c.Name, id)
}

// selectRows finds every row a query names.
//
// queryParams is a free-form object in the schema, so it is treated as a
// field match: every row whose fields equal every (filterable) parameter.
// With no params, every row is returned. By the time this runs, a scope
// param (filterByScopes) or a declared dateRange filter param
// (filterByFilters) has already been resolved and removed from params by
// the caller. A queryParam whose value is STILL a JSON object or array here
// names filtering logic no read model declared — there's no column and no
// Filters/Scopes entry it could match — so it's skipped rather than forced
// through a string/number comparison that could only ever fail; the ROW
// CONTENT comparison the caller does afterwards still reports the real gap
// the scenario is describing.
func selectRows(rows map[string]map[string]any, params json.RawMessage) []map[string]any {
	var want map[string]any
	if len(params) > 0 {
		_ = json.Unmarshal(params, &want)
	}
	for k, v := range want {
		switch v.(type) {
		case map[string]any, []any:
			delete(want, k)
		}
	}
	var found []map[string]any
	for _, row := range rows {
		ok := true
		for k, v := range want {
			if !jsonEq(row[scaffold.SanitizeName(k)], v) {
				ok = false
				break
			}
		}
		if ok {
			found = append(found, row)
		}
	}
	return found
}

// tryUnwrapExpectedList detects the named-list `then.result` shape: an
// object with exactly one property whose value is a JSON array. Every real
// scenario in the model uses this shape (a view is a list of rows); this
// package's own flat-object regression test (order-fulfillment.json) predates
// it and must keep working unchanged, which is why this is a narrow
// structural check rather than a required convention.
func tryUnwrapExpectedList(want json.RawMessage) ([]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(want, &obj); err != nil || len(obj) != 1 {
		return nil, false
	}
	for _, raw := range obj {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, false
		}
		return arr, true
	}
	return nil, false
}

// listDiff is a multiset comparison for a named-list result: every expected
// row must subset-match a distinct actual row (order-independent), and no
// actual row may be left over — an extra row would mean an unscoped/scoped
// query returned something the scenario didn't ask for, which is as real a
// bug as a missing one.
func listDiff(expectedRows []json.RawMessage, actualRows []map[string]any) string {
	unmatched := append([]map[string]any(nil), actualRows...)
	var problems []string
	for _, want := range expectedRows {
		idx := -1
		for i, a := range unmatched {
			encoded, _ := json.Marshal(a)
			if rowDiff(want, encoded) == "" {
				idx = i
				break
			}
		}
		if idx < 0 {
			problems = append(problems, fmt.Sprintf("no row matched %s", string(want)))
			continue
		}
		unmatched = append(unmatched[:idx], unmatched[idx+1:]...)
	}
	if len(unmatched) > 0 {
		problems = append(problems, fmt.Sprintf("%d extra row(s) not expected by any element of the result list", len(unmatched)))
	}
	return strings.Join(problems, "; ")
}

// subsetDiff reports how `actual` fails to contain every field of `want`,
// or "" when it does.
//
// A subset comparison, not equality: a scenario states the fields it cares
// about, and the generated code legitimately carries more (an aggregate id
// the document never mentions, say). Requiring equality would fail every
// scenario for a reason that is not about the domain.
func subsetDiff(want, actual json.RawMessage) string {
	return objectDiff(want, actual, false)
}

// saidDiff compares what a then says of an event or a command, its data and
// (schema 6.10.0) how each field it names has no value, with what was produced.
func saidDiff(want json.RawMessage, unset map[string]string, actual json.RawMessage) string {
	var diffs []string
	if len(want) > 0 {
		if d := subsetDiff(want, actual); d != "" {
			diffs = append(diffs, d)
		}
	}
	if len(unset) == 0 {
		return strings.Join(diffs, "; ")
	}
	var a map[string]any
	if err := json.Unmarshal(actual, &a); err != nil {
		return "produced value is not an object"
	}
	for _, k := range sortedKeys(unset) {
		got, present := a[scaffold.SanitizeName(k)]
		is := UnsetLeftOut
		if present {
			is = UnsetCleared
		}
		switch {
		case got != nil:
			diffs = append(diffs, fmt.Sprintf("%s = %v, expected %s", k, got, unset[k]))
		case is != unset[k]:
			diffs = append(diffs, fmt.Sprintf("%s is %s, expected %s", k, is, unset[k]))
		}
	}
	return strings.Join(diffs, "; ")
}

func unsetWords(unset map[string]string) string {
	out := ""
	for _, k := range sortedKeys(unset) {
		out += fmt.Sprintf(" (%s %s)", k, unset[k])
	}
	return out
}

// rowDiff is subsetDiff for a read model's row, read as PocketBase serves
// it: a bool column no event has set reads false, and a date column's
// "2026-09-15 00:00:00.000Z" is the model's "2026-09-15" (midnight) or the
// same instant in RFC 3339 (dotnetcqrs's harness compares both alike).
// Event payloads stay strict.
func rowDiff(want, actual json.RawMessage) string {
	return objectDiff(want, actual, true)
}

func objectDiff(want, actual json.RawMessage, row bool) string {
	var w, a map[string]any
	if err := json.Unmarshal(want, &w); err != nil {
		return "expected value is not an object"
	}
	if err := json.Unmarshal(actual, &a); err != nil {
		return "produced value is not an object"
	}
	keys := make([]string, 0, len(w))
	for k := range w {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var diffs []string
	for _, k := range keys {
		got, present := a[scaffold.SanitizeName(k)]
		if row && (got == nil && w[k] == false || sameInstant(w[k], got)) {
			continue
		}
		if w[k] == nil {
			// named null: the field must be unset, left out or null
			if present && got != nil {
				diffs = append(diffs, fmt.Sprintf("%s = %v, expected unset", k, got))
			}
			continue
		}
		if !present {
			diffs = append(diffs, fmt.Sprintf("%s missing", k))
			continue
		}
		if !jsonEq(got, w[k]) {
			diffs = append(diffs, fmt.Sprintf("%s = %v, expected %v", k, got, w[k]))
		}
	}
	return strings.Join(diffs, "; ")
}

// sameInstant reports whether want, a date or date-time, is the instant
// PocketBase's date field got holds.
func sameInstant(want, got any) bool {
	ws, ok := want.(string)
	gs, ok2 := got.(string)
	if !ok || !ok2 {
		return false
	}
	g, err := time.Parse("2006-01-02 15:04:05.000Z", gs)
	if err != nil {
		return false
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339Nano} {
		if w, err := time.Parse(layout, ws); err == nil {
			return w.Equal(g)
		}
	}
	return false
}

func jsonEq(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}
