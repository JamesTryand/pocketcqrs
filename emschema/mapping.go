package emschema

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jamestryand/pocketcqrs/scaffold"
)

// Options carry the decisions an operator makes on a document's behalf.
type Options struct {
	// AggregateOverrides maps a schema element id to an aggregate name, and
	// is consulted ONLY where the document itself gives no tag.
	//
	// The `aggregate` field is optional in the schema and the worked example
	// deliberately leaves boundary elements untagged ("a boundary
	// notification isn't targeting a domain aggregate at all"). But this
	// project's write side is aggregate-organised throughout, and an
	// automation's resultEventIds ARE real log events, so something must own
	// that stream. Rather than guess — deriving from swimlaneId would
	// silently merge unrelated stream families into one, invisibly, until
	// the log is already wrong — the operator states the intent here.
	AggregateOverrides map[string]string

	// RoleField and SubjectField name the auth-record fields the generated
	// read rules read a caller's role and data-subject id from ("" = "role"
	// and the record id); match the server's --cqrsRoleField and
	// --cqrsSubjectField.
	RoleField, SubjectField string
}

// Mapped is a document translated into this project's terms.
type Mapped struct {
	// Domains is one entry per aggregate, in stable name order.
	Domains []scaffold.Domain
	// DomainDocs is markdown per aggregate, carrying the methodology prose
	// that has no home in code.
	DomainDocs map[string]string
	Report     *Report
}

// Map translates a document into scaffold Domains.
//
// The importer's job is `document -> scaffold.Domain`, NOT
// `document -> JavaScript`: Generate() stays the only place that emits
// source, so the wizard and this importer cannot grow separate opinions
// about what a decider looks like.
func Map(doc *Document, opts Options) (*Mapped, error) {
	rep := Lint(doc)
	if err := rep.Err(); err != nil {
		return &Mapped{Report: rep}, err
	}

	m := &mapper{doc: doc, opts: opts, rep: rep, byAggregate: map[string]*scaffold.Domain{}}
	m.mapSlices()
	m.mapReadModels()
	m.mapForEachRows()
	m.warnRowsUnderAnothersID()
	m.warnAutomationOnlyStarts()
	m.warnRefusedBeforeItsWords()
	if err := rep.Err(); err != nil {
		return &Mapped{Report: rep}, err
	}

	out := &Mapped{Report: rep, DomainDocs: map[string]string{}}
	names := make([]string, 0, len(m.byAggregate))
	for name := range m.byAggregate {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		d := *m.byAggregate[name]
		d.RoleField, d.SubjectField = opts.RoleField, opts.SubjectField
		// schema 3.8.0: a read model declaring no access rule is read by
		// every signed-in caller
		d.SignedInByDefault = true
		if err := d.Validate(); err != nil {
			rep.errorf("aggregate %q: %v", name, err)
			continue
		}
		// the generator's own view of what is unfinished joins the report,
		// so an operator sees one list rather than two
		rep.Warnings = append(rep.Warnings, d.Warnings()...)
		out.Domains = append(out.Domains, d)
		out.DomainDocs[name] = m.domainDoc(name, d)
	}
	return out, rep.Err()
}

type mapper struct {
	doc         *Document
	opts        Options
	rep         *Report
	byAggregate map[string]*scaffold.Domain
	// eventAggregate remembers where each event id landed, a folded one
	// too, so a read model can find the aggregate that owns its events.
	// Built incrementally as commands are mapped.
	eventAggregate map[string]string
	// eventOwners resolves which aggregate's stream every produced event
	// belongs to, statically from each slice's own command tag and
	// independent of mapping order -- hasCreateEvidence / hasUpdateEvidence
	// need it for every given event up front, including ones from slices
	// later in document order.
	eventOwners map[string]string
	// recordedBy is eventOwners without the events no slice records: what a
	// reactor consumes, as an aggregate only tagged may have no commands.
	recordedBy map[string]string
	// eventEndsStream marks the ids of events tagged `endsStream: true` in
	// the source document -- scenarioNetExists needs this to fold a
	// scenario's `given` into a net "does the stream currently exist"
	// verdict rather than just scanning for own-stream presence.
	eventEndsStream map[string]bool
	prefixMin       map[string]int // hashed prefix filters: minPrefixLength per (read model, field, normalizer)
}

func (m *mapper) domain(name string) *scaffold.Domain {
	d, ok := m.byAggregate[name]
	if !ok {
		d = &scaffold.Domain{Aggregate: name}
		m.byAggregate[name] = d
	}
	return d
}

// aggregateFor resolves the aggregate that owns an element, in the decided
// precedence: the document's own tag, then the operator's override, then a
// refusal naming the element.
func (m *mapper) aggregateFor(kind, id, tagged string) (string, bool) {
	// lower-camel is this project's aggregate convention ("order",
	// "supportTicket") while the schema's tag is PascalCase ("Order"), so
	// the case is normalised here rather than leaking a foreign convention
	// into every generated file name and gateway route
	if tagged != "" {
		return LowerFirst(scaffold.SanitizeName(tagged)), true
	}
	if override, ok := m.opts.AggregateOverrides[id]; ok && override != "" {
		m.rep.warnf("%s %q has no `aggregate` tag; using the supplied override %q", kind, id, override)
		return LowerFirst(scaffold.SanitizeName(override)), true
	}
	m.rep.errorf("%s %q has no `aggregate` tag and no override was supplied. "+
		"This project's write side is organised by aggregate and an automation's result events are "+
		"real log entries, so something must own the stream. Supply --aggregate %s=<name>, "+
		"or add the tag to the document; deriving one from the swimlane would silently merge "+
		"unrelated stream families", kind, id, id)
	return "", false
}

func (m *mapper) mapSlices() {
	m.eventAggregate = map[string]string{}
	m.eventOwners = m.buildEventOwners()
	m.eventEndsStream = m.buildEventEndsStream()
	m.checkScenarioStreams()
	// stateChange slices first, then automations. Whose stream a trigger is
	// on comes from recordedBy, made whole beforehand: an automation may be
	// drawn before the one that records its trigger.
	for _, s := range m.doc.Slices {
		if s.Pattern == PatternStateChange {
			m.mapStateChange(s)
			if s.ScreenID == "" && s.IngressID == "" {
				m.rep.warnf("slice %q: %s is sent by another system (no screen or ingress): its command is "+
					"generated; the reaction that sends it comes from the coordinating document's edge, not "+
					"this document", s.ID, s.CommandID)
			}
		}
	}
	for _, s := range m.doc.Slices {
		if s.Pattern == PatternAutomation {
			m.mapAutomation(s)
		}
	}
	m.mapFolds()
	for _, id := range sortedOutputIDs(m.doc) {
		o := m.doc.Outputs[id]
		m.rep.warnf("output %q leaves after %s: nothing is generated; its carrier is surface tooling's",
			id, strings.Join(o.TriggerEventIDs, ", "))
	}
	// PatternStateView: the read model itself is mapped separately; the slice
	// adds only a screen, which has no runtime concept here.
}

// mapFolds gives each aggregate the events tagged with it that none of its
// commands produce: something else appends them to its streams (a feed, a
// migration, an import), so its decider must fold them, and a rule or a
// hand-written hook may read what they say.
func (m *mapper) mapFolds() {
	ids := make([]string, 0, len(m.doc.Events))
	for id := range m.doc.Events {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ev := m.doc.Events[id]
		if ev.Aggregate == "" {
			continue
		}
		if _, produced := m.eventAggregate[id]; produced {
			continue
		}
		agg := LowerFirst(scaffold.SanitizeName(ev.Aggregate))
		d, ok := m.byAggregate[agg]
		if !ok {
			continue // an aggregate with no commands generates no decider
		}
		m.eventAggregate[id] = agg
		d.Folds = append(d.Folds, scaffold.Event{Name: m.eventType(id), Fields: m.fields("event "+id, ev.Fields),
			EndsStream: ev.EndsStream, NoFields: len(ev.Fields) == 0})
		m.rep.warnf("event %q belongs to %s but no slice produces it; the generated decider folds it", id, agg)
	}
}

// buildEventOwners resolves, for every event a stateChange or automation
// slice produces, which aggregate's stream it belongs to -- statically, from
// each slice's own command tag, independent of document order.
// hasCreateEvidence needs this to tell a scenario's own-aggregate `given`
// (real evidence the stream already exists) apart from a cross-aggregate
// precondition (a different stream's event, which says nothing about this one).
func (m *mapper) buildEventOwners() map[string]string {
	owners := map[string]string{}
	// recorded by the commands of several aggregates: the one its tag names,
	// else the first by name, never the one drawn last
	assign := func(agg string, eventIDs []string) {
		for _, id := range eventIDs {
			tag := LowerFirst(scaffold.SanitizeName(m.doc.Events[id].Aggregate))
			if was, ok := owners[id]; !ok || agg == tag || was != tag && agg < was {
				owners[id] = agg
			}
		}
	}
	// resolveAggregate is aggregateFor without the report side effects: this
	// pre-pass only needs the name, and the real mapping pass reports every
	// missing tag / applied override once, on its own call.
	resolve := func(id, tagged string) string {
		if tagged != "" {
			return LowerFirst(scaffold.SanitizeName(tagged))
		}
		if override, ok := m.opts.AggregateOverrides[id]; ok && override != "" {
			return LowerFirst(scaffold.SanitizeName(override))
		}
		return ""
	}
	for _, s := range m.doc.Slices {
		if s.Pattern == PatternStateChange {
			if agg := resolve(s.CommandID, m.doc.Commands[s.CommandID].Aggregate); agg != "" {
				assign(agg, s.EventIDs)
			}
		}
	}
	for _, s := range m.doc.Slices {
		if s.Pattern == PatternAutomation {
			if agg := resolve(s.CommandID, m.doc.Commands[s.CommandID].Aggregate); agg != "" {
				assign(agg, s.ResultEventIDs)
				if s.Effect != nil {
					assign(agg, s.Effect.GaveUp.ResultEventIDs)
				}
			}
		}
	}
	m.recordedBy = maps.Clone(owners)
	// an event no slice produces still belongs to the aggregate it is tagged
	// with (its decider folds it, see mapFolds): a scenario giving it is
	// evidence that stream exists
	for id, ev := range m.doc.Events {
		if _, ok := owners[id]; !ok && ev.Aggregate != "" {
			owners[id] = LowerFirst(scaffold.SanitizeName(ev.Aggregate))
		}
	}
	return owners
}

// buildEventEndsStream indexes every event the document tags
// `endsStream: true`, by id. Cheap and total over m.doc.Events rather than
// scoped to owned events the way buildEventOwners is -- scenarioNetExists
// only ever looks an id up after already confirming it belongs to the
// scenario's own aggregate, so an unscoped set costs nothing extra and
// needs no ordering relative to the owners pass.
func (m *mapper) buildEventEndsStream() map[string]bool {
	ends := map[string]bool{}
	for id, ev := range m.doc.Events {
		if ev.EndsStream {
			ends[id] = true
		}
	}
	return ends
}

func (m *mapper) mapStateChange(s Slice) {
	cmd := m.doc.Commands[s.CommandID]
	agg, ok := m.aggregateFor("command", s.CommandID, cmd.Aggregate)
	if !ok {
		return
	}
	// A command with scenario evidence for BOTH a fresh stream
	// (hasCreateEvidence) and an already-existing one (hasUpdateEvidence) is a
	// genuine upsert: neither flag is set, so the decider template emits no
	// existence check at all and the command always succeeds. With only
	// create evidence it is the ordinary create-only rule; with neither, the
	// pre-existing default (RequiresExisting) is unchanged.
	hasCreate := m.hasCreateEvidence(s, agg)
	hasUpdate := m.hasUpdateEvidence(s, agg)
	once := hasCreate && !hasUpdate
	requiresExisting := !hasCreate
	d := m.domain(agg)
	c := m.command(agg, s.CommandID, cmd, s.EventIDs, once, requiresExisting)
	c.CanBeginAgain = c.Once && m.hasBeginAgainEvidence(s, agg)
	c.Outcomes = m.mapOutcomes(s, s.EventIDs, c.Events)
	d.Commands = append(d.Commands, c)
}

// mapAutomation turns an automation slice into a reactor plus the command it
// dispatches. `translation`, `Bridge` and `Reactor` are three vocabularies
// for this one shape — event(s) -> command -> event(s).
func (m *mapper) mapAutomation(s Slice) {
	cmd := m.doc.Commands[s.CommandID]
	agg, ok := m.aggregateFor("command", s.CommandID, cmd.Aggregate)
	if !ok {
		return
	}
	if s.ForEach != nil {
		if !m.checkForEach(s, cmd) {
			return
		}
	} else if !m.checkTarget(s, s.CommandID, cmd) {
		return
	}
	var gaveUpCmd Command
	if s.Effect != nil {
		gaveUpCmd = m.doc.Commands[s.Effect.GaveUp.CommandID]
		if gAgg, ok := m.aggregateFor("command", s.Effect.GaveUp.CommandID, gaveUpCmd.Aggregate); !ok {
			return
		} else if gAgg != agg {
			m.rep.errorf("automation %q: its give-up command %q is on %s, its answer %q on %s; both come back to "+
				"the stream the trigger names, so they must be on one aggregate", s.ID, s.Effect.GaveUp.CommandID,
				gAgg, s.CommandID, agg)
			return
		}
		if !m.checkTarget(s, s.Effect.GaveUp.CommandID, gaveUpCmd) {
			return
		}
	}
	// the reactor belongs to whichever aggregate OWNS the trigger events —
	// that is the stream it consumes, and it may well not be the target
	source := agg
	for _, id := range s.TriggerEventIDs {
		if owner, ok := m.recordedBy[id]; ok {
			source = owner
			break
		}
	}

	// An automation that dispatches ACROSS aggregates derives the target id
	// from the source event, so it opens a new target stream per fire — but
	// only when this slice's own scenario evidence says so, the same rule
	// hasCreateEvidence applies to a directly-invoked command: a `given`
	// event on the TARGET aggregate's own stream is real evidence the stream
	// already exists (the fan-out-lock case: place an order, then a
	// shipment reaction locks it), while a foreign-aggregate given (the trigger's own
	// history) is not. This also lets two independent automations/commands
	// each genuinely create the same aggregate TYPE (two triggers each
	// raising a fresh notification) without one disqualifying the other,
	// which the old "has this aggregate got a create yet" check could not. An
	// automation whose target is its own trigger's aggregate (auto-ship an
	// order) is never a create either. Getting this wrong makes the command's
	// own scenario fail with "does not exist", which is how it was found.
	// Evidence of both a fresh and an existing target stream is an upsert,
	// as for a stateChange command: neither guard applies (dotnetcqrs's
	// MapAutomation). Two automations recording on one ledger were otherwise
	// both its create, and the import stopped.
	crossAggregate := source != agg
	target := m.domain(agg)
	hasCreate := crossAggregate && m.hasCreateEvidence(s, agg)
	isCreate := hasCreate && !m.hasUpdateEvidence(s, agg)
	if owner, shared := m.definedBy(s); shared {
		// another slice defines the command (a person sends it too): the
		// automation only sends it, so it may not say otherwise what it records
		if !sameIDs(owner.EventIDs, s.ResultEventIDs) {
			m.rep.errorf("automation %q sends %q, which slice %q defines, but its resultEventIds (%s) are not that slice's "+
				"eventIds (%s)", s.ID, s.CommandID, owner.ID, strings.Join(s.ResultEventIDs, ", "), strings.Join(owner.EventIDs, ", "))
			return
		}
	} else {
		c := m.command(agg, s.CommandID, cmd, s.ResultEventIDs, isCreate, !hasCreate)
		c.CanBeginAgain = isCreate && m.hasBeginAgainEvidence(s, agg)
		c.Outcomes = m.mapOutcomes(s, s.ResultEventIDs, c.Events)
		target.Commands = append(target.Commands, c)
	}
	if s.Effect != nil {
		g := s
		g.Outcomes = s.Effect.GaveUp.Outcomes
		// the answer and the give-up are alternatives: either may begin the
		// stream, guarded alike, so whichever comes first begins it and the
		// other is refused ("already exists"): a call has exactly one outcome
		// (hub L16: several commands may begin a stream)
		gc := m.command(agg, s.Effect.GaveUp.CommandID, gaveUpCmd, s.Effect.GaveUp.ResultEventIDs, isCreate, !hasCreate)
		gc.Outcomes = m.mapOutcomes(g, s.Effect.GaveUp.ResultEventIDs, gc.Events)
		target.Commands = append(target.Commands, gc)
	}
	// A delay or an effect is fired by its source (a timer; ext-caller's call
	// and answer), configured by surface tooling: the commands are the model's
	// and are generated, but a reactor sending at once would be wrong.
	switch {
	case s.Delay != nil:
		m.rep.warnf("automation %q waits before sending %q: the command is generated; sending it after the delay is "+
			"its source's (surface tooling), so no reactor is generated", s.ID, s.CommandID)
		return
	case s.Effect != nil:
		m.rep.warnf("automation %q calls out: its answer %q and give-up %q are generated; the call is its source's "+
			"(surface tooling), so no reactor is generated", s.ID, s.CommandID, s.Effect.GaveUp.CommandID)
		return
	}
	triggers := make([]string, 0, len(s.TriggerEventIDs))
	for _, id := range s.TriggerEventIDs {
		triggers = append(triggers, m.eventType(id))
	}
	if s.ReadModelID != "" {
		m.rep.warnf("automation %q consults read model %q; the generated reactor does not read it, and "+
			"a reactor can't (a read model lags the write side): put the facts the rule needs on the "+
			"triggering event, and let the target decider refuse what doesn't hold",
			s.ID, s.ReadModelID)
	}
	// Where the command goes (schema 5.0.0): the stream named by the trigger
	// event's targetIdField, the same stream a command sent directly with
	// that id reaches. It used to be derived (the trigger's own stream, or a
	// prefix plus the trigger's id), which could never reach an existing
	// stream named by a field.
	m.domain(source).Reactors = append(m.domain(source).Reactors, scaffold.Reactor{
		Name:      reactorName(s),
		ForEach:   m.mapForEach(s, cmd),
		On:        triggers,
		Aggregate: agg,
		Command:   m.commandName(s.CommandID),
		IDField:   scaffold.SanitizeName(s.TargetIDField),
	})
}

// definedBy is the stateChange slice that already defines the command an
// automation sends, when the automation says nothing of its own about it: no
// scenario of the command, no outcomes, no call out. One that does say
// something still defines the command itself, as before.
func (m *mapper) definedBy(s Slice) (Slice, bool) {
	if s.Effect != nil || len(s.Outcomes) > 0 {
		return Slice{}, false
	}
	for _, sc := range s.Scenarios {
		if sc.Kind != KindAutomation {
			return Slice{}, false
		}
	}
	for _, o := range m.doc.Slices {
		if o.Pattern == PatternStateChange && o.CommandID == s.CommandID {
			return o, true
		}
	}
	return Slice{}, false
}

func sameIDs(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// reactorName is the generated reactor's name, for the file and the check.
func reactorName(s Slice) string {
	return LowerFirst(scaffold.SanitizeName(TypeName(s.Name, s.ID)))
}

// checkForEach refuses a forEach (schema 6.5.0) whose rows a reactor can't
// make or whose fields don't line up: the target and each match field are the
// row's, what they equal is on every trigger, and each command field comes
// from the row or else the trigger, of the same type.
func (m *mapper) checkForEach(s Slice, cmd Command) bool {
	rmID := s.ForEach.ReadModelID
	rm := m.doc.ReadModels[rmID]
	ok := true
	fail := func(format string, args ...any) {
		m.rep.errorf("automation %q: forEach "+format, append([]any{s.ID}, args...)...)
		ok = false
	}
	if rm.Projection == ProjectionHand {
		fail("over read model %q, whose projection is hand-written: its rows can't be made from its declarations", rmID)
	}
	if rm.RowsPerListItem != nil {
		fail("over read model %q, which has rowsPerListItem: not supported", rmID)
	}
	for _, f := range rm.Fields {
		if f.PII {
			fail("over read model %q, whose %q is personal data: name a read model of ids only", rmID, f.Name)
		}
	}
	used := map[string]bool{s.TargetIDField: true}
	for k := range s.ForEach.Match {
		used[k] = true
	}
	for _, f := range cmd.Fields {
		used[f.Name] = true
	}
	for _, f := range rm.Fields {
		if used[f.Name] && f.Derivation != nil && f.Derivation.Kind != scaffold.DerivationByEvent {
			fail("uses %q of read model %q, which is worked out (%s) rather than copied from an event", f.Name, rmID, f.Derivation.Kind)
		}
	}
	target := s.TargetIDField
	rowTarget, found := docField(rm.Fields, target)
	if !found {
		fail("needs its targetIdField %q to be a field of read model %q", target, rmID)
	} else if cardinality(rowTarget) != "single" || rowTarget.Type != "string" {
		fail("needs its targetIdField %q to be a single string on read model %q, not %s", target, rmID, fieldShape(rowTarget))
	}
	if fd, found := docField(cmd.Fields, target); !found || !fd.IDAttribute {
		fail("needs command %q to declare %q with idAttribute: true, the identity of the stream it acts on", s.CommandID, target)
	}
	if len(s.ForEach.Match) == 0 {
		fail("matches nothing: pair at least one field of %q with the trigger's", rmID)
	}
	for _, rowField := range sortedKeys(s.ForEach.Match) {
		eventField := s.ForEach.Match[rowField]
		rf, found := docField(rm.Fields, rowField)
		if !found {
			fail("matches %q, which is not a field of read model %q", rowField, rmID)
			continue
		}
		if cardinality(rf) != "single" {
			fail("matches %q, which is a list on read model %q", rowField, rmID)
		}
		for _, id := range s.TriggerEventIDs {
			ef, found := docField(m.doc.Events[id].Fields, eventField)
			if !found {
				fail("matches %q to %q, which is not a field of trigger event %q", rowField, eventField, id)
			} else if fieldShape(ef) != fieldShape(rf) {
				fail("matches %q (%s) to %q of trigger event %q (%s): they must be the same type",
					rowField, fieldShape(rf), eventField, id, fieldShape(ef))
			}
		}
	}
	for _, cf := range cmd.Fields {
		if rf, found := docField(rm.Fields, cf.Name); found {
			if fieldShape(rf) != fieldShape(cf) {
				fail("gives command %q its %q from read model %q, but it is %s there and %s on the command",
					s.CommandID, cf.Name, rmID, fieldShape(rf), fieldShape(cf))
			}
			continue
		}
		for _, id := range s.TriggerEventIDs {
			ef, found := docField(m.doc.Events[id].Fields, cf.Name)
			if !found {
				m.rep.warnf("automation %q: command %q's %q is on neither read model %q nor trigger event %q, so it is sent without it",
					s.ID, s.CommandID, cf.Name, rmID, id)
			} else if fieldShape(ef) != fieldShape(cf) {
				fail("gives command %q its %q from trigger event %q, but it is %s there and %s on the command",
					s.CommandID, cf.Name, id, fieldShape(ef), fieldShape(cf))
			}
		}
	}
	return ok
}

// mapForEach carries forEach through; its rows are filled in by
// mapForEachRows, once the read models are mapped.
func (m *mapper) mapForEach(s Slice, cmd Command) *scaffold.ForEach {
	if s.ForEach == nil {
		return nil
	}
	rm := m.doc.ReadModels[s.ForEach.ReadModelID]
	out := &scaffold.ForEach{Collection: scaffold.SanitizeName(ReadModelCollectionName(rm.Name, s.ForEach.ReadModelID))}
	for _, k := range sortedKeys(s.ForEach.Match) {
		out.Match = append(out.Match, scaffold.FieldMatch{Row: scaffold.SanitizeName(k), Event: scaffold.SanitizeName(s.ForEach.Match[k])})
	}
	for _, cf := range cmd.Fields {
		name := scaffold.SanitizeName(cf.Name)
		if _, found := docField(rm.Fields, cf.Name); found {
			out.FromRow = append(out.FromRow, name)
		} else {
			out.FromEvent = append(out.FromEvent, name)
		}
	}
	return out
}

// mapForEachRows gives each forEach reactor the read model its rows follow.
func (m *mapper) mapForEachRows() {
	byCollection := map[string]scaffold.ReadModel{}
	for _, d := range m.byAggregate {
		for _, rm := range d.ReadModels {
			byCollection[rm.Collection] = rm
		}
	}
	for _, d := range m.byAggregate {
		for _, r := range d.Reactors {
			if r.ForEach == nil {
				continue
			}
			rm, ok := byCollection[r.ForEach.Collection]
			if !ok {
				m.rep.errorf("automation %q: forEach's read model %q was not generated", r.Name, r.ForEach.Collection)
				continue
			}
			r.ForEach.Rows = rm
		}
	}
}

// checkTarget refuses an automation that doesn't say where its command goes
// (schema 5.0.0 targetIdField), or names a field that a trigger event doesn't
// carry or the command doesn't declare as its identity (idAttribute).
func (m *mapper) checkTarget(s Slice, commandID string, cmd Command) bool {
	f := s.TargetIDField
	if f == "" {
		m.rep.errorf("automation %q names no targetIdField: name the trigger event's field whose value is "+
			"the id of the stream %q acts on (schema 5.0.0; the stream is no longer derived)", s.ID, commandID)
		return false
	}
	ok := true
	for _, id := range s.TriggerEventIDs {
		if _, found := docField(m.doc.Events[id].Fields, f); !found {
			m.rep.errorf("automation %q: its targetIdField %q is not a field of trigger event %q", s.ID, f, id)
			ok = false
		}
	}
	if fd, found := docField(cmd.Fields, f); !found || !fd.IDAttribute {
		m.rep.errorf("automation %q: command %q must declare %q with idAttribute: true, the identity of the "+
			"stream it acts on (the automation's targetIdField)", s.ID, commandID, f)
		ok = false
	}
	// The reactor copies the trigger's fields into the command by name, so a field both declare must be
	// the same type and cardinality on both: a date string copied into a yyyymmdd integer was found in
	// a real model, and no scenario could show it (none crosses from the trigger to the command).
	for _, id := range s.TriggerEventIDs {
		for _, cf := range cmd.Fields {
			ef, found := docField(m.doc.Events[id].Fields, cf.Name)
			if !found {
				continue
			}
			if ef.Type != cf.Type || cardinality(ef) != cardinality(cf) {
				m.rep.errorf("automation %q: %q is %s on trigger event %q but %s on command %q; the reactor "+
					"copies it by name, so they must match", s.ID, cf.Name, fieldShape(ef), id, fieldShape(cf), commandID)
				ok = false
			}
		}
	}
	return ok
}

func cardinality(f Field) string {
	if f.Cardinality == "" {
		return "single"
	}
	return f.Cardinality
}

func fieldShape(f Field) string {
	if cardinality(f) == "list" {
		return "a list of " + f.Type
	}
	return f.Type
}

func docField(fields []Field, name string) (Field, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// command builds one scaffold command and its events, folding field types
// and reporting every fold that loses something.
func (m *mapper) command(agg, id string, c Command, eventIDs []string, once, requiresExisting bool) scaffold.Command {
	out := scaffold.Command{
		Name:             m.commandName(id),
		Fields:           m.fields("command "+id, c.Fields),
		Once:             once,
		RequiresExisting: requiresExisting,
		Refusals:         m.mapRefusals(id, c.RefuseWhen),
		OwnedBy:          m.mapStateOwnership(agg, id, c.RequiredOwnership),
	}
	// who may send it, enforced by the stock server's gateway (//@authorize);
	// the same table verify checks scenarios against (CommandPolicy)
	if policy, declared, err := CommandPolicy(m.doc, id); err != nil {
		m.rep.errorf("command %q: its authorization can't be generated: %v", id, err)
	} else if declared && policy.Declares() {
		out.Authorize = &policy
	}
	// what a request for it must carry (//@request)
	if r := commandRequest(m.doc, id); r.Asks() {
		out.Request = &r
	}
	for _, evID := range eventIDs {
		ev := m.doc.Events[evID]
		m.eventAggregate[evID] = agg
		e := scaffold.Event{Name: m.eventType(evID), EndsStream: ev.EndsStream,
			Continues: scaffold.SanitizeName(ev.Continues), CarriesTo: scaffold.SanitizeName(ev.CarriesTo)}
		m.checkContinuation(agg, id, c, evID, ev, eventIDs)
		if ev.Continues != "" {
			// decided on the stream it continues, which must be there; that its
			// own is not is the registry's to check
			out.Once, out.RequiresExisting = false, true
		}
		if len(ev.Fields) > 0 {
			e.Fields = m.fields("event "+evID, ev.Fields)
		} else {
			// The schema makes `fields` optional throughout, so this is the
			// common case for a v1-era document. Saying "no payload" out
			// loud is what stops it reading as "nobody has specified this",
			// and the count says how much of the document was silent.
			e.NoFields = true
			m.rep.warnf("event %q declares no fields; generated as carrying no payload", evID)
		}
		out.Events = append(out.Events, e)
	}
	return out
}

// checkScenarioStreams refuses a given event's stream (schema 6.6.0) anywhere
// but in a command scenario: it would be ignored.
func (m *mapper) checkScenarioStreams() {
	for _, s := range m.doc.Slices {
		for _, sc := range s.Scenarios {
			misplaced := sc.Given
			if sc.Kind == KindStateChange || sc.Kind == KindError {
				misplaced = nil
				if then, err := sc.EventsThen(); err == nil && sc.Kind == KindStateChange {
					misplaced = then.Events
				}
			}
			for _, g := range misplaced {
				if g.Stream != "" {
					m.rep.errorf("scenario %q: stream is for a given event of a command scenario only", sc.ID)
					break
				}
			}
		}
	}
}

// checkContinuation refuses an event that continues a stream or carries one
// forward (schema 6.6.0) where the runtime could not do it: the other
// stream's id must be a text field of the event and of the command.
func (m *mapper) checkContinuation(agg, cmdID string, c Command, evID string, ev Event, eventIDs []string) {
	word, field := "continues", ev.Continues
	if ev.CarriesTo != "" {
		word, field = "carriesTo", ev.CarriesTo
	}
	if field == "" {
		return
	}
	for what, fields := range map[string][]Field{"event " + evID: ev.Fields, "command " + cmdID: c.Fields} {
		f, ok := docField(fields, field)
		if !ok || f.Type != "string" || cardinality(f) == "list" || f.PII {
			m.rep.errorf("event %q %s the stream its %q names, so %s must have it as one string field, not personal data",
				evID, word, field, what)
		}
	}
	if ev.Continues != "" && len(eventIDs) > 1 {
		m.rep.errorf("command %q opens a stream that continues another (%q), so it can record nothing else", cmdID, evID)
	}
	if ev.CarriesTo != "" {
		for id, other := range m.doc.Events {
			if other.Continues != "" && m.eventOwners[id] == agg {
				return
			}
		}
		m.rep.errorf("event %q carries its state to another stream, but no event of %q continues one", evID, agg)
	}
}

func (m *mapper) fields(owner string, in []Field) []scaffold.Field {
	out := make([]scaffold.Field, 0, len(in))
	for _, f := range in {
		if note := FoldNote(owner, f); note != "" {
			m.rep.warnf("%s", note)
		}
		sf := scaffold.Field{
			Name:       scaffold.SanitizeName(f.Name),
			Type:       FoldType(f),
			Derivation: m.mapDerivation(f.Derivation),
			PII:        f.PII,
		}
		if f.PII {
			sf.PIISubject = scaffold.SanitizeName(f.PIISubject)
		}
		if f.Derivation != nil && f.Derivation.Kind == DerivationGroupBy {
			sf.Subfields = m.groupBySubfields(owner, f)
		}
		out = append(out, sf)
	}
	return out
}

// groupBySubfields maps a groupBy field's own nested subfields — the shape
// of one row in the parent field's list. A toggle subfield is rejected with
// a clear mapping error rather than silently generating wrong code,
// mirroring dotnetcqrs's DocumentMapper: ToggleDerivation carries no
// rowKeyField at all (schema-enforced — it is only ever meaningful
// same-stream), so there is no way to know which TOP-LEVEL row a toggle
// subfield's triggering event should update once nested inside a groupBy
// field, which is foreign-stream by construction (that is the whole reason
// groupBy exists). The field named by the parent's groupByField itself
// carries no derivation — its value is just the grouping key, copied
// straight from the matching event payload — so it passes through here
// exactly like any other plain field.
func (m *mapper) groupBySubfields(owner string, f Field) []scaffold.Field {
	out := make([]scaffold.Field, 0, len(f.Subfields))
	for _, sf := range f.Subfields {
		if sf.Derivation != nil && sf.Derivation.Kind == DerivationToggle {
			m.rep.errorf("%s: field %q groupBy subfield %q declares a toggle derivation, "+
				"which is not supported inside groupBy — only count/sum subfields are",
				owner, f.Name, sf.Name)
			continue
		}
		if note := FoldNote(owner, sf); note != "" {
			m.rep.warnf("%s", note)
		}
		out = append(out, scaffold.Field{
			Name:       scaffold.SanitizeName(sf.Name),
			Type:       FoldType(sf),
			Derivation: m.mapDerivation(sf.Derivation),
		})
	}
	return out
}

// mapDerivation carries a field's derivation through, resolving every event
// id reference to the generated event TYPE name (m.eventType) rather than a
// bare sanitized id — that's what the switch cases in deciderGo/
// projectionGo actually match on, exactly as `On`/eventIDs are resolved
// everywhere else in this file (see mapReadModels' `on` build).
func (m *mapper) mapDerivation(in *FieldDerivation) *scaffold.FieldDerivation {
	if in == nil {
		return nil
	}
	types := func(ids []string) []string {
		if len(ids) == 0 {
			return nil
		}
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = m.eventType(id)
		}
		return out
	}
	return &scaffold.FieldDerivation{
		Kind:                in.Kind,
		OnEventIDs:          types(in.OnEventIDs),
		OffEventIDs:         types(in.OffEventIDs),
		Initial:             in.Initial,
		IncrementOnEventIDs: types(in.IncrementOnEventIDs),
		DecrementOnEventIDs: types(in.DecrementOnEventIDs),
		AddOnEventIDs:       types(in.AddOnEventIDs),
		SubtractOnEventIDs:  types(in.SubtractOnEventIDs),
		AmountField:         in.AmountField,
		RowKeyField:         scaffold.SanitizeName(in.RowKeyField),
		GroupByField:        scaffold.SanitizeName(in.GroupByField),
		Values:              m.byEventValues(in.Values),
		Subfield:            scaffold.SanitizeName(in.Subfield),
	}
}

// byEventValues maps byEvent's event ids to event types, with their
// literals decoded.
func (m *mapper) byEventValues(in map[string]json.RawMessage) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for id, raw := range in {
		var v any
		_ = json.Unmarshal(raw, &v)
		out[m.eventType(id)] = v
	}
	return out
}

// mapReadModels attaches each read model to the aggregate owning the events
// it folds. A read model spanning several is legitimate — the schema gives
// them no aggregate precisely because they are cross-cutting — so it lands
// on the first owner and the span is reported.
func (m *mapper) mapReadModels() {
	ids := make([]string, 0, len(m.doc.ReadModels))
	for id := range m.doc.ReadModels {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		rm := m.doc.ReadModels[id]
		owners := map[string]bool{}
		on := make([]string, 0, len(rm.BuiltFromEventIDs))
		for _, evID := range rm.BuiltFromEventIDs {
			on = append(on, m.eventType(evID))
			owner, ok := m.recordedBy[evID] // the same however the slices are drawn
			if !ok {
				owner, ok = m.eventAggregate[evID]
			}
			if ok {
				owners[owner] = true
			}
		}
		if len(on) == 0 {
			m.rep.warnf("read model %q lists no builtFromEventIds, so the generated projection would "+
				"never fire; skipped", id)
			continue
		}
		owner := ""
		for name := range owners {
			if owner == "" || name < owner {
				owner = name
			}
		}
		if owner == "" {
			m.rep.errorf("read model %q folds events owned by no aggregate this document defines", id)
			continue
		}
		if len(owners) > 1 {
			m.rep.warnf("read model %q folds events from %d aggregates; its projection is generated "+
				"under %q but listens to all of them, which is what a cross-cutting read model means",
				id, len(owners), owner)
		}

		key, keyNote := m.readModelKey(id, rm, owner)
		if keyNote != "" {
			m.rep.warnf("%s", keyNote)
		}
		m.domain(owner).ReadModels = append(m.domain(owner).ReadModels, scaffold.ReadModel{
			Collection:      scaffold.SanitizeName(ReadModelCollectionName(rm.Name, id)),
			Key:             key,
			Fields:          m.fields("read model "+id, rm.Fields),
			On:              on,
			Scopes:          m.mapScopes(id, rm),
			Filters:         m.mapFilters(id, rm),
			RequiredRole:    append([]string(nil), rm.RequiredRole...),
			SelfAccess:      m.mapSelfAccess(id, rm),
			Public:          m.mapPublic(id, rm),
			RemovedBy:       m.mapRemovals(id, rm),
			RowKeyField:     m.mapRowKeyField(id, rm),
			RowsPerListItem: m.mapRowsPerListItem(id, rm),
			Hand:            rm.Projection == ProjectionHand,
		})
	}
}

// mapScopes carries a read model's scopes through, resolving each
// via.readModelId to its OWN generated collection name (see mapReadModels'
// own `ReadModelCollectionName(rm.Name, id)` call) — the generator has no document to
// look the id up in at codegen time, so the mapper is where this reference
// must be resolved, exactly like eventType resolves an event id to its
// generated type name.
func (m *mapper) mapScopes(id string, rm ReadModel) []scaffold.ReadModelScope {
	if len(rm.Scopes) == 0 {
		return nil
	}
	out := make([]scaffold.ReadModelScope, 0, len(rm.Scopes))
	for _, sc := range rm.Scopes {
		via, ok := m.doc.ReadModels[sc.Via.ReadModelID]
		if !ok {
			m.rep.errorf("read model %q: scope %q names via read model %q, which does not exist",
				id, sc.Param, sc.Via.ReadModelID)
			continue
		}
		if sc.GrantsAccess && !hasField(rm.Fields, sc.Via.FilterLocalField) {
			m.rep.errorf("read model %q: granting scope %q filters on %q, which is not one of its fields",
				id, sc.Param, sc.Via.FilterLocalField)
			continue
		}
		out = append(out, scaffold.ReadModelScope{
			Param:        sc.Param,
			GrantsAccess: sc.GrantsAccess,
			Via: scaffold.ReadModelScopeVia{
				Collection:       scaffold.SanitizeName(ReadModelCollectionName(via.Name, sc.Via.ReadModelID)),
				MatchParamTo:     scaffold.SanitizeName(sc.Via.MatchParamTo),
				SelectField:      scaffold.SanitizeName(sc.Via.SelectField),
				FilterLocalField: scaffold.SanitizeName(sc.Via.FilterLocalField),
			},
		})
	}
	return out
}

// mapStateOwnership carries requiredOwnership.stateField (schema 3.15.0)
// through, with dotnetcqrs's default message when none is declared.
func (m *mapper) mapStateOwnership(agg, id string, own *CommandOwnership) *scaffold.Ownership {
	if own == nil || own.StateField == "" {
		return nil
	}
	field := scaffold.SanitizeName(own.StateField)
	msg := own.Message
	if msg == "" {
		msg = fmt.Sprintf("only this %s's own %s may %s", scaffold.Words(agg), field, m.commandName(id))
	}
	return &scaffold.Ownership{StateField: field, Message: msg}
}

// mapRefusals carries a command's refuseWhen rules through, field names
// sanitised as state and payload fields are. Whether each field exists and
// can be compared that way is checked by the generator (scaffold
// Domain.Validate), once the aggregate's events are known.
func (m *mapper) mapRefusals(id string, rules []CommandRefusal) []scaffold.Refusal {
	var out []scaffold.Refusal
	for _, rule := range rules {
		r := scaffold.Refusal{Message: rule.Message}
		for _, c := range rule.All {
			cond, err := mapRefusalCondition(c)
			if err != nil {
				m.rep.errorf("command %q: refusal %q: %v", id, rule.Message, err)
				continue
			}
			r.All = append(r.All, cond)
		}
		out = append(out, r)
	}
	return out
}

func mapRefusalCondition(c RefusalCondition) (scaffold.RefusalCondition, error) {
	out := scaffold.RefusalCondition{Side: "state", Field: c.State}
	if c.Command != "" {
		out.Side, out.Field = "command", c.Command
	}
	if (c.State == "") == (c.Command == "") {
		return out, fmt.Errorf("a condition reads exactly one of state or command")
	}
	out.Field = scaffold.SanitizeName(out.Field)
	ops := []struct {
		name string
		raw  json.RawMessage
	}{{"equals", c.Equals}, {"notEquals", c.NotEquals}, {"contains", c.Contains}, {"lessThan", c.LessThan},
		{"atMost", c.AtMost}, {"greaterThan", c.GreaterThan}, {"atLeast", c.AtLeast}}
	found := 0
	if c.Is != "" {
		if c.Is != "set" && c.Is != "notSet" && c.Is != "webName" && c.Is != "notWebName" {
			return out, fmt.Errorf("is must be set, notSet, webName or notWebName, got %q", c.Is)
		}
		out.Op, found = c.Is, 1
	}
	for _, op := range ops {
		if len(op.raw) == 0 {
			continue
		}
		found++
		operand, err := refusalOperand(op.raw)
		if err != nil {
			return out, fmt.Errorf("%s: %v", op.name, err)
		}
		out.Op, out.Operand = op.name, operand
	}
	if found != 1 {
		return out, fmt.Errorf("a condition applies exactly one operator, found %d", found)
	}
	return out, nil
}

// refusalOperand reads an operand: {"state"|"command": field}, or a string,
// number or bool literal.
func refusalOperand(raw json.RawMessage) (*scaffold.RefusalOperand, error) {
	var ref struct{ State, Command string }
	if json.Unmarshal(raw, &ref) == nil && (ref.State != "" || ref.Command != "") {
		if ref.State != "" && ref.Command != "" {
			return nil, fmt.Errorf("an operand names exactly one of state or command")
		}
		if ref.State != "" {
			return &scaffold.RefusalOperand{Side: "state", Field: scaffold.SanitizeName(ref.State)}, nil
		}
		return &scaffold.RefusalOperand{Side: "command", Field: scaffold.SanitizeName(ref.Command)}, nil
	}
	var lit any
	if err := json.Unmarshal(raw, &lit); err != nil {
		return nil, err
	}
	switch lit.(type) {
	case string, float64, bool:
		return &scaffold.RefusalOperand{Literal: lit}, nil
	}
	return nil, fmt.Errorf("an operand is a string, number, bool, or {state|command: field}")
}

// mapRowsPerListItem carries rowsPerListItem (schema 3.16.0) through. Its
// listField must be a list field of some event the read model is built
// from, with the groupBy subfield, or no row could ever be made.
func (m *mapper) mapRowsPerListItem(id string, rm ReadModel) *scaffold.RowsPerListItem {
	rp := rm.RowsPerListItem
	if rp == nil {
		return nil
	}
	carried := false
	for _, evID := range rm.BuiltFromEventIDs {
		for _, f := range m.doc.Events[evID].Fields {
			if f.Name == rp.ListField && hasField(f.Subfields, rp.GroupBy) {
				carried = true
			}
		}
	}
	if !carried {
		m.rep.errorf("read model %q: rowsPerListItem's listField %q with subfield %q is on none of the events it is built from",
			id, rp.ListField, rp.GroupBy)
	}
	return &scaffold.RowsPerListItem{ListField: scaffold.SanitizeName(rp.ListField), GroupBy: scaffold.SanitizeName(rp.GroupBy)}
}

// mapRowKeyField carries rowKeyField (schema 3.14.0) through. Every event
// the read model is built from or removed by must carry it: one that
// doesn't could name no row.
func (m *mapper) mapRowKeyField(id string, rm ReadModel) scaffold.RowKey {
	if len(rm.RowKeyField) == 0 {
		return nil
	}
	evIDs := append(append([]string{}, rm.BuiltFromEventIDs...), rm.RemovedByEventIDs...)
	for _, f := range rm.Fields { // a toggle's and a byEvent's events write the row too; a roll-up names its own
		if d := f.Derivation; d != nil {
			evIDs = append(append(append(evIDs, d.OnEventIDs...), d.OffEventIDs...), sortedKeys(d.Values)...)
		}
	}
	evIDs = dedupeIDs(evIDs)
	var out scaffold.RowKey
	for _, name := range rm.RowKeyField {
		out = append(out, scaffold.SanitizeName(name))
		for _, evID := range evIDs {
			f, ok := docField(m.doc.Events[evID].Fields, name)
			if !ok {
				m.rep.errorf("read model %q: rowKeyField %q is not a field of event %q", id, name, evID)
			} else if len(rm.RowKeyField) > 1 && (f.Optional || f.PII || cardinality(f) != "single") {
				m.rep.errorf("read model %q: rowKeyField %q must be one plain value on event %q, always there: it names the row", id, name, evID)
			} else if FoldType(f) != "text" {
				// a number, a day or a yes/no is written in more than one way,
				// so two languages could give one thing two rows
				m.rep.errorf("read model %q: rowKeyField %q is %s on event %q: it names the row, so it must be text", id, name, f.Type, evID)
			}
		}
	}
	for _, f := range rm.Filters {
		if own, ok := docField(rm.Fields, f.Field); ok && own.PII && f.Kind != FilterDateRange {
			m.rep.errorf("read model %q: filter %q searches personal data, whose index is kept by stream: not with rowKeyField", id, f.Param)
		}
	}
	if len(rm.RowKeyField) > 1 {
		m.checkJoinedRowKey(id, rm, evIDs)
	}
	m.checkSharedRows(id, rm, evIDs)
	return out
}

// checkSharedRows (schema 6.10.0): a row named without the id of the stream an
// event is on can be written by two streams, so the document says why. One
// written before 6.10.0 was never asked, and is only warned.
func (m *mapper) checkSharedRows(id string, rm ReadModel, evIDs []string) {
	var shared []string
	named := true // every event says which field is its record's id
	for _, evID := range evIDs {
		own := idField(m.doc.Events[evID].Fields)
		if own == "" {
			named = false
		} else if !slices.Contains(rm.RowKeyField, own) {
			shared = append(shared, fmt.Sprintf("%s (recorded under %q)", evID, own))
		}
	}
	switch {
	case len(shared) > 0 && rm.RowsSharedBecause == "":
		say := m.rep.warnf
		if m.doc.atLeast(6, 10) {
			say = m.rep.errorf
		}
		say("read model %q names its rows by %s, which leaves out the id of the record behind %s: a second record "+
			"carrying the same value writes over the first one's row. Add that id to rowKeyField, or, if one row is meant "+
			"for both, or no two can carry the same value, say why in rowsSharedBecause", id, quotedList(rm.RowKeyField), strings.Join(shared, ", "))
	case len(shared) == 0 && named && rm.RowsSharedBecause != "":
		m.rep.errorf("read model %q says why its rows are shared, but rowKeyField holds the id of every event's own record, "+
			"so none is: take rowsSharedBecause out", id)
	}
}

func quotedList(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strconv.Quote(n)
	}
	return strings.Join(out, " and ")
}

// atLeast: the document says it was written for this schema version or a later
// one. One that says nothing readable was not.
func (d *Document) atLeast(major, minor int) bool {
	var a, b int
	if n, _ := fmt.Sscanf(d.EventModelingSchemaVersion, "%d.%d", &a, &b); n != 2 {
		return false
	}
	return a > major || a == major && b >= minor
}

// checkJoinedRowKey: the joined key of several fields (schema 6.7.0) is made by
// the read model, so it needs a field of its own to hold it, and nothing that
// finds a row by one field of an event can find it.
func (m *mapper) checkJoinedRowKey(id string, rm ReadModel, evIDs []string) {
	key := idField(rm.Fields)
	if key == "" {
		m.rep.errorf("read model %q: rowKeyField lists several fields, so mark the field that holds them joined with idAttribute: true", id)
		return
	}
	if f, _ := docField(rm.Fields, key); f.Type != "string" || cardinality(f) != "single" {
		m.rep.errorf("read model %q: %q holds the joined row key, so it must be a single string", id, key)
	}
	if slices.Contains(rm.RowKeyField, key) {
		m.rep.errorf("read model %q: %q can't be both the joined row key and one of the fields joined", id, key)
	} else {
		for _, evID := range evIDs {
			if hasField(m.doc.Events[evID].Fields, key) {
				m.rep.errorf("read model %q: %q holds the joined row key, but event %q carries a field of that name, which would be lost", id, key, evID)
			}
		}
	}
	for _, f := range rm.Fields {
		if f.Derivation != nil {
			switch f.Derivation.Kind {
			case scaffold.DerivationCount, scaffold.DerivationSum, scaffold.DerivationGroupBy:
				m.rep.errorf("read model %q: field %q is a %s, which finds its row by one field of an event: not with a rowKeyField of several", id, f.Name, f.Derivation.Kind)
			}
		}
	}
}

func dedupeIDs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// mapRemovals carries removedByEventIds through as event types. Each must
// be one the read model is built from: a removal it never receives would
// leave the row behind, the stale grant the schema added this to prevent.
func (m *mapper) mapRemovals(id string, rm ReadModel) []string {
	var out []string
	for _, ev := range rm.RemovedByEventIDs {
		built := false
		for _, b := range rm.BuiltFromEventIDs {
			built = built || b == ev
		}
		if !built {
			m.rep.errorf("read model %q: removedByEventIds names %q, which is not in its builtFromEventIds", id, ev)
			continue
		}
		out = append(out, m.eventType(ev))
	}
	return out
}

// mapPublic carries public (schema 6.3.0) through, refusing what would open
// more than the document meant: a public read model holding personal data,
// or one that also narrows who may read it.
func (m *mapper) mapPublic(id string, rm ReadModel) bool {
	if !rm.Public {
		return false
	}
	if len(rm.RequiredRole) > 0 || rm.SelfAccess != nil {
		m.rep.errorf("read model %q: public cannot be combined with requiredRole or selfAccess", id)
		return false
	}
	for _, f := range rm.Fields {
		if f.PII {
			m.rep.errorf("read model %q: public, but field %q is personal data: a public read model may hold none", id, f.Name)
			return false
		}
	}
	return true
}

// mapSelfAccess carries selfAccess through. Its subject field must be one
// of the read model's own fields: a rule naming a column that isn't there
// would match nothing, or the wrong thing.
func (m *mapper) mapSelfAccess(id string, rm ReadModel) *scaffold.SelfAccess {
	sa := rm.SelfAccess
	if sa == nil {
		return nil
	}
	if !hasField(rm.Fields, sa.SubjectField) {
		m.rep.errorf("read model %q: selfAccess.subjectField %q is not one of its fields", id, sa.SubjectField)
		return nil
	}
	return &scaffold.SelfAccess{SubjectField: scaffold.SanitizeName(sa.SubjectField), Param: sa.Param}
}

func hasField(fields []Field, name string) bool {
	for _, f := range fields {
		if f.Name == name {
			return true
		}
	}
	return false
}

// mapFilters carries a read model's declared query filters through,
// resolving each Field reference against the read model's own columns —
// this mapper has the document's field list to hand; the generated code
// does not, so the reference must be resolved here, the same reasoning
// mapScopes uses for a via read model's id. Rejects an unknown filter kind,
// mirroring how a groupBy toggle subfield is rejected here rather than left
// to fail deep inside generation or verification.
//
// A "match" filter (schema 3.1.0) is checked here but not carried through:
// search is not generated yet, so it is reported as lossy, by name. Dropping
// it is safe for a pii field too — the risk search carries is an index that
// reveals too much, and no index means nothing is revealed.
func (m *mapper) mapFilters(id string, rm ReadModel) []scaffold.ReadModelFilter {
	if len(rm.Filters) == 0 {
		return nil
	}
	fieldNames := map[string]bool{}
	byName := map[string]Field{}
	for _, f := range rm.Fields {
		fieldNames[scaffold.SanitizeName(f.Name)] = true
		byName[scaffold.SanitizeName(f.Name)] = f
	}
	out := make([]scaffold.ReadModelFilter, 0, len(rm.Filters))
	for _, filt := range rm.Filters {
		if filt.Kind == FilterMatch {
			if mf, ok := m.checkMatchFilter(id, filt, byName); ok {
				out = append(out, mf)
			}
			continue
		}
		if filt.Kind != FilterDateRange {
			m.rep.errorf("read model %q: filter %q has kind %q; only %q and %q are supported",
				id, filt.Param, filt.Kind, FilterDateRange, FilterMatch)
			continue
		}
		field := scaffold.SanitizeName(filt.Field)
		if !fieldNames[field] {
			m.rep.errorf("read model %q: filter %q names field %q, which is not one of this read model's own fields",
				id, filt.Param, filt.Field)
			continue
		}
		if len(filt.Presets) == 0 {
			m.rep.errorf("read model %q: filter %q declares no presets", id, filt.Param)
			continue
		}
		out = append(out, scaffold.ReadModelFilter{
			Param:   filt.Param,
			Field:   field,
			Kind:    filt.Kind,
			Presets: append([]string(nil), filt.Presets...),
		})
	}
	return out
}

// checkMatchFilter applies the reference and shape rules the schema leaves to
// a generator (3.1.0: "not enforced here"), the same rules dotnetcqrs's
// mapper enforces, so a document that imports on one stack imports on the
// other. It then reports the filter lossy: nothing here generates search yet.
func (m *mapper) checkMatchFilter(id string, filt ReadModelFilter, fields map[string]Field) (scaffold.ReadModelFilter, bool) {
	f, ok := fields[scaffold.SanitizeName(filt.Field)]
	if !ok {
		m.rep.errorf("read model %q: filter %q names field %q, which is not one of this read model's own fields",
			id, filt.Param, filt.Field)
		return scaffold.ReadModelFilter{}, false
	}
	bad := false
	switch filt.Mode {
	case MatchModeExact, MatchModePrefix, MatchModeContains:
	default:
		m.rep.errorf("read model %q: match filter %q has mode %q; want %q, %q or %q",
			id, filt.Param, filt.Mode, MatchModeExact, MatchModePrefix, MatchModeContains)
		bad = true
	}
	switch filt.Normalize {
	case "", NormalizeNone, NormalizeCaseFold, NormalizeEmail, NormalizePhone, NormalizePersonName:
	default:
		m.rep.errorf("read model %q: match filter %q has normalize %q, which is not one the schema defines",
			id, filt.Param, filt.Normalize)
		bad = true
	}
	if filt.MinPrefixLength != nil && filt.Mode != MatchModePrefix {
		m.rep.errorf("read model %q: match filter %q sets minPrefixLength, which only applies to mode %q",
			id, filt.Param, MatchModePrefix)
		bad = true
	}
	if f.Derivation != nil {
		m.rep.errorf("read model %q: match filter %q is over %q, a derived field; only a copied field can be searched",
			id, filt.Param, filt.Field)
		bad = true
	} else if FoldType(f) != "text" {
		m.rep.errorf("read model %q: match filter %q is over %q, which is not a text field",
			id, filt.Param, filt.Field)
		bad = true
	}
	if f.PII && filt.Mode == MatchModePrefix && filt.MinPrefixLength == nil {
		m.rep.errorf("read model %q: match filter %q is a prefix search over personal data and must declare minPrefixLength",
			id, filt.Param)
		bad = true
	}
	if bad {
		return scaffold.ReadModelFilter{}, false
	}
	if f.PII && filt.Mode == MatchModePrefix {
		m.rep.warnf("read model %q: match filter %q is a prefix search over personal data: anyone who can call the key "+
			"service's hmac endpoint can confirm a guessed first %d characters, then extend the guess one at a time — "+
			"prefix is only as private as access to hmac is", id, filt.Param, *filt.MinPrefixLength)
	}
	if f.PII && filt.Mode == MatchModeContains {
		m.rep.warnf("read model %q: match filter %q (contains over personal data) keeps a normalized PLAINTEXT index at "+
			"rest in search.db; that file must be excluded from backups (it is rebuilt from the log)", id, filt.Param)
	}
	out := scaffold.ReadModelFilter{Param: filt.Param, Field: scaffold.SanitizeName(filt.Field), Kind: FilterMatch,
		Mode: filt.Mode, Normalize: filt.Normalize}
	if filt.MinPrefixLength != nil {
		out.MinPrefixLength = *filt.MinPrefixLength
	} else if filt.Mode == MatchModePrefix {
		out.MinPrefixLength = 3 // the schema's default
	}
	// two hashed prefix filters on one field and normalizer share one index,
	// so they must agree on where prefixes start
	key := id + "|" + out.Field + "|" + out.Normalize
	if f.PII && filt.Mode == MatchModePrefix {
		if m.prefixMin == nil {
			m.prefixMin = map[string]int{}
		}
		if prev, seen := m.prefixMin[key]; seen && prev != out.MinPrefixLength {
			m.rep.errorf("read model %q: match filters on %q share one hashed prefix index but declare minPrefixLength %d and %d",
				id, filt.Field, prev, out.MinPrefixLength)
			return scaffold.ReadModelFilter{}, false
		}
		m.prefixMin[key] = out.MinPrefixLength
	}
	return out, true
}

// readModelKey picks the row key. idAttribute is a gift here: it names the
// field carrying identity, which is exactly what the projection keys on.
func (m *mapper) readModelKey(id string, rm ReadModel, owner string) (string, string) {
	for _, f := range rm.Fields {
		if f.IDAttribute {
			return scaffold.SanitizeName(f.Name), ""
		}
	}
	fallback := owner + "Id"
	return fallback, fmt.Sprintf(
		"read model %q marks no field with idAttribute; keying rows on %q (the aggregate id)", id, fallback)
}

func (m *mapper) eventType(id string) string {
	ev, ok := m.doc.Events[id]
	if !ok {
		return TypeName("", id)
	}
	return TypeName(ev.Name, id)
}

func (m *mapper) commandName(id string) string {
	c, ok := m.doc.Commands[id]
	if !ok {
		return TypeName("", id)
	}
	return TypeName(c.Name, id)
}

// ReadModelCollectionName renders a read-model name as the collection
// identifier its generated projection uses -- exported so package authorize
// can resolve the SAME name a command's requiredOwnership/scope via
// read-model reference names, without duplicating this convention.
func ReadModelCollectionName(name, id string) string {
	return LowerFirst(TypeName(name, id))
}

// scenarioNetExists folds a scenario's `given` sequence into a net "does the
// stream currently exist" verdict, tracking a synthesized `exists` exactly
// as the generated decider's own Evolve will: a `given` event on the
// slice's OWN aggregate stream sets `exists` true, unless it is tagged
// `endsStream`, which resets it false; a foreign-aggregate given (an
// ordinary cross-aggregate precondition, e.g. "the customer exists") is not
// evidence either way and is skipped. Order matters — this is a FOLD, not a
// scan for presence — because a `given` that assigns then unassigns nets
// back to "does not exist", which is create evidence, not update evidence
// scanning for "any own-stream event present"
// would misclassify that reassignment case as update evidence and wrongly
// turn off the create-only guard.
func (m *mapper) scenarioNetExists(sc Scenario, agg string) bool {
	exists := false
	for _, g := range sc.Given {
		if m.eventOwners[g.EventID] != agg || g.Stream != "" { // another aggregate's, or on another stream
			continue
		}
		exists = !m.eventEndsStream[g.EventID]
	}
	return exists
}

// hasCreateEvidence reports whether a scenario proves this command opens a
// fresh stream: its `given` nets to "does not exist" under scenarioNetExists.
// An empty `given` is the obvious case (nets to false trivially); a `given`
// ending on an `endsStream` event on the own stream is the reassign case —
// also nets to false, also create evidence. Where no scenario qualifies
// there is no create evidence. Shared by a directly-invoked command
// (mapStateChange) and an automation's dispatched command (mapAutomation).
func (m *mapper) hasCreateEvidence(s Slice, agg string) bool {
	for _, sc := range s.Scenarios {
		if sc.Kind != KindStateChange {
			continue
		}
		if !m.scenarioNetExists(sc, agg) {
			return true
		}
	}
	return false
}

// hasBeginAgainEvidence reports whether a create may begin its stream again
// after an endsStream event: one of its slice's stateChange scenarios does
// exactly that, its `given` ending the own stream (netting to "does not
// exist" with an own-stream endsStream event in it) and the command still
// succeeding (a re-assign after an unassign). Error scenarios are not
// evidence. With no such scenario the end is final: the generated
// create refuses an ended stream. Mirrors dotnetcqrs's
// HasBeginAgainEvidence.
func (m *mapper) hasBeginAgainEvidence(s Slice, agg string) bool {
	for _, sc := range s.Scenarios {
		if sc.Kind != KindStateChange || m.scenarioNetExists(sc, agg) {
			continue
		}
		for _, g := range sc.Given {
			if m.eventEndsStream[g.EventID] && m.eventOwners[g.EventID] == agg {
				return true
			}
		}
	}
	return false
}

// hasUpdateEvidence is the mirror of hasCreateEvidence: a scenario proves
// this command can run against an ALREADY-existing stream when its `given`
// nets to "exists" under scenarioNetExists. A command with BOTH kinds of
// evidence is a genuine upsert (see mapStateChange) — neither strictly
// create-only nor strictly requires-existing, so neither guard applies.
func (m *mapper) hasUpdateEvidence(s Slice, agg string) bool {
	for _, sc := range s.Scenarios {
		if sc.Kind != KindStateChange {
			continue
		}
		if m.scenarioNetExists(sc, agg) {
			return true
		}
	}
	return false
}

// domainDoc renders the methodology prose that has no home in code.
//
// The importer writes this itself rather than leaving it to the catalog:
// Catalog.Skeleton builds from the RUNNING system's declared metadata, so
// prose living in comments is invisible to it. The importer holds the whole
// document, so it can carry reason, question, descriptions, business
// capability, chapters and hotspots — and WriteSkeletons skips a file that
// already exists, so this survives later `catalog --skeletons` runs.
func (m *mapper) domainDoc(agg string, d scaffold.Domain) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", agg)
	fmt.Fprintf(&b, "Imported from the EventModeling document %q (`%s`).\n\n", m.doc.Name, m.doc.ID)
	if m.doc.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", m.doc.Description)
	}

	b.WriteString("## Commands\n\n")
	b.WriteString("| command | reason | description |\n| --- | --- | --- |\n")
	for _, c := range d.Commands {
		reason, desc := "", ""
		for id, sc := range m.doc.Commands {
			if m.commandName(id) == c.Name {
				reason, desc = sc.Reason, sc.Description
				break
			}
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", c.Name, orDash(reason), orDash(desc))
	}

	if len(d.ReadModels) > 0 {
		b.WriteString("\n## Read models\n\n")
		b.WriteString("| collection | question | description |\n| --- | --- | --- |\n")
		for _, rm := range d.ReadModels {
			question, desc := "", ""
			for id, srm := range m.doc.ReadModels {
				if scaffold.SanitizeName(ReadModelCollectionName(srm.Name, id)) == rm.Collection {
					question, desc = srm.Question, srm.Description
					break
				}
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", rm.Collection, orDash(question), orDash(desc))
		}
	}

	if len(m.doc.Hotspots) > 0 {
		b.WriteString("\n## Notes\n\n")
		ids := make([]string, 0, len(m.doc.Hotspots))
		for id := range m.doc.Hotspots {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			h := m.doc.Hotspots[id]
			state := "open"
			if h.Resolved {
				state = "resolved"
			}
			if h.Decided != "" {
				state += ", " + h.Decided
			}
			fmt.Fprintf(&b, "- **%s** (%s) — %s\n", id, state, h.Note)
		}
	}
	if len(m.doc.Questions) > 0 {
		b.WriteString("\n## Questions\n\n")
		ids := make([]string, 0, len(m.doc.Questions))
		for id := range m.doc.Questions {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			q := m.doc.Questions[id]
			state := "open"
			if !q.Open() {
				state = "answered by " + strings.Join(q.ReplacedBy, ", ")
			}
			fmt.Fprintf(&b, "- **%s** (%s) — %s\n", q.Name, state, q.Note)
		}
	}

	b.WriteString("\n---\n\nGenerated by `pocketcqrs schema import`. " +
		"Edit freely: a re-import will not overwrite a file that already exists.\n")
	return b.String()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
