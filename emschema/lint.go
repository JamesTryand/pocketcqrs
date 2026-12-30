package emschema

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Report collects everything an import decided or could not decide.
//
// It is the whole answer to this project's recurring defect: every mapping
// choice taken on a document's behalf — an invented aggregate, a folded
// field type, a dropped PII flag, a synthesized swimlane — is named here, or
// it is a silent wrong-doing. A count is not enough on its own; the entry
// says what was decided and why.
type Report struct {
	// Errors make the document unimportable.
	Errors []string
	// Warnings are decisions taken on the document's behalf, and gaps the
	// author still has to close. Import proceeds.
	Warnings []string
	// Lossy names what this project cannot represent at all.
	Lossy []string
}

// Err returns a single error describing every problem at once, or nil.
func (r *Report) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}
	return fmt.Errorf("emschema: %s", strings.Join(r.Errors, "; "))
}

func (r *Report) errorf(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
}

func (r *Report) warnf(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

func (r *Report) lossyf(format string, args ...any) {
	r.Lossy = append(r.Lossy, fmt.Sprintf(format, args...))
}

// Lint checks a document for everything the source schema deliberately does
// not: referential integrity, pattern-field legality, and whether the
// document is from a schema generation this code understands.
//
// The source schema is structural only — JSON Schema has no cross-property
// lookup — so nothing upstream verifies that an id resolves. Without this,
// a dangling readModelId would surface as a confusing failure deep inside
// generation instead of as "slice X references read model Y, which does not
// exist".
func Lint(doc *Document) *Report {
	r := &Report{}
	checkGeneration(doc, r)
	if doc.aside != nil {
		r.Errors = append(r.Errors, doc.aside.errors...)
		r.Warnings = append(r.Warnings, doc.aside.warnings...)
	}

	swimlanes := map[string]bool{}
	for _, s := range doc.Swimlanes {
		if swimlanes[s.ID] {
			r.errorf("swimlane id %q is declared twice", s.ID)
		}
		swimlanes[s.ID] = true
	}
	if len(doc.Swimlanes) == 0 {
		r.errorf("a document needs at least one swimlane")
	}

	// every EVENT carries a swimlaneId too, not just every slice — a fact
	// worth remembering when synthesizing one on export
	for id, e := range doc.Events {
		if e.SwimlaneID == "" {
			r.errorf("event %q has no swimlaneId", id)
		} else if !swimlanes[e.SwimlaneID] {
			r.errorf("event %q references swimlane %q, which does not exist", id, e.SwimlaneID)
		}
		// the fields a public event publishes (schema 6.2.0) are its own
		if e.Public != nil {
			for _, f := range e.Public.Fields {
				if _, found := docField(e.Fields, f); !found {
					r.errorf("event %q publishes %q, which is not one of its fields", id, f)
				}
			}
		}
	}

	// expects (schema 6.2.0) is about other systems: a system never expects
	// from itself, since its own events are its own
	if _, ok := doc.Expects[doc.ID]; ok && doc.ID != "" {
		r.errorf("expects names %q, this document's own id: a system never expects from itself", doc.ID)
	}

	// an output (schema 6.0.0): its trigger events exist, and every field it
	// says leaves is on each of them, so what leaves (personal data too) is
	// what the model says
	for _, id := range sortedOutputIDs(doc) {
		o := doc.Outputs[id]
		if !swimlanes[o.SwimlaneID] {
			r.errorf("output %q references swimlane %q, which does not exist", id, o.SwimlaneID)
		}
		for _, ev := range o.TriggerEventIDs {
			e, ok := doc.Events[ev]
			if !ok {
				r.errorf("output %q references event %q, which does not exist", id, ev)
				continue
			}
			for _, f := range o.Fields {
				if _, found := docField(e.Fields, f); !found {
					r.errorf("output %q: field %q, which it says leaves, is not a field of trigger event %q", id, f, ev)
				}
			}
		}
	}

	sliceIDs := map[string]bool{}
	for _, s := range doc.Slices {
		if sliceIDs[s.ID] {
			r.errorf("slice id %q is declared twice", s.ID)
		}
		sliceIDs[s.ID] = true
		lintSlice(doc, s, swimlanes, r)
	}

	for id, rm := range doc.ReadModels {
		for _, evID := range rm.BuiltFromEventIDs {
			if _, ok := doc.Events[evID]; !ok {
				r.errorf("read model %q is built from event %q, which does not exist", id, evID)
			}
		}
	}

	for id, c := range doc.Commands {
		lintCommandAuth(doc, id, c, r)
	}
	lintDataSubjects(doc, r)

	checkPII(doc, r)
	notePII(doc, r)
	noteLossy(doc, r)
	sort.Strings(r.Errors)
	return r
}

// sameGeneration: the same major and minor version. A patch changes no shape
// (eventmodelschema's own rule), so a 6.4.0 document is this importer's
// generation when it targets 6.4.1, and is not noted.
func sameGeneration(a, b string) bool {
	pa, pb := strings.SplitN(a, ".", 3), strings.SplitN(b, ".", 3)
	return len(pa) >= 2 && len(pb) >= 2 && pa[0] == pb[0] && pa[1] == pb[1]
}

// checkGeneration works out whether this document is from a schema
// generation this code understands — from its SHAPE, never its version
// string.
//
// Upstream now bumps the version properly — 2.0.0 as of 2026-08-06, for the
// removal of the `translation` pattern — but that fixes the signal only
// GOING FORWARD. A document authored between the v2 schema changes and the
// bump declares 1.x while being a v2 document, and a genuine v1 document
// declares the same. Only the shape distinguishes them, and it stays correct
// whatever the header says.
func checkGeneration(doc *Document, r *Report) {
	// The version is worth REPORTING now that upstream bumps it, and still
	// not worth TRUSTING. A document written between the v2 schema changes
	// and the 2.0.0 bump declares 1.x while being a v2 document, and a
	// genuine v1 document declares the same — only the shape tells them
	// apart. So this is a note, never a branch.
	if v := doc.EventModelingSchemaVersion; v != "" && !sameGeneration(v, SchemaVersion) {
		r.warnf("the document declares eventModelingSchemaVersion %q; this importer targets %q. "+
			"That is not in itself a problem — the version header cannot distinguish a v1 document "+
			"from a v2 one written before the bump, so the document's SHAPE is what was checked",
			v, SchemaVersion)
	}
	for _, s := range doc.Slices {
		switch s.Pattern {
		case PatternStateChange, PatternStateView, PatternAutomation:
		case "translation":
			r.errorf("slice %q uses the `translation` pattern, which was REMOVED in schema v2: "+
				"a read model never originates an event, so translation collapses into `automation` "+
				"(event(s) -> command -> event(s)). Re-express it as an automation slice; "+
				"see the schema project's docs/design-notes.md, \"v2: translation removed\"", s.ID)
		default:
			r.errorf("slice %q has unknown pattern %q", s.ID, s.Pattern)
		}
	}
}

// lintSlice checks one slice's references and that it carries only the
// fields its pattern allows.
//
// The legality half matters as much as the reference half: the source schema
// is allOf + if/then under a single unevaluatedProperties:false, so a
// property is legal ONLY on the pattern whose branch declares it. A
// screenId on an automation slice is not "extra", it is invalid — which is
// the same trap an export must avoid when synthesizing.
func lintSlice(doc *Document, s Slice, swimlanes map[string]bool, r *Report) {
	if s.SwimlaneID == "" {
		r.errorf("slice %q has no swimlaneId", s.ID)
	} else if !swimlanes[s.SwimlaneID] {
		r.errorf("slice %q references swimlane %q, which does not exist", s.ID, s.SwimlaneID)
	}
	if s.ChapterID != "" {
		if _, ok := doc.Chapters[s.ChapterID]; !ok {
			r.errorf("slice %q references chapter %q, which does not exist", s.ID, s.ChapterID)
		}
	}
	requireCommand := func(id string) {
		if id == "" {
			r.errorf("slice %q (%s) has no commandId", s.ID, s.Pattern)
			return
		}
		if _, ok := doc.Commands[id]; !ok {
			r.errorf("slice %q references command %q, which does not exist", s.ID, id)
		}
	}
	requireEvents := func(label string, ids []string) {
		if len(ids) == 0 {
			r.errorf("slice %q (%s) lists no %s", s.ID, s.Pattern, label)
		}
		for _, id := range ids {
			if _, ok := doc.Events[id]; !ok {
				r.errorf("slice %q references event %q in %s, which does not exist", s.ID, id, label)
			}
		}
	}
	requireScreen := func() {
		if s.ScreenID == "" {
			r.errorf("slice %q (%s) has no screenId", s.ID, s.Pattern)
			return
		}
		if _, ok := doc.Screens[s.ScreenID]; !ok {
			r.errorf("slice %q references screen %q, which does not exist", s.ID, s.ScreenID)
		}
	}
	requireReadModel := func() {
		if s.ReadModelID == "" {
			r.errorf("slice %q (%s) has no readModelId", s.ID, s.Pattern)
			return
		}
		if _, ok := doc.ReadModels[s.ReadModelID]; !ok {
			r.errorf("slice %q references read model %q, which does not exist", s.ID, s.ReadModelID)
		}
	}
	forbid := func(field string, present bool) {
		if present {
			r.errorf("slice %q (%s) carries %s, which the %s pattern does not declare — "+
				"the source schema's unevaluatedProperties would reject this document",
				s.ID, s.Pattern, field, s.Pattern)
		}
	}

	switch s.Pattern {
	case PatternStateChange:
		if s.IngressID != "" {
			forbid("screenId", s.ScreenID != "")
			if _, ok := doc.Ingresses[s.IngressID]; !ok {
				r.errorf("slice %q references ingress %q, which does not exist", s.ID, s.IngressID)
			}
		} else if s.ScreenID != "" {
			requireScreen()
		} else if cmd, ok := doc.Commands[s.CommandID]; ok && cmd.Public == nil {
			// 6.1.0: neither a screen nor an ingress means another system
			// sends it, over a coordinating document's edge, which needs it public
			r.errorf("slice %q (%s) has no screenId or ingressId, and its command %q is not public: "+
				"nothing starts it (a screen for a person, an ingress for an outside input, or, for a "+
				"public command, another system over a coordinating document's edge)", s.ID, s.Pattern, s.CommandID)
		}
		forbid("delay", s.Delay != nil)
		forbid("effect", s.Effect != nil)
		requireCommand(s.CommandID)
		requireEvents("eventIds", s.EventIDs)
		forbid("readModelId", s.ReadModelID != "")
		forbid("automationId", s.AutomationID != "")
		forbid("triggerEventIds", len(s.TriggerEventIDs) > 0)
		forbid("resultEventIds", len(s.ResultEventIDs) > 0)
	case PatternStateView:
		requireScreen()
		requireReadModel()
		forbid("ingressId", s.IngressID != "")
		forbid("delay", s.Delay != nil)
		forbid("effect", s.Effect != nil)
		forbid("commandId", s.CommandID != "")
		forbid("eventIds", len(s.EventIDs) > 0)
		forbid("automationId", s.AutomationID != "")
		forbid("triggerEventIds", len(s.TriggerEventIDs) > 0)
		forbid("resultEventIds", len(s.ResultEventIDs) > 0)
	case PatternAutomation:
		if s.AutomationID == "" {
			r.errorf("slice %q (automation) has no automationId", s.ID)
		} else if _, ok := doc.Automations[s.AutomationID]; !ok {
			r.errorf("slice %q references automation %q, which does not exist", s.ID, s.AutomationID)
		}
		requireEvents("triggerEventIds", s.TriggerEventIDs)
		requireCommand(s.CommandID)
		requireEvents("resultEventIds", s.ResultEventIDs)
		// readModelId is OPTIONAL here: v2 made it so, because many real
		// automations (boundary-crossing "Bridge" ones) are stateless
		if s.ReadModelID != "" {
			requireReadModel()
		}
		forbid("screenId", s.ScreenID != "")
		forbid("eventIds", len(s.EventIDs) > 0)
		forbid("ingressId", s.IngressID != "")
		if s.ForEach != nil {
			if _, ok := doc.ReadModels[s.ForEach.ReadModelID]; !ok {
				r.errorf("slice %q: forEach references read model %q, which does not exist", s.ID, s.ForEach.ReadModelID)
			}
			if s.Delay != nil || s.Effect != nil {
				r.errorf("slice %q: forEach is not with delay or effect", s.ID)
			}
		}
		if s.Effect != nil {
			requireCommand(s.Effect.GaveUp.CommandID)
			requireEvents("effect.gaveUp.resultEventIds", s.Effect.GaveUp.ResultEventIDs)
		}
	}

	lintScenarios(doc, s, r)
}

func sortedOutputIDs(doc *Document) []string {
	ids := make([]string, 0, len(doc.Outputs))
	for id := range doc.Outputs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// lintScenarios checks scenario references and that each kind is one the
// slice's pattern allows.
func lintScenarios(doc *Document, s Slice, r *Report) {
	allowed := map[string]bool{}
	switch s.Pattern {
	case PatternStateChange:
		allowed[KindStateChange], allowed[KindError] = true, true
	case PatternAutomation:
		allowed[KindStateChange], allowed[KindError], allowed[KindAutomation] = true, true, true
	case PatternStateView:
		allowed[KindStateView] = true
	}
	for _, sc := range s.Scenarios {
		if !allowed[sc.Kind] {
			r.errorf("slice %q (%s) has a %q scenario, which that pattern does not allow",
				s.ID, s.Pattern, sc.Kind)
		}
		for _, g := range sc.Given {
			if _, ok := doc.Events[g.EventID]; !ok {
				r.errorf("scenario %q gives event %q, which does not exist", sc.ID, g.EventID)
			}
		}
		switch sc.Kind {
		case KindStateChange:
			if ref, err := sc.CommandRef(); err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
			} else if _, ok := doc.Commands[ref.CommandID]; !ok {
				r.errorf("scenario %q uses command %q, which does not exist", sc.ID, ref.CommandID)
			}
			then, err := sc.EventsThen()
			if err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
				continue
			}
			for _, e := range then.Events {
				ev, ok := doc.Events[e.EventID]
				if !ok {
					r.errorf("scenario %q expects event %q, which does not exist", sc.ID, e.EventID)
					continue
				}
				lintUnset(sc.ID, "event", e.EventID, e.Unset, ev.Fields, r)
			}
		case KindError:
			if ref, err := sc.CommandRef(); err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
			} else if _, ok := doc.Commands[ref.CommandID]; !ok {
				r.errorf("scenario %q uses command %q, which does not exist", sc.ID, ref.CommandID)
			}
			if _, err := sc.ErrorThen(); err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
			}
		case KindAutomation:
			if n := len(sc.Given); n == 0 || !slices.Contains(s.TriggerEventIDs, sc.Given[n-1].EventID) {
				r.errorf("scenario %q: the last event an automation scenario gives must be one of its triggers (%s)",
					sc.ID, strings.Join(s.TriggerEventIDs, ", "))
			}
			then, err := sc.CommandsThen()
			if err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
				continue
			}
			for _, c := range then.Commands {
				if c.CommandID != s.CommandID {
					r.errorf("scenario %q expects command %q, but the automation sends %q", sc.ID, c.CommandID, s.CommandID)
				}
				lintUnset(sc.ID, "command", c.CommandID, c.Unset, doc.Commands[c.CommandID].Fields, r)
			}
		case KindStateView:
			q, err := sc.ReadModelQuery()
			if err != nil {
				r.errorf("scenario %q: %v", sc.ID, err)
				continue
			}
			if _, ok := doc.ReadModels[q.ReadModelID]; !ok {
				r.errorf("scenario %q queries read model %q, which does not exist", sc.ID, q.ReadModelID)
			}
		}
	}
}

// lintUnset: a scenario says how a field of the event or command has no value
// (schema 6.10.0). A misspelt one would always be left out, so it is refused.
func lintUnset(scenario, kind, id string, unset map[string]string, fields []Field, r *Report) {
	for _, f := range sortedKeys(unset) {
		if !hasField(fields, f) {
			r.errorf("scenario %q says %q is %s on %s %q, which has no such field", scenario, f, unset[f], kind, id)
		}
	}
}

// lintCommandAuth checks referential integrity and structural completeness
// for a command's requiredRole/fieldGatedRole/requiredOwnership/scope —
// command authorization, schema 2.5.0. requiredRole itself needs no
// check here (a non-empty RoleList is already guaranteed by
// RoleList.UnmarshalJSON refusing anything but a string or string array);
// the other three carry read-model references the source schema cannot
// itself verify, same reasoning ReadModelScope's own via.readModelId gets
// above.
func lintCommandAuth(doc *Document, id string, c Command, r *Report) {
	if fg := c.FieldGatedRole; fg != nil {
		if fg.Field == "" {
			r.errorf("command %q: fieldGatedRole is missing its field name", id)
		}
		if len(fg.RequiredRole) == 0 {
			r.errorf("command %q: fieldGatedRole is missing requiredRole", id)
		}
	}
	if own := c.RequiredOwnership; own != nil {
		switch {
		case (own.Via == nil) == (own.StateField == ""):
			r.errorf("command %q: requiredOwnership names exactly one of via or stateField (schema 3.15.0)", id)
		case own.StateField != "" && len(own.BypassRoles) > 0:
			r.errorf("command %q: requiredOwnership.bypassRoles goes with via only: a decision knows its actor, not their role", id)
		case own.Via != nil && (own.Via.ReadModelID == "" || own.Via.KeyField == "" || own.Via.OwnerField == ""):
			r.errorf("command %q: requiredOwnership is missing one of via.readModelId/keyField/ownerField", id)
		case own.Via != nil:
			if _, ok := doc.ReadModels[own.Via.ReadModelID]; !ok {
				r.errorf("command %q: requiredOwnership references read model %q, which does not exist",
					id, own.Via.ReadModelID)
			}
		}
	}
	if sc := c.Scope; sc != nil {
		if sc.ResolveVia.ReadModelID == "" || sc.ResolveVia.KeyField == "" || sc.ResolveVia.SelectField == "" {
			r.errorf("command %q: scope.resolveVia is missing one of readModelId/keyField/selectField", id)
		} else if _, ok := doc.ReadModels[sc.ResolveVia.ReadModelID]; !ok {
			r.errorf("command %q: scope.resolveVia references read model %q, which does not exist",
				id, sc.ResolveVia.ReadModelID)
		}
		if sc.MemberOfVia.ReadModelID == "" || sc.MemberOfVia.MatchField == "" {
			r.errorf("command %q: scope.memberOfVia is missing readModelId/matchField", id)
		} else if sc.MemberOfVia.ActorField == "" {
			r.errorf("command %q: scope.memberOfVia is missing actorField, the field of %q holding a member's "+
				"actor id (schema 4.0.0); nothing assumes one", id, sc.MemberOfVia.ReadModelID)
		} else if _, ok := doc.ReadModels[sc.MemberOfVia.ReadModelID]; !ok {
			r.errorf("command %q: scope.memberOfVia references read model %q, which does not exist",
				id, sc.MemberOfVia.ReadModelID)
		}
	}
}

// lintDataSubjects checks dataSubjects.erasure (schema 3.2.0): the read model
// its via names, which the schema cannot verify, and that the document has
// a data subject to erase at all.
func lintDataSubjects(doc *Document, r *Report) {
	e := doc.DataSubjects.erasureOrNil()
	if e == nil {
		return
	}
	if !e.Self && len(e.Roles) == 0 {
		r.errorf("dataSubjects.erasure names neither self nor roles; leave it out to let no one request erasure")
	}
	if v := e.Via; v != nil {
		switch {
		case !e.Self:
			r.errorf("dataSubjects.erasure.via goes with self: true only")
		case v.ReadModelID == "" || v.KeyField == "" || v.OwnerField == "":
			r.errorf("dataSubjects.erasure.via is missing one of readModelId/keyField/ownerField")
		default:
			if _, ok := doc.ReadModels[v.ReadModelID]; !ok {
				r.errorf("dataSubjects.erasure.via references read model %q, which does not exist", v.ReadModelID)
			}
		}
	}
	if !hasPIIField(doc) {
		r.warnf("dataSubjects.erasure is declared but no field is marked pii, so there is no data subject to erase")
	}
}

func (d *DataSubjects) erasureOrNil() *ErasureAuthorization {
	if d == nil {
		return nil
	}
	return d.Erasure
}

func hasPIIField(doc *Document) bool {
	for _, e := range doc.Events {
		for _, f := range e.Fields {
			if f.PII {
				return true
			}
		}
	}
	for _, rm := range doc.ReadModels {
		for _, f := range rm.Fields {
			if f.PII {
				return true
			}
		}
	}
	return false
}

// notePII names every pii field and what happens to it, so an operator
// sees the protection the import implies. The Go target encrypts each one
// under its piiSubject's key (package pii); the JS target refuses a document
// with any — a recorded-but-unenforced flag would imply a protection that
// doesn't exist.
func notePII(doc *Document, r *Report) {
	var flagged []string
	walk := func(owner string, fields []Field) {
		for _, f := range fields {
			if f.PII {
				flagged = append(flagged, owner+"."+f.Name)
			}
		}
	}
	for id, e := range doc.Events {
		walk("event "+id, e.Fields)
	}
	for id, c := range doc.Commands {
		walk("command "+id, c.Fields)
	}
	for id, rm := range doc.ReadModels {
		walk("read model "+id, rm.Fields)
	}
	if len(flagged) > 0 {
		sort.Strings(flagged)
		r.warnf("%d field(s) are marked pii: %s. With --lang go they are encrypted under their piiSubject's "+
			"key (crypto-shredding: erasing the subject destroys the key); --lang js refuses them for now",
			len(flagged), strings.Join(flagged, ", "))
	}
}

// noteLossy enumerates what this project has no concept of, so the list is
// in the output rather than in someone's memory.
func noteLossy(doc *Document, r *Report) {
	if len(doc.Chapters) > 0 {
		r.lossyf("%d chapter(s) are design-time grouping with no runtime concept here", len(doc.Chapters))
	}
	if len(doc.ActorLanes) > 0 {
		r.lossyf("%d actor lane(s) are design-time notation with no runtime concept here", len(doc.ActorLanes))
	}
	if len(doc.Hotspots) > 0 {
		r.lossyf("%d hotspot(s) are notes about the model; they are carried into the domain doc, not into code", len(doc.Hotspots))
	}
	if len(doc.Screens) > 0 {
		r.lossyf("%d screen(s) have no runtime concept here; an export synthesizes them back", len(doc.Screens))
	}
	statuses := map[string]int{}
	for _, s := range doc.Slices {
		if s.Status != "" {
			statuses[s.Status]++
		}
	}
	if len(statuses) > 0 {
		r.lossyf("slice status is board state and is not preserved (%s)", countsList(statuses))
	}
	var optional int
	for _, e := range doc.Events {
		for _, f := range e.Fields {
			if f.Optional {
				optional++
			}
		}
	}
	if optional > 0 {
		r.lossyf("%d field(s) are marked optional; //@schema cannot express nullability yet, "+
			"so they become ordinary columns", optional)
	}
}

func countsList(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s×%d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}
