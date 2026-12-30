// Package scaffold generates a working vertical slice — a JS decider, JS
// projections and JS reactors — from a small description of a domain.
//
// It is deliberately built around an intermediate model rather than around
// the wizard that first needed it. There are two front-ends to the same
// generator: the dashboard's scaffolder, which collects the model from a
// form, and the eventmodelschema importer, which maps a JSON document onto
// it. Generating from the model, not from either input format, is what keeps
// those two from growing separate opinions about what a decider looks like.
//
// THE MODEL RECORDS WHAT CAN RESULT, NOT HOW THE RESULT IS CHOSEN. A command
// may list several events; nothing here says which one applies when, because
// that is business logic and it lives in decide(), which the author edits.
// An earlier draft carried per-branch conditions and was rejected as
// over-constraining — over-specifying the model narrows what it can describe
// for no gain the generator can use.
//
// What it produces is a starting point, not a finished domain: the decider
// records what happened and refuses the obvious contradictions, and the
// projections maintain read models. The interesting invariants are the
// author's job, which is why every generated file is meant to be dry-run and
// edited rather than shipped as-is.
package scaffold

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/decider"
)

// identifier matches names that are safe in a file name, a JS identifier,
// a collection name and an index name at once — the intersection of every
// place these strings end up.
var identifier = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

// Domain is the intermediate model: what a slice is, independent of whether
// a form or a schema document described it.
type Domain struct {
	// Aggregate names the write-side stream family (lower camel by
	// convention: "order", "supportTicket").
	Aggregate string `json:"aggregate"`
	// Commands are the intents accepted.
	Commands []Command `json:"commands"`
	// ReadModels are the collections projections maintain. A slice may have
	// none (write-only at first) or several — a schema document routinely
	// declares several read models over one aggregate's events.
	ReadModels []ReadModel `json:"readModels,omitempty"`
	// Reactors map this aggregate's events to commands on another one.
	Reactors []Reactor `json:"reactors,omitempty"`
	// Folds are events of this aggregate that none of its commands produce
	// (something else appends them to its streams): the decider folds them
	// into its state all the same, and a rule or hook can read them.
	Folds []Event `json:"folds,omitempty"`

	// RoleField and SubjectField name the auth-record fields a read rule
	// reads the caller's role and data-subject id from ("" = "role" and
	// the record id). See readRule.
	RoleField    string `json:"roleField,omitempty"`
	SubjectField string `json:"subjectField,omitempty"`
	// SignedInByDefault gives a read model that declares no access rule
	// the rule "authenticated" (schema 3.8.0: every signed-in caller sees
	// every row). The importer sets it; a hand-made domain leaves the
	// collection to the deployment default.
	SignedInByDefault bool `json:"signedInByDefault,omitempty"`
}

// Command is one intent and the events it may record.
type Command struct {
	Name string `json:"name"`
	// Events are the events this command MAY append. More than one covers
	// both shapes a document can describe, which are indistinguishable in
	// the model on purpose:
	//
	//   conjunction — all of them, together (OrderConfirmed + StockReserved)
	//   disjunction — one of them, by state (PaymentAccepted xor Refused)
	//
	// The generator emits the first as a runnable default and says in a
	// comment that the choice is the author's; the count is reported as a
	// warning so the unfinished rule is named rather than buried.
	Events []Event `json:"events"`
	// Fields are the command's payload fields.
	Fields []Field `json:"fields,omitempty"`
	// Once marks a command that may only succeed on a fresh stream (the
	// "create" of the slice); the generated decider refuses a repeat.
	Once bool `json:"once,omitempty"`
	// RequiresExisting marks a command that needs the aggregate to exist
	// already — everything after the create, usually.
	RequiresExisting bool `json:"requiresExisting,omitempty"`
	// OwnedBy (schema 3.15.0 requiredOwnership.stateField): only the actor
	// this state field names may send the command; anyone else is refused
	// as forbidden, with Message. Checked after the existence checks.
	OwnedBy *Ownership `json:"ownedBy,omitempty"`
	// Refusals are the command's refuseWhen rules (schema 3.10.0/3.11.0),
	// checked in order after the existence checks.
	Refusals []Refusal `json:"refusals,omitempty"`
	// Outcomes are the command's alternatives (schema 3.3.0/3.12.0/3.13.0),
	// tried in order after the refusals. Without them a command produces
	// its first event (and a command that may produce several says the rule
	// is the author's).
	Outcomes []Outcome `json:"outcomes,omitempty"`
	// CanBeginAgain marks a Once command that may begin the stream again
	// after an endsStream event (an assign after an unassign). Without it,
	// an end is final: the decider refuses to begin an ended stream,
	// so a deleted record's id can never be created again.
	CanBeginAgain bool `json:"canBeginAgain,omitempty"`
	// Authorize is who may send the command (schema requiredRole/
	// fieldGatedRole/requiredOwnership.via/scope, resolved by the importer).
	// Emitted as an //@authorize line, which the stock server enforces at
	// its gateway. Nil: anyone the gateway admits, as before.
	Authorize *cmdauth.Policy `json:"authorize,omitempty"`
	// Request is what a request for the command must carry, emitted as an
	// //@request line. Nil: not checked.
	Request *cmdauth.Request `json:"request,omitempty"`
}

// Event is one event a command may record.
//
// Fields are NEVER inherited implicitly from the command. An event either
// declares its payload or declares itself empty, because "this event carries
// nothing" and "nobody has said what this event carries" must not look
// alike — that ambiguity is the shape of defect this project keeps paying
// for. A front-end that wants the command's fields on the event copies them
// when it builds the model.
type Event struct {
	Name   string  `json:"name"`
	Fields []Field `json:"fields,omitempty"`
	// NoFields declares "this event genuinely carries no payload". Without
	// it, an event with no fields is reported as UNSPECIFIED.
	NoFields bool `json:"noFields,omitempty"`
	// EndsStream marks an event that closes this aggregate's stream: folded,
	// the generated decider resets Exists to false instead of true, so a
	// later create-shaped command on the same stream is legal again (an
	// assign/unassign/reassign lifecycle).
	EndsStream bool `json:"endsStream,omitempty"`
	// Continues and CarriesTo name the field holding another stream's id
	// (decider.Decider.Continues and CarriesTo).
	Continues string `json:"continues,omitempty"`
	CarriesTo string `json:"carriesTo,omitempty"`
}

// Field is one payload/schema field.
type Field struct {
	Name string `json:"name"`
	// Type is a //@schema type: text, number, bool, date or json.
	Type string `json:"type"`
	// Derivation makes a read-model field a fold over named events instead
	// of a same-named payload copy. nil on every command/event field — only
	// a ReadModel's own Fields entries use it.
	Derivation *FieldDerivation `json:"derivation,omitempty"`
	// Subfields describes the shape of one nested row when Derivation.Kind
	// is groupBy — one entry per column, each an ordinary Field that may
	// carry its own count/sum Derivation, computed WITHIN that row's group.
	// nil everywhere else. Carried directly on Field, rather than on
	// FieldDerivation itself the way dotnetcqrs's GroupByDerivation does —
	// this project's own flatter style already puts every kind's payload on
	// FieldDerivation as sibling optional fields, so Subfields sits next to
	// it on Field instead of forcing a fifth place a mapper would have to
	// know to look. Schema 2.3.0.
	Subfields []Field `json:"subfields,omitempty"`
	// PII marks personal data (schema field.pii), encrypted under the key of
	// the data subject whose id is in the sibling field PIISubject. The Go
	// target generates the encryption (package pii); the JS target refuses
	// it (see Generate). Top-level fields only — the importer refuses pii
	// inside subfields.
	PII        bool   `json:"pii,omitempty"`
	PIISubject string `json:"piiSubject,omitempty"`
}

// Derivation kinds.
const (
	DerivationToggle  = "toggle"
	DerivationCount   = "count"
	DerivationSum     = "sum"
	DerivationGroupBy = "groupBy"
	// DerivationByEvent (schema 3.16.0): a literal per event (a status, say;
	// toggle is the true/false case). An event not named leaves the field
	// as it was.
	DerivationByEvent = "byEvent"
)

// FieldDerivation computes a read-model field as a fold over named events —
// a toggle, a count, a sum or a groupBy — instead of copying a same-named
// payload key. Exactly one of the four shapes applies, selected by Kind;
// the mapper is responsible for populating only the fields for its own
// kind.
type FieldDerivation struct {
	Kind string `json:"kind"`

	// toggle
	OnEventIDs  []string `json:"onEventIds,omitempty"`
	OffEventIDs []string `json:"offEventIds,omitempty"`
	Initial     bool     `json:"initial,omitempty"`

	// count
	IncrementOnEventIDs []string `json:"incrementOnEventIds,omitempty"`
	DecrementOnEventIDs []string `json:"decrementOnEventIds,omitempty"`

	// sum
	AddOnEventIDs      []string `json:"addOnEventIds,omitempty"`
	SubtractOnEventIDs []string `json:"subtractOnEventIds,omitempty"`
	AmountField        string   `json:"amountField,omitempty"`

	// count/sum: the payload field on the triggering events naming the
	// target row's key. Defaults to the read model's own Key when empty —
	// the mapper resolves the default; the generator treats empty here as
	// "use Key" too, so a hand-built Domain need not repeat it. A groupBy
	// SUBFIELD's own count/sum derivation reuses this exact field for the
	// exact same purpose — it still names which TOP-LEVEL read-model row a
	// contributing event targets, unrelated to GroupByField below, which
	// only picks the entry WITHIN that row's own nested list.
	RowKeyField string `json:"rowKeyField,omitempty"`

	// groupBy: GroupByField names the payload field on a contributing event
	// whose distinct values become one nested row each in the owning
	// Field's own list (Field.Subfields carries that row's shape). The
	// field named by GroupByField needs no derivation of its own — its
	// value is just the grouping key, copied straight from the matching
	// event payload.
	GroupByField string `json:"groupByField,omitempty"`

	// byEvent: Values maps an event type to the literal the field takes
	// when that event lands.
	Values map[string]any `json:"values,omitempty"`

	// sumOfItems: Subfield is the item subfield summed over the row's items.
	Subfield string `json:"subfield,omitempty"`
}

// ReadModel is a projection's target collection.
type ReadModel struct {
	Collection string `json:"collection"`
	// Key is the field carrying the row identity — the aggregate id, in the
	// generated projection, so a row per stream.
	Key string `json:"key"`
	// Fields are the columns. The key field is added automatically if it is
	// not listed.
	Fields []Field `json:"fields,omitempty"`
	// On lists the events that update the row. Empty means every event the
	// commands produce.
	On []string `json:"on,omitempty"`
	// Scopes declares, per non-column query param, how it resolves through
	// another read model (a semi-join) rather than a plain column filter.
	Scopes []ReadModelScope `json:"scopes,omitempty"`
	// Filters declares a single-field WHERE-range query filter against one
	// of this read model's OWN columns (Field, already sanitized), with
	// named presets rather than a raw date range — sibling to Scopes.
	// Schema 2.4.0.
	Filters []ReadModelFilter `json:"filters,omitempty"`
	// RequiredRole names the role(s) allowed to read this collection at
	// all, resolved from emschema.ReadModel.RequiredRole (schema 2.7.0).
	// Enforced by emitting a //@rule directive on the generated projection
	// — see Domain.projection — since this project has no generated route
	// to hook a per-request check into for reads (unlike dotnetcqrs's
	// pluggable resolveOwnRole, PocketBase's own collection rule is the
	// only enforcement point that exists here).
	RequiredRole []string `json:"requiredRole,omitempty"`
	// SelfAccess (schema 3.2.0/3.8.0): a caller without RequiredRole sees
	// their own rows. See readRule.
	SelfAccess *SelfAccess `json:"selfAccess,omitempty"`
	// Public (schema 6.3.0): anyone may read every row, signed in or not. See
	// readRule (the JS target's //@rule) and the Go target's queryroute.Spec.
	Public bool `json:"public,omitempty"`
	// RowKeyField (schema 3.14.0) names the field of each event the read
	// model is built from (and removed by) that names the row it updates,
	// in place of the event's stream: one stream's events can update many
	// rows (a ledger's payment per person). Every such event must carry it.
	// Several fields (schema 6.7.0) name the row together: Key then holds
	// their values joined, as edges.JoinTarget joins them.
	RowKeyField RowKey `json:"rowKeyField,omitempty"`
	// RemovedBy (schema 3.9.0) names the events that each remove the row
	// they target, the way the read model's other events target it (their
	// stream). A later event for that stream creates the row again. They
	// must also be in On.
	RemovedBy []string `json:"removedBy,omitempty"`
	// RowsPerListItem (schema 3.16.0): a row per group of a stream's list
	// items, in place of one row per stream. See itemrows.go.
	RowsPerListItem *RowsPerListItem `json:"rowsPerListItem,omitempty"`
	// Hand (schema 3.17.0 projection: "hand"): the rows are built by a
	// hand-written projection (a join across streams, say). Its query route
	// is generated; its projection is not, only a .example to start from.
	Hand bool `json:"hand,omitempty"`
}

// RowKey is the field, or fields, of an event that name a row (rowKeyField).
// In JSON one field is a bare string and several are an array.
type RowKey []string

// UnmarshalJSON accepts a bare string or a string array.
func (k *RowKey) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*k = nil
		if one != "" {
			*k = RowKey{one}
		}
		return nil
	}
	var several []string
	if err := json.Unmarshal(data, &several); err != nil {
		return fmt.Errorf("rowKeyField must be a string or an array of strings: %w", err)
	}
	*k = several
	return nil
}

// MarshalJSON writes one field as a bare string, as it was read.
func (k RowKey) MarshalJSON() ([]byte, error) {
	if len(k) == 1 {
		return json.Marshal(k[0])
	}
	return json.Marshal([]string(k))
}

// ReadModelScope declares how one query param resolves to a set of this
// read model's own key values via another read model.
type ReadModelScope struct {
	Param string            `json:"param"`
	Via   ReadModelScopeVia `json:"via"`
	// GrantsAccess (schema 3.8.0): the param always names the caller, and
	// a caller without the read model's RequiredRole may also see the rows
	// this scope admits for them. See readRule.
	GrantsAccess bool `json:"grantsAccess,omitempty"`
}

// ReadModelScopeVia names the resolving read model's GENERATED COLLECTION
// (already resolved by the mapper — not the schema document's readModelId,
// which this package's generators have no document to look up) and the
// fields the semi-join joins on.
type ReadModelScopeVia struct {
	Collection       string `json:"collection"`
	MatchParamTo     string `json:"matchParamTo"`
	SelectField      string `json:"selectField"`
	FilterLocalField string `json:"filterLocalField"`
}

// Filter kinds. dateRange is the only one schema 2.4.0 defines; Kind stays
// a string (not an enum type) so a future kind needs no Go API break, the
// same reasoning FieldDerivation.Kind already uses.
const FilterDateRange = "dateRange"

// DateRangePreset values, per the schema's closed dateRangePreset enum.
const (
	DateRangePresetLast7Days         = "last7Days"
	DateRangePresetLastCalendarMonth = "lastCalendarMonth"
	DateRangePresetCustom            = "custom"
)

// ReadModelFilter declares one query param as a range filter over one of
// this read model's own fields (Field, already the sanitized column name —
// resolved by the mapper, the same treatment ReadModelScopeVia.Collection
// gets). Kind is currently always FilterDateRange; Presets is the closed set
// of named presets this filter accepts, required non-empty for a dateRange
// filter.
type ReadModelFilter struct {
	Param   string   `json:"param"`
	Field   string   `json:"field"`
	Kind    string   `json:"kind"`
	Presets []string `json:"presets,omitempty"`
	// match filters (schema 3.1.0): Mode exact|prefix|contains, Normalize
	// ("" = caseFold), MinPrefixLength in code points (prefix only).
	Mode            string `json:"mode,omitempty"`
	Normalize       string `json:"normalize,omitempty"`
	MinPrefixLength int    `json:"minPrefixLength,omitempty"`
}

// FilterMatch is a searchable field (schema 3.1.0), served from search.db
// by package searchindex.
const FilterMatch = "match"

// Reactor maps events to a command on another aggregate — the automation
// shape. The target id is derived from the source event so that delivery
// being at-least-once cannot produce the reaction twice.
type Reactor struct {
	// Name is the file basename and the durable checkpoint suffix.
	Name string `json:"name"`
	// On lists the event types that trigger it.
	On []string `json:"on"`
	// Aggregate and Command name what it dispatches.
	Aggregate string `json:"aggregate"`
	Command   string `json:"command"`
	// IDField names the triggering event's field whose value is the target
	// stream's id (eventmodelschema 5.0.0 targetIdField): the same stream a
	// command sent directly with that id reaches. Nothing else is derived,
	// so a redelivery reaches the same stream, where the runtime's applied-
	// command check skips the repeat.
	IDField string `json:"idField"`
	// ForEach (eventmodelschema 6.5.0) sends the command once per matching
	// row, and IDField is then a field of the row.
	ForEach *ForEach `json:"forEach,omitempty"`
}

// ForEach is which rows a reactor sends its command for. The reactor makes
// the rows itself, from the events and by the rules of Rows, never reading
// the read model, which lags.
type ForEach struct {
	Collection string       `json:"collection"`
	Match      []FieldMatch `json:"match"`
	// FromRow and FromEvent are the command's fields, by where each comes from.
	FromRow   []string  `json:"fromRow"`
	FromEvent []string  `json:"fromEvent"`
	Rows      ReadModel `json:"rows"`
}

// FieldMatch is a row's field and the triggering event's field it must equal.
type FieldMatch struct {
	Row   string `json:"row"`
	Event string `json:"event"`
}

// File is one generated source file.
type File struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Kind is what the file declares, matching functions.Kind values, so a
	// caller can pick the right dry-run mode without re-parsing.
	Kind string `json:"kind"`
}

var schemaTypes = map[string]bool{
	"text": true, "number": true, "bool": true, "date": true, "json": true,
}

// Validate reports every problem with the model at once. Generating from a
// model that cannot work produces files that fail at save time with an error
// about the generated code, which points at the generator rather than at the
// description that caused it.
//
// It is a HARD gate, shared by the wizard and the importer, so it reports
// only what makes generation impossible. Things that are merely unfinished —
// an event whose payload nobody specified, a command needing an outcome
// rule — are Warnings, because a schema document routinely carries neither
// and refusing those would make real documents unimportable.
func (d Domain) Validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !identifier.MatchString(d.Aggregate) {
		add("aggregate name %q must be a letter followed by letters, digits or underscores", d.Aggregate)
	}
	if len(d.Commands) == 0 {
		add("declare at least one command: an aggregate that accepts nothing can never produce an event")
	}

	seenCmd, seenEvent := map[string]bool{}, map[string]bool{}
	for i, c := range d.Commands {
		if !identifier.MatchString(c.Name) {
			add("command %d: name %q must be a letter followed by letters, digits or underscores", i+1, c.Name)
		}
		if seenCmd[c.Name] {
			add("command %q is declared twice", c.Name)
		}
		seenCmd[c.Name] = true
		if len(c.Events) == 0 {
			add("command %q records no event; a command that changes nothing is a query", c.Name)
		}
		for _, e := range c.Events {
			if !identifier.MatchString(e.Name) {
				add("command %q: event name %q must be a letter followed by letters, digits or underscores", c.Name, e.Name)
			}
			seenEvent[e.Name] = true
			for _, f := range e.Fields {
				if !identifier.MatchString(f.Name) {
					add("command %q, event %q: field name %q is not a valid identifier", c.Name, e.Name, f.Name)
				}
				if !schemaTypes[f.Type] {
					add("command %q, event %q: field %q has type %q; use text, number, bool, date or json",
						c.Name, e.Name, f.Name, f.Type)
				}
			}
		}
		if c.Once && c.RequiresExisting {
			add("command %q cannot be both the create and require an existing aggregate", c.Name)
		}
		for _, f := range c.Fields {
			if !identifier.MatchString(f.Name) {
				add("command %q: field name %q is not a valid identifier", c.Name, f.Name)
			}
			if !schemaTypes[f.Type] {
				add("command %q: field %q has type %q; use text, number, bool, date or json", c.Name, f.Name, f.Type)
			}
		}
	}
	// Several commands may begin a stream (hub QUESTIONS L16, 2026-11-18): each
	// is refused as "already exists" once any event is on it, so whichever
	// comes first begins it and the rest are refused (an effect's answer and
	// give-up: a call has exactly one outcome).

	// NOTE: an event produced by more than one command is NOT an error. A
	// schema document may legitimately reference one event id from several
	// slices, and refusing that would make a well-formed document
	// unimportable for what would look like a generator bug.

	allCollections := map[string]bool{}
	for _, rm := range d.ReadModels {
		allCollections[rm.Collection] = true
	}
	seenCollection := map[string]bool{}
	for _, rm := range d.ReadModels {
		validateItemRows(rm, allCollections, add)
		if !identifier.MatchString(rm.Collection) {
			add("read model collection %q must be a letter followed by letters, digits or underscores", rm.Collection)
		}
		if seenCollection[rm.Collection] {
			add("read model collection %q is declared twice", rm.Collection)
		}
		seenCollection[rm.Collection] = true
		if !identifier.MatchString(rm.Key) {
			add("read model %q: key %q is not a valid field name", rm.Collection, rm.Key)
		}
		for _, f := range rm.Fields {
			if !identifier.MatchString(f.Name) {
				add("read model %q: field name %q is not a valid identifier", rm.Collection, f.Name)
			}
			if !schemaTypes[f.Type] {
				add("read model %q: field %q has type %q; use text, number, bool, date or json", rm.Collection, f.Name, f.Type)
			}
			if dv := f.Derivation; dv != nil {
				switch dv.Kind {
				case DerivationSumOfItems: // validateItemRows
				case DerivationByEvent:
					if len(dv.Values) == 0 {
						add("read model %q: field %q is a byEvent derivation but names no event", rm.Collection, f.Name)
					}
					for ev, v := range dv.Values {
						if want := literalType(v); want != f.Type {
							add("read model %q: field %q (%s) is given a %s value on %s", rm.Collection, f.Name, f.Type, want, ev)
						}
					}
				case DerivationToggle:
					if len(dv.OnEventIDs) == 0 || len(dv.OffEventIDs) == 0 {
						add("read model %q: field %q is a toggle derivation but is missing onEventIds/offEventIds",
							rm.Collection, f.Name)
					}
				case DerivationCount:
					if len(dv.IncrementOnEventIDs) == 0 {
						add("read model %q: field %q is a count derivation but declares no incrementOnEventIds",
							rm.Collection, f.Name)
					}
				case DerivationSum:
					if len(dv.AddOnEventIDs) == 0 || dv.AmountField == "" {
						add("read model %q: field %q is a sum derivation but is missing addOnEventIds/amountField",
							rm.Collection, f.Name)
					}
				case DerivationGroupBy:
					if dv.GroupByField == "" {
						add("read model %q: field %q is a groupBy derivation but is missing groupByField",
							rm.Collection, f.Name)
					}
					if len(f.Subfields) == 0 {
						add("read model %q: field %q is a groupBy derivation but declares no subfields",
							rm.Collection, f.Name)
					}
					for _, sf := range f.Subfields {
						if !identifier.MatchString(sf.Name) {
							add("read model %q: field %q subfield name %q is not a valid identifier",
								rm.Collection, f.Name, sf.Name)
						}
						if !schemaTypes[sf.Type] {
							add("read model %q: field %q subfield %q has type %q; use text, number, bool, date or json",
								rm.Collection, f.Name, sf.Name, sf.Type)
						}
						if sdv := sf.Derivation; sdv != nil {
							switch sdv.Kind {
							case DerivationToggle:
								add("read model %q: field %q groupBy subfield %q is a toggle derivation, "+
									"which is not supported inside groupBy — only count/sum subfields are",
									rm.Collection, f.Name, sf.Name)
							case DerivationCount:
								if len(sdv.IncrementOnEventIDs) == 0 {
									add("read model %q: field %q groupBy subfield %q is a count derivation but declares no incrementOnEventIds",
										rm.Collection, f.Name, sf.Name)
								}
							case DerivationSum:
								if len(sdv.AddOnEventIDs) == 0 || sdv.AmountField == "" {
									add("read model %q: field %q groupBy subfield %q is a sum derivation but is missing addOnEventIds/amountField",
										rm.Collection, f.Name, sf.Name)
								}
							default:
								add("read model %q: field %q groupBy subfield %q has derivation kind %q; use toggle, count or sum",
									rm.Collection, f.Name, sf.Name, sdv.Kind)
							}
						}
					}
				default:
					add("read model %q: field %q has derivation kind %q; use toggle, count, sum, groupBy, byEvent or sumOfItems",
						rm.Collection, f.Name, dv.Kind)
				}
			}
		}
		for _, sc := range rm.Scopes {
			if sc.Param == "" {
				add("read model %q: a scope is missing its param name", rm.Collection)
			}
			if sc.Via.Collection == "" || sc.Via.MatchParamTo == "" || sc.Via.SelectField == "" || sc.Via.FilterLocalField == "" {
				add("read model %q: scope %q is missing one of via.collection/matchParamTo/selectField/filterLocalField",
					rm.Collection, sc.Param)
			}
		}
		fieldNames := map[string]bool{}
		for _, f := range rm.Fields {
			fieldNames[f.Name] = true
		}
		for _, filt := range rm.Filters {
			if filt.Param == "" {
				add("read model %q: a filter is missing its param name", rm.Collection)
			}
			switch filt.Kind {
			case FilterMatch:
				if !fieldNames[filt.Field] {
					add("read model %q: match filter %q names field %q, which is not one of this read model's own fields",
						rm.Collection, filt.Param, filt.Field)
				}
				switch filt.Mode {
				case "exact", "prefix", "contains":
				default:
					add("read model %q: match filter %q has mode %q; want exact, prefix or contains", rm.Collection, filt.Param, filt.Mode)
				}
			case FilterDateRange:
				if filt.Field == "" {
					add("read model %q: filter %q is missing its field name", rm.Collection, filt.Param)
				} else if !fieldNames[filt.Field] {
					add("read model %q: filter %q names field %q, which is not one of this read model's own fields",
						rm.Collection, filt.Param, filt.Field)
				}
				if len(filt.Presets) == 0 {
					add("read model %q: filter %q is a dateRange filter but declares no presets",
						rm.Collection, filt.Param)
				}
				for _, p := range filt.Presets {
					switch p {
					case DateRangePresetLast7Days, DateRangePresetLastCalendarMonth, DateRangePresetCustom:
					default:
						add("read model %q: filter %q declares unknown preset %q; use last7Days, lastCalendarMonth or custom",
							rm.Collection, filt.Param, p)
					}
				}
			default:
				add("read model %q: filter %q has kind %q; only dateRange is supported",
					rm.Collection, filt.Param, filt.Kind)
			}
		}
		// NOTE: a read model listening for an event no command here produces
		// is NOT an error. The schema gives read models no aggregate at all,
		// deliberately — they are cross-cutting, and one routinely folds
		// events from several aggregates. Refusing that would make a
		// well-formed document unimportable. It IS reported by Warnings,
		// because it is also what a typo looks like.
	}

	seenReactor := map[string]bool{}
	for _, r := range d.Reactors {
		if !identifier.MatchString(r.Name) {
			add("reactor name %q must be a letter followed by letters, digits or underscores", r.Name)
		}
		if seenReactor[r.Name] {
			add("reactor %q is declared twice", r.Name)
		}
		seenReactor[r.Name] = true
		if len(r.On) == 0 {
			add("reactor %q declares no trigger events, so it can never fire", r.Name)
		}
		if !identifier.MatchString(r.Aggregate) {
			add("reactor %q: target aggregate %q is not a valid name", r.Name, r.Aggregate)
		}
		if !identifier.MatchString(r.Command) {
			add("reactor %q: target command %q is not a valid name", r.Name, r.Command)
		}
	}

	d.checkRefusals(add)
	d.checkOutcomes(add)

	if len(problems) > 0 {
		return fmt.Errorf("scaffold: %s", strings.Join(problems, "; "))
	}
	return nil
}

// Warnings reports what is UNFINISHED rather than broken — the things a
// generated slice will run with but an author still has to decide.
//
// They are warnings, not errors, because Validate is a hard gate the wizard
// shares and because a schema document routinely specifies neither payloads
// nor outcome rules; refusing those would make real documents unimportable.
// They are reported at all because burying an unfinished rule in a generated
// comment is how it stays unfinished.
func (d Domain) Warnings() []string {
	var out []string
	for _, c := range d.Commands {
		for _, e := range c.Events {
			// "carries nothing" and "nobody said what it carries" must not
			// look alike — an explicit NoFields is what tells them apart
			if len(e.Fields) == 0 && !e.NoFields {
				out = append(out, fmt.Sprintf(
					"event %q of command %q does not say what its payload is: declare fields, or mark it as carrying none",
					e.Name, c.Name))
			}
		}
		// declared outcomes choose among the events (the generated code
		// writes them, as it does for JS below), so only a command without
		// them leaves a rule to write
		if len(c.Events) > 1 && len(c.Outcomes) == 0 {
			names := make([]string, 0, len(c.Events))
			for _, e := range c.Events {
				names = append(names, e.Name)
			}
			out = append(out, fmt.Sprintf(
				"command %q can result in %d different events (%s) and needs an outcome rule written in decide(); the generated code returns the first",
				c.Name, len(c.Events), strings.Join(names, ", ")))
		}
		// declared outcomes are the only way the generated code records an
		// event, so one no outcome names is never recorded (hub LATER: v0.38.0
		// warned only for a command declaring no outcomes, and the payments
		// scratch model with two of its outcomes removed passed in silence)
		if len(c.Outcomes) > 0 {
			named := map[string]bool{}
			for _, o := range c.Outcomes {
				for _, e := range o.Events {
					named[e] = true
				}
			}
			var unnamed []string
			for _, e := range c.Events {
				if !named[e.Name] {
					unnamed = append(unnamed, e.Name)
				}
			}
			if len(unnamed) > 0 {
				out = append(out, fmt.Sprintf(
					"command %q declares outcomes, but none names %s: the generated code never records it; name it in an outcome, or take it off the command",
					c.Name, strings.Join(unnamed, ", ")))
			}
		}
	}

	// a projection over events this aggregate does not produce is legitimate
	// (read models are cross-cutting) and is also what a typo looks like, so
	// it is named rather than refused or ignored
	produced := map[string]bool{}
	for _, n := range d.Events() {
		produced[n] = true
	}
	for _, rm := range d.ReadModels {
		for _, on := range rm.On {
			if !produced[on] {
				out = append(out, fmt.Sprintf(
					"read model %q listens for %q, which no command of %q produces: intended if it folds another aggregate's events, a typo otherwise",
					rm.Collection, on, d.Aggregate))
			}
		}
	}

	// Go-specific, but folded in here rather than a separate GoWarnings:
	// the underlying ambiguity (one field name, two declared types) is a
	// property of the model, not of which language is generated.
	out = append(out, d.fieldTypeConflictWarnings()...)

	return out
}

// Events returns every event the commands may produce, flattened across
// commands in declaration order and de-duplicated. It feeds //@handles and a
// projection's default trigger list, where flattening is all that is wanted.
func (d Domain) Events() []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range d.allEvents() {
		if seen[e.Name] {
			continue
		}
		seen[e.Name] = true
		out = append(out, e.Name)
	}
	return out
}

// allEvents is every event of the aggregate: those its commands produce,
// then those it only folds (Folds).
func (d Domain) allEvents() []Event {
	var out []Event
	for _, c := range d.Commands {
		out = append(out, c.Events...)
	}
	return append(out, d.Folds...)
}

// Generate produces the slice's files. The caller saves them through the
// ordinary function-file API, so they go through the same load check, the
// same dry run and the same maintenance barrier as hand-written code —
// generated code gets no shortcut.
//
// A domain with personal-data fields is refused: the JS target has no
// encryption yet, and writing those fields as plain columns would imply a
// protection that doesn't exist. Use GenerateGo for such a domain.
func (d Domain) Generate() ([]File, error) {
	if pii := d.PIIFields(); len(pii) > 0 {
		return nil, fmt.Errorf("aggregate %q has personal-data (pii) fields %s; the JS target cannot encrypt them yet "+
			"— generate Go (--lang go) instead", d.Aggregate, strings.Join(pii, ", "))
	}
	return d.generateJS()
}

// GenerateForDryRun is Generate without the personal-data refusal, for
// scenario verification only: a scenario's values are the document's own
// example data, decided in a throwaway store, so pii fields are carried as
// plain fields there. Never save its output as functions.
func (d Domain) GenerateForDryRun() ([]File, error) {
	return d.generateJS()
}

// PIIFields names the domain's personal-data fields, "Owner.field", sorted.
func (d Domain) PIIFields() []string {
	var out []string
	add := func(owner string, fs []Field) {
		for _, f := range fs {
			if f.PII {
				out = append(out, owner+"."+f.Name)
			}
		}
	}
	for _, c := range d.Commands {
		add(c.Name, c.Fields)
		for _, e := range c.Events {
			add(e.Name, e.Fields)
		}
	}
	for _, rm := range d.ReadModels {
		add(rm.Collection, rm.Fields)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (d Domain) generateJS() ([]File, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	files := []File{{
		Name:   d.Aggregate + ".js",
		Source: d.decider(),
		Kind:   "decider",
	}}
	if len(d.Hooks()) > 0 {
		files = append(files, File{Name: d.HandFile() + ".example", Source: d.jsHandExample(), Kind: "example"})
	}
	for _, rm := range d.ReadModels {
		if rm.Hand {
			files = append(files, File{Name: rm.Collection + ".js.example", Source: handProjectionNote(rm, "//", rm.Collection+".js") + d.projection(rm), Kind: "example"})
			continue
		}
		files = append(files, File{
			Name:   rm.Collection + ".js",
			Source: d.projection(rm),
			Kind:   "projection",
		})
	}
	for _, r := range d.Reactors {
		files = append(files, File{
			Name:   r.Name + ".js",
			Source: d.reactor(r),
			Kind:   "reactor",
		})
	}
	return files, nil
}

func (d Domain) decider() string {
	var b strings.Builder
	events := d.Events()

	fmt.Fprintf(&b, "//@trigger decider %s\n", d.Aggregate)
	if hooks := d.Hooks(); len(hooks) > 0 {
		// hand-written outcome hooks (schema 3.12.0 "hand", 3.13.0 repeated),
		// loaded from the companion file into this decider's own VM; the
		// decider doesn't load until every one is defined
		fmt.Fprintf(&b, "//@hand %s\n", d.HandFile())
		fmt.Fprintf(&b, "//@hooks %s\n", strings.Join(hooks, " "))
	}
	fmt.Fprintf(&b, "//@handles %s\n", strings.Join(events, " "))
	fmt.Fprintf(&b, "//@commands %s\n", strings.Join(commandNames(d.Commands), " "))
	// //@produces records WHICH command appends WHICH events. //@commands
	// and //@handles each name one side and nothing joins a pair, so
	// without this an export has to give every slice the aggregate's whole
	// event set — the model knows the association, so it declares it.
	for _, c := range d.Commands {
		names := make([]string, 0, len(c.Events))
		for _, e := range c.Events {
			names = append(names, e.Name)
		}
		fmt.Fprintf(&b, "//@produces %s %s\n", c.Name, strings.Join(names, " "))
	}
	continues, carries := d.continuations()
	for _, c := range sortedNames(continues) {
		fmt.Fprintf(&b, "//@continues %s %s\n", c, continues[c])
	}
	for _, e := range sortedNames(carries) {
		fmt.Fprintf(&b, "//@carriesTo %s %s\n", e, carries[e])
	}
	if len(continues) > 0 {
		fmt.Fprintf(&b, "//@stateVersion %s\n", stateVersionMark)
	}
	// //@authorize carries who may send a command into the running server,
	// which enforces it at its gateway; a command the model declares
	// nothing for gets no line and is checked as before (not at all)
	for _, c := range d.Commands {
		if c.Authorize == nil || !c.Authorize.Declares() {
			continue
		}
		policy, err := c.Authorize.Encode()
		if err != nil {
			// a Policy is plain strings, slices and a JSON value from the
			// document itself: this cannot fail for anything the importer
			// built, so a failure is a programming error, said in the file
			panic(fmt.Sprintf("scaffold: encoding the policy of %s: %v", c.Name, err))
		}
		fmt.Fprintf(&b, "//@authorize %s %s\n", c.Name, policy)
	}
	for _, c := range d.Commands {
		if c.Request == nil || !c.Request.Asks() {
			continue
		}
		says, err := c.Request.Encode()
		if err != nil {
			panic(fmt.Sprintf("scaffold: encoding what %s must carry: %v", c.Name, err)) // plain strings
		}
		fmt.Fprintf(&b, "//@request %s %s\n", c.Name, says)
	}
	b.WriteString("//\n")
	fmt.Fprintf(&b, "// %s — generated slice. The shape is right; the RULES are yours:\n", d.Aggregate)
	b.WriteString("// the checks below are the ones that can be derived from a description\n")
	b.WriteString("// (does it exist, does it exist already). Everything that makes this\n")
	b.WriteString("// domain rather than any other goes in decide().\n")
	b.WriteString("//\n")
	b.WriteString("// Dry-run this against real history before saving.\n\n")

	endsForGood := d.endsForGood()
	if endsForGood {
		b.WriteString("function initialState() {\n  return { exists: false, ended: false };\n}\n\n")
	} else {
		b.WriteString("function initialState() {\n  return { exists: false };\n}\n\n")
	}

	if d.hasRefusals() {
		b.WriteString(jsRefusalHelpers)
	}
	decide := b.Len()
	b.WriteString("function decide(command, state) {\n")
	b.WriteString("  switch (command.name) {\n")
	for _, c := range d.Commands {
		fmt.Fprintf(&b, "    case '%s':\n", c.Name)
		if c.Once {
			fmt.Fprintf(&b, "      if (state.exists) { throw new Error('%s'); }\n", decider.AlreadyExistsMessage(d.Aggregate))
		}
		if d.RefusesToBeginAgain(c) {
			fmt.Fprintf(&b, "      if (state.ended) { throw new Error('%s'); }\n", decider.EndedMessage(d.Aggregate))
		}
		if c.RequiresExisting {
			fmt.Fprintf(&b, "      if (!state.exists) { throw new Error('%s'); }\n", decider.DoesNotExistMessage(d.Aggregate))
		}
		writeJSOwnership(&b, c)
		writeJSRefusals(&b, c)
		if len(c.Outcomes) > 0 {
			writeJSOutcomes(&b, c)
			continue
		}
		// More than one possible event means the description said WHAT can
		// result, not WHICH applies. The generator must not invent the rule:
		// it returns the first and says so, and Warnings() counts it so the
		// gap is named somewhere an operator will actually look.
		if len(c.Events) > 1 {
			names := make([]string, 0, len(c.Events))
			for _, e := range c.Events {
				names = append(names, e.Name)
			}
			b.WriteString("      // THIS COMMAND CAN RESULT IN MORE THAN ONE EVENT:\n")
			fmt.Fprintf(&b, "      //   %s\n", strings.Join(names, ", "))
			b.WriteString("      // Which one applies is the domain rule, and only you can write it.\n")
			b.WriteString("      // The line below returns the first as a placeholder so the slice\n")
			b.WriteString("      // runs; replace it with the real decision.\n")
		}
		e := c.Events[0]
		fmt.Fprintf(&b, "      return [{ type: '%s', data: %s }];\n", e.Name, payloadLiteral(e.Fields))
	}
	b.WriteString("    default:\n")
	b.WriteString("      throw new Error('unknown command: ' + command.name);\n")
	b.WriteString("  }\n}\n\n")

	evolve := b.Len()
	b.WriteString("// Evolve folds an event into state. It must never throw and never\n")
	b.WriteString("// reject: it replays history, including events written by code older\n")
	b.WriteString("// than this file.\n")
	b.WriteString("function evolve(state, event) {\n")
	b.WriteString("  switch (event.type) {\n")
	for _, name := range events {
		fmt.Fprintf(&b, "    case '%s':\n", name)
		// endsStream events (an unassign, a removal) reset exists instead of
		// setting it -- otherwise the generic fold only ever sets state and
		// never retracts it, permanently blocking a later create-shaped
		// command on the same stream once it has ever fired once.
		// Where a create may not begin again, the end also sets ended, which
		// that create refuses.
		existsAfter := "true"
		if d.eventEndsStream(name) {
			existsAfter = "false"
			if endsForGood {
				existsAfter = "false, ended: true"
			}
		}
		fmt.Fprintf(&b, "      return Object.assign({}, state, event.data, { exists: %s });\n", existsAfter)
	}
	b.WriteString("    default:\n      return state;\n")
	b.WriteString("  }\n}\n")
	src := b.String()
	return markStateVersion(src, src[strings.Index(src[:decide], "function initialState"):decide], src[evolve:])
}

// projection is the JS projection for rm. With a rowKeyField (schema
// 3.14.0) every place it keys a row by the event's stream keys it by that
// field of the event instead: within a projection, event.aggregateId is
// only ever a row key (count and sum derivations key by their own field).
func (d Domain) projection(rm ReadModel) string {
	if rm.RowsPerListItem != nil {
		return d.itemRowsProjection(rm)
	}
	src := d.projectionBody(rm)
	if values := byEventValues(rm); len(values) > 0 {
		// byEvent (schema 3.16.0): on top of an event's own row op, the
		// fields it sets to a literal
		literal, _ := json.Marshal(values)
		removals, _ := json.Marshal(append([]string{}, rm.RemovedBy...))
		src = strings.Replace(src, "function project(event) {", "function projectEvent(event) {", 1) + fmt.Sprintf(`
// byEvent (schema 3.16.0): a field set to a literal per event; an event not
// named leaves it as it was. Applied after the event's own row op.
const byEventValues = %s;
function project(event) {
  var ops = projectEvent(event);
  var values = byEventValues[event.type];
  if (!values || %s.includes(event.type)) { return ops; }
  ops = ops === undefined || ops === null ? [] : (Array.isArray(ops) ? ops : [ops]);
  return ops.concat([{ upsert: { key: event.aggregateId, fields: values } }]);
}
`, literal, removals)
	}
	if len(rm.RowKeyField) == 0 {
		return src
	}
	if len(rm.RowKeyField) > 1 {
		fields, _ := json.Marshal(rm.RowKeyField)
		return strings.ReplaceAll(src, "event.aggregateId", "rowKeyOf(event)") + fmt.Sprintf(`
// rowKeyField (schema 6.7.0): several fields of each event name the row it
// updates, joined so that two different sets of values never make one key.
// An event without one of them can name no row, so it stops the projection
// loudly.
function rowKeyOf(event) {
  return %s.map(function (name) {
    var part = (event.data || {})[name];
    if (part === undefined || part === null || part === '') {
      throw new Error('event ' + event.type + ' carries no ' + name + ' to key its row');
    }
    return String(part).replace(/%%/g, '%%25').replace(/:/g, '%%3A');
  }).join(':');
}
`, fields)
	}
	field, _ := json.Marshal(rm.RowKeyField[0])
	return strings.ReplaceAll(src, "event.aggregateId", "rowKeyOf(event)") + fmt.Sprintf(`
// rowKeyField (schema 3.14.0): each event names the row it updates. An
// event without it can name no row, so it stops the projection loudly
// rather than write one keyed by nothing.
function rowKeyOf(event) {
  var key = (event.data || {})[%[1]s];
  if (key === undefined || key === null || key === '') {
    throw new Error('event ' + event.type + ' carries no ' + %[1]s + ' to key its row');
  }
  return String(key);
}
`, field)
}

func (d Domain) projectionBody(rm ReadModel) string {
	on := rm.On
	if len(on) == 0 {
		on = d.Events()
	}

	// the key column always exists, whether or not it was listed
	fields := make([]Field, 0, len(rm.Fields)+1)
	fields = append(fields, Field{Name: rm.Key, Type: "text"})
	for _, f := range rm.Fields {
		if f.Name != rm.Key {
			fields = append(fields, f)
		}
	}
	columns := make([]string, 0, len(fields))
	for _, f := range fields {
		columns = append(columns, f.Name+":"+f.Type)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "//@trigger projection %s on %s\n", rm.Collection, strings.Join(on, " "))
	fmt.Fprintf(&b, "//@schema %s %s\n", rm.Collection, strings.Join(columns, " "))
	fmt.Fprintf(&b, "//@key %s\n", rm.Key)
	if rule, ok := d.readRule(rm); ok {
		b.WriteString("// Who may read it (requiredRole 2.7.0, selfAccess 3.2.0, grantsAccess 3.8.0),\n")
		b.WriteString("// enforced by PocketBase on every list, view and realtime subscription. The\n")
		b.WriteString("// caller's role and subject id are fields of their auth record, which users\n")
		b.WriteString("// can't set on themselves (--cqrsRoleField, --cqrsSubjectField).\n")
		if rm.SelfAccess != nil && rm.SelfAccess.Param != "" {
			fmt.Fprintf(&b, "// %q narrows a caller to their own rows: filter %s = @request.auth.%s.\n",
				rm.SelfAccess.Param, rm.SelfAccess.SubjectField, authField(d.SubjectField, "id"))
		}
		fmt.Fprintf(&b, "//@rule %s %s\n", rm.Collection, rule)
	}
	b.WriteString("//\n")

	derived, order := collectDerivedActions(rm.Fields, rm.Key)
	if len(derived) == 0 {
		// kept byte-for-byte unchanged from before derivations existed, so a read
		// model with no derived fields regenerates identically.
		fmt.Fprintf(&b, "// One row per %s stream, keyed by the aggregate id.\n", d.Aggregate)
		b.WriteString("//\n")
		b.WriteString("// project() returns ROW OPS — {upsert: {key, fields}} or {delete: key}.\n")
		b.WriteString("// A plain object is not an op and is discarded, so a projection that\n")
		b.WriteString("// returns rows directly writes nothing. Upserts merge, so each event\n")
		b.WriteString("// contributes the fields it knows about.\n\n")

		b.WriteString("function project(event) {\n")
		writeJSRemoval(&b, rm)
		fmt.Fprintf(&b, "  const fields = { %s: event.aggregateId };\n", rm.Key)
		b.WriteString("  for (const name of Object.keys(event.data || {})) {\n")
		fmt.Fprintf(&b, "    if (%s.includes(name)) { fields[name] = event.data[name]; }\n", columnNamesLiteral(fields, rm.Key))
		b.WriteString("  }\n")
		fmt.Fprintf(&b, "  return [{ upsert: { key: event.aggregateId, fields: fields } }];\n")
		b.WriteString("}\n")
		writeJSProjectionScopes(&b, rm)
		return b.String()
	}

	// At least one field is a fold over named events (a toggle, a
	// count or a sum) rather than a same-named payload copy. Those trigger
	// events are pulled OUT of the generic merge entirely and routed to
	// their own op instead — an event that feeds a derived field is treated
	// as a derivation trigger only, never also merged generically, the same
	// simplification scaffold_go.go's projectionGo makes.
	mergeEvents := subtractStrings(on, derived)
	// a toggle's events are on the row's own stream, so they merge their
	// fields too (dotnetcqrs seeds them); count/sum/groupBy drivers are
	// another stream's, keyed by their own field, and don't
	seeds := toggleEvents(derived)
	plainFields := make([]Field, 0, len(fields))
	for _, f := range fields {
		if f.Derivation == nil {
			plainFields = append(plainFields, f)
		}
	}

	b.WriteString("// project() returns ROW OPS — {upsert: {key, fields}}, {delete: key} or\n")
	b.WriteString("// {increment: {key, field, delta}}. A plain object is not an op and is\n")
	b.WriteString("// discarded, so a projection that returns rows directly writes nothing.\n")
	b.WriteString("// Upserts merge; increment adds delta to the field's running value — the\n")
	b.WriteString("// host does that accumulation, so this file never reads its own row back\n")
	b.WriteString("// (which a fixture verify run could not answer honestly anyway).\n\n")

	b.WriteString("function project(event) {\n")
	writeJSRemoval(&b, rm)
	b.WriteString("  switch (event.type) {\n")
	if len(mergeEvents) > 0 {
		for _, e := range mergeEvents {
			fmt.Fprintf(&b, "    case '%s':\n", e)
		}
		b.WriteString("      return applyMerge(event);\n")
	}
	for _, evName := range order {
		ops := make([]string, 0, len(derived[evName])+1)
		if seeds[evName] {
			ops = append(ops, "applyMerge(event)")
		}
		for _, a := range derived[evName] {
			ops = append(ops, jsDerivedOp(a))
		}
		fmt.Fprintf(&b, "    case '%s':\n", evName)
		if len(ops) == 1 {
			fmt.Fprintf(&b, "      return %s;\n", ops[0])
		} else {
			b.WriteString("      return [\n")
			for _, op := range ops {
				fmt.Fprintf(&b, "        %s,\n", op)
			}
			b.WriteString("      ];\n")
		}
	}
	b.WriteString("    default:\n      return;\n")
	b.WriteString("  }\n}\n\n")

	if len(mergeEvents) > 0 || len(seeds) > 0 {
		b.WriteString("function applyMerge(event) {\n")
		fmt.Fprintf(&b, "  const fields = { %s: event.aggregateId };\n", rm.Key)
		b.WriteString("  for (const name of Object.keys(event.data || {})) {\n")
		fmt.Fprintf(&b, "    if (%s.includes(name)) { fields[name] = event.data[name]; }\n", columnNamesLiteral(plainFields, rm.Key))
		b.WriteString("  }\n")
		b.WriteString("  return { upsert: { key: event.aggregateId, fields: fields } };\n")
		b.WriteString("}\n\n")
	}

	writeJSProjectionScopes(&b, rm)
	return b.String()
}

// jsDerivedOp renders one derivedAction (scaffold_go.go's shared, kind-
// resolved event effect) as the JS op literal project()'s switch returns.
// Toggle events are always on the read model's own stream (the eventmodel-
// schema fieldDerivation shape), so they key off event.aggregateId; count
// and sum trigger events are usually on a DIFFERENT stream (an assignment
// rolling up onto its team), so they key off the payload field
// rowKeyField names instead — mirroring derivedAction.call()'s Go rendering.
//
// A groupBy-owned subfield renders as its OWN op kind, groupByBump, rather
// than reusing increment or an upsert that reads its own row back: the host
// (functions/projection.go, applying live; functions/dryrun.go, simulating
// in memory for emschema.Verify's isolated scenario checks) does the
// find-or-create-entry-then-bump itself, exactly the reason increment
// exists at all for a plain count/sum — see rowOp's own doc comment in
// projection.go. A read-modify-write written INSIDE project() via pb.query
// would look identical live, but DryRunProjectionOver isolates reads
// specifically so a fixture assertion cannot pass vacuously, and a scenario
// proving two contributing events accumulate onto the same group entry is
// exactly what this feature needs verified.
func jsDerivedOp(a derivedAction) string {
	if a.isGroupBy {
		switch a.kind {
		case DerivationCount:
			return fmt.Sprintf(
				"{ groupByBump: { key: (event.data || {}).%s, field: %q, groupField: %q, groupValue: (event.data || {}).%s, subfield: %q, delta: %d } }",
				a.rowKeyField, a.field, a.groupKeyField, a.groupKeyField, a.subfield, a.delta)
		case DerivationSum:
			sign := "1"
			if a.sign < 0 {
				sign = "-1"
			}
			return fmt.Sprintf(
				"{ groupByBump: { key: (event.data || {}).%s, field: %q, groupField: %q, groupValue: (event.data || {}).%s, subfield: %q, delta: ((event.data || {}).%s || 0) * %s } }",
				a.rowKeyField, a.field, a.groupKeyField, a.groupKeyField, a.subfield, a.amountField, sign)
		default:
			return "null" // unreachable: mapping/Validate reject a groupBy subfield of any other kind
		}
	}
	switch a.kind {
	case DerivationToggle:
		return fmt.Sprintf("{ upsert: { key: event.aggregateId, fields: { %s: %t } } }", a.field, a.boolValue)
	case DerivationCount:
		return fmt.Sprintf("{ increment: { key: (event.data || {}).%s, field: %q, delta: %d } }",
			a.rowKeyField, a.field, a.delta)
	case DerivationSum:
		sign := "1"
		if a.sign < 0 {
			sign = "-1"
		}
		return fmt.Sprintf("{ increment: { key: (event.data || {}).%s, field: %q, delta: ((event.data || {}).%s || 0) * %s } }",
			a.rowKeyField, a.field, a.amountField, sign)
	default:
		return "null" // unreachable: Validate rejects any other kind before generation runs
	}
}

// writeJSProjectionScopes appends one resolve<Param> helper per declared
// scope, independent of whether the read model has any derived fields —
// the JS analogue of scaffold_go.go's writeProjectionScopes. There is no
// generated query API in this stack either (reads go through pb.query's
// PocketBase filter strings, see docs/js-guide.md and the precedent in
// examples/pb_functions/orders_by_customer.js): this resolves the
// resolution half of the semi-join — the set of via-model values in scope —
// and leaves building the actual local IN-filter to the caller. The via
// collection is another read model, so project() can't call it (a
// projection reads only its own collections): it is a query-side helper.
func writeJSProjectionScopes(b *strings.Builder, rm ReadModel) {
	for _, sc := range rm.Scopes {
		fmt.Fprintf(b, "// resolve%s resolves the %q scope: %s on %q selects which\n",
			ExportName(sc.Param), sc.Param, sc.Via.MatchParamTo, sc.Via.Collection)
		fmt.Fprintf(b, "// %s values are in scope for a given %s. Build your own %q-IN-(...)\n",
			sc.Via.SelectField, sc.Param, sc.Via.FilterLocalField)
		b.WriteString("// filter from the returned values.\n")
		fmt.Fprintf(b, "function resolve%s(value) {\n", ExportName(sc.Param))
		fmt.Fprintf(b, "  var rows = pb.query(%q, %q + value + %q, 500) || [];\n",
			sc.Via.Collection, sc.Via.MatchParamTo+" = '", "'")
		b.WriteString("  var out = [];\n")
		b.WriteString("  for (var i = 0; i < rows.length; i++) {\n")
		fmt.Fprintf(b, "    out.push(rows[i].%s);\n", sc.Via.SelectField)
		b.WriteString("  }\n")
		b.WriteString("  return out;\n")
		b.WriteString("}\n\n")
	}
}

func (d Domain) reactor(r Reactor) string {
	if r.ForEach != nil {
		return d.forEachReactor(r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "//@trigger reactor %s\n", strings.Join(r.On, " "))
	fmt.Fprintf(&b, "//@dispatches %s/%s\n", r.Aggregate, r.Command)
	fmt.Fprintf(&b, "//@target %s\n", r.IDField)
	b.WriteString("//\n")
	fmt.Fprintf(&b, "// %s — generated automation: %s's events become %s commands\n",
		r.Name, d.Aggregate, r.Aggregate)
	fmt.Fprintf(&b, "// on %s.\n", r.Aggregate)
	b.WriteString("//\n")
	b.WriteString("// reactTo() RETURNS dispatch descriptors; the host sends them through the\n")
	b.WriteString("// decider registry, so a reaction is a COMMAND that can be refused —\n")
	b.WriteString("// never a direct append.\n")
	b.WriteString("//\n")
	fmt.Fprintf(&b, "// The command goes to the %s stream named by the event's %s\n", r.Aggregate, r.IDField)
	b.WriteString("// (the model's targetIdField). Delivery is at-least-once; a redelivery\n")
	b.WriteString("// reaches the same stream, and the runtime skips a reaction already applied.\n\n")

	b.WriteString("function reactTo(event) {\n")
	b.WriteString("  return [{\n")
	fmt.Fprintf(&b, "    aggregate: '%s',\n", r.Aggregate)
	fmt.Fprintf(&b, "    id: event.data[%q],\n", r.IDField)
	fmt.Fprintf(&b, "    command: '%s',\n", r.Command)
	b.WriteString("    payload: Object.assign({}, event.data)\n")
	b.WriteString("  }];\n")
	b.WriteString("}\n")
	return b.String()
}

// forEachReactor is a reactor with forEach: the read model's own project(),
// which the runtime folds the rows with, and a reactTo that picks the rows
// that match and sends the command for each.
func (d Domain) forEachReactor(r Reactor) string {
	f := r.ForEach
	lit := func(v []string) string {
		out, _ := json.Marshal(append([]string{}, v...))
		return string(out)
	}
	match, _ := json.Marshal(f.Match)
	var b strings.Builder
	fmt.Fprintf(&b, "//@trigger reactor %s\n", strings.Join(r.On, " "))
	fmt.Fprintf(&b, "//@rows %s %s on %s\n", f.Collection, f.Rows.Key, strings.Join(f.Rows.On, " "))
	fmt.Fprintf(&b, "//@dispatches %s/%s\n", r.Aggregate, r.Command)
	b.WriteString("//\n")
	fmt.Fprintf(&b, "// %s — generated automation: one %s command for every matching row\n", r.Name, r.Command)
	fmt.Fprintf(&b, "// of %s (the model's forEach, schema 6.5.0).\n", f.Collection)
	b.WriteString("//\n")
	b.WriteString("// The rows are made from the events before the triggering one, by project()\n")
	fmt.Fprintf(&b, "// below: %s's own rules. The read model itself is never read; it lags.\n", f.Collection)
	b.WriteString("// Each command can be refused on its own and the others still go. Delivery is\n")
	b.WriteString("// at-least-once: a redelivery makes the same rows in the same order, and the\n")
	b.WriteString("// runtime skips a reaction already applied.\n\n")

	fmt.Fprintf(&b, "const match = %s;\n", match)
	fmt.Fprintf(&b, "const fromRow = %s;\n", lit(f.FromRow))
	fmt.Fprintf(&b, "const fromEvent = %s;\n\n", lit(f.FromEvent))
	b.WriteString("function reactTo(event, rows) {\n")
	b.WriteString("  const data = event.data || {};\n")
	b.WriteString("  const unset = (v) => v === undefined || v === null;\n")
	b.WriteString("  return rows.filter((row) => match.every((m) => !unset(data[m.event]) && row[m.row] === data[m.event])).map((row) => {\n")
	b.WriteString("    const payload = {};\n")
	b.WriteString("    for (const name of fromRow) { if (!unset(row[name])) { payload[name] = row[name]; } }\n")
	b.WriteString("    for (const name of fromEvent) { if (data[name] !== undefined) { payload[name] = data[name]; } }\n")
	fmt.Fprintf(&b, "    return { aggregate: '%s', id: row[%q], command: '%s', payload: payload };\n", r.Aggregate, r.IDField, r.Command)
	b.WriteString("  });\n")
	b.WriteString("}\n\n")
	// the projection's code without its directives and header, which are
	// about the collection it would write
	header := true
	for line := range strings.Lines(d.projection(f.Rows)) {
		header = header && (strings.HasPrefix(line, "//") || strings.TrimSpace(line) == "")
		if !header {
			b.WriteString(line)
		}
	}
	return b.String()
}

// handProjectionNote heads a hand projection's .example (schema 3.17.0):
// the generated merge, to start from, since no declaration says the rows.
func handProjectionNote(rm ReadModel, comment, file string) string {
	return fmt.Sprintf("%[1]s %[2]q is built by a hand-written projection (schema 3.17.0 projection: \"hand\"):\n"+
		"%[1]s no declaration says its rows. Copy this to %[3]s and write project(); what\n"+
		"%[1]s follows is only the generated field merge, to start from. Nothing loads this file.\n\n",
		comment, rm.Collection, file)
}

// byEventValues is a read model's byEvent derivations (schema 3.16.0) by
// event: event type -> field -> literal.
func byEventValues(rm ReadModel) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, f := range rm.Fields {
		if f.Derivation == nil || f.Derivation.Kind != DerivationByEvent {
			continue
		}
		for ev, v := range f.Derivation.Values {
			if out[ev] == nil {
				out[ev] = map[string]any{}
			}
			out[ev][f.Name] = v
		}
	}
	return out
}

// writeJSRemoval opens project() with the read model's removals (schema
// 3.9.0): such an event deletes the row it targets, and nothing else.
func writeJSRemoval(b *strings.Builder, rm ReadModel) {
	if len(rm.RemovedBy) == 0 {
		return
	}
	quoted := make([]string, len(rm.RemovedBy))
	for i, e := range rm.RemovedBy {
		quoted[i] = "'" + e + "'"
	}
	fmt.Fprintf(b, "  // removedByEventIds (schema 3.9.0): the row this event targets goes\n")
	fmt.Fprintf(b, "  if ([%s].includes(event.type)) { return [{ delete: event.aggregateId }]; }\n", strings.Join(quoted, ", "))
}

func commandNames(cmds []Command) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, c.Name)
	}
	return out
}

// payloadLiteral builds the object literal a command copies onto its event.
// Fields are taken from the payload by name, so an absent one lands as
// undefined rather than silently as something else.
func payloadLiteral(fields []Field) string {
	if len(fields) == 0 {
		return "{}"
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, fmt.Sprintf("%s: command.payload.%s", f.Name, f.Name))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

// columnNamesLiteral renders the copyable columns as a JS array literal,
// excluding the key (which is set from the aggregate id, not the payload).
func columnNamesLiteral(fields []Field, key string) string {
	names := make([]string, 0, len(fields))
	for _, f := range fields {
		if f.Name != key {
			names = append(names, "'"+f.Name+"'")
		}
	}
	sort.Strings(names)
	return "[" + strings.Join(names, ", ") + "]"
}

// Words is an aggregate name as a generated message writes it: lower-case
// words, so "loanRequest" reads "loan request", as a document's own error
// scenarios say it. An acronym run stays as written ("orderPDF" reads
// "order PDF").
//
// The words live in package decider (AggregateWords), beside the two
// refusals built from them, so the gateway recognizes exactly what this
// package generates (command gateway contract v0.1, G5).
func Words(name string) string { return decider.AggregateWords(name) }

// SanitizeName renders an arbitrary string as a name this package accepts:
// a letter followed by letters, digits or underscores.
//
// It exists for the importer, which receives names from a document that has
// its own, wider, notion of what a name may contain. Sanitizing rather than
// refusing is right here because the alternative is rejecting a valid
// document over a hyphen — but the result is checked by Validate all the
// same, so a string with nothing usable in it still fails loudly rather than
// becoming a silently odd identifier.
func SanitizeName(s string) string {
	var b strings.Builder
	upperNext := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r):
			if upperNext && b.Len() > 0 {
				r = unicode.ToUpper(r)
			}
			b.WriteRune(r)
			upperNext = false
		case unicode.IsDigit(r) || r == '_':
			if b.Len() == 0 {
				continue // an identifier cannot start with a digit
			}
			b.WriteRune(r)
			upperNext = false
		default:
			// a separator joins the next word rather than vanishing, so
			// "order-placed" becomes "orderPlaced" and not "orderplaced"
			upperNext = true
		}
	}
	return b.String()
}
