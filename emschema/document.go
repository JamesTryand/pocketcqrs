// Package emschema reads EventModeling documents — the format defined by
// github.com/jamestryand/eventmodelschema — and maps them onto this
// project's intermediate domain model.
//
// The types below mirror eventmodeling.schema.json as read at v2.5.0,
// "command authorization" (`requiredRole`/`fieldGatedRole`/
// `requiredOwnership`/`scope`), 2026-09-03. A vendored copy of that schema
// and its worked examples lives in testdata/eventmodelschema/, with the
// source commit recorded in PROVENANCE.md.
//
// Two things about the source format shape everything here:
//
//   - It validates STRUCTURE ONLY. There is deliberately no referential
//     integrity check — JSON Schema has no cross-property lookup — so
//     nothing upstream verifies that a swimlaneId, eventId or readModelId
//     resolves. Lint does that here, because an importer that trusted the
//     ids would fail deep inside generation with a confusing error.
//   - Its version string is reported but NOT branched on. Upstream bumped to
//     2.0.0 for the removal of the `translation` pattern, which fixes the
//     signal going forward — but a document written before that bump declares
//     1.x while being a v2 document, indistinguishable by header from a real
//     v1 one. Generation is detected from the document's SHAPE; see
//     checkGeneration.
package emschema

import (
	"encoding/json"
	"fmt"

	"github.com/jamestryand/pocketcqrs/scaffold"
)

// Document is a whole EventModeling model.
//
// swimlanes and slices are ordered arrays because their position carries
// meaning (time flows left to right for slices; swimlane stacking is part of
// the diagram). Everything else is an id-keyed registry, which is what gives
// each element exactly one definition and one identity.
type Document struct {
	Schema                     string               `json:"$schema,omitempty"`
	EventModelingSchemaVersion string               `json:"eventModelingSchemaVersion"`
	ID                         string               `json:"id"`
	Name                       string               `json:"name"`
	Description                string               `json:"description,omitempty"`
	Swimlanes                  []Swimlane           `json:"swimlanes"`
	Chapters                   map[string]Chapter   `json:"chapters,omitempty"`
	ActorLanes                 map[string]Chapter   `json:"actorLanes,omitempty"`
	Events                     map[string]Event     `json:"events,omitempty"`
	Commands                   map[string]Command   `json:"commands,omitempty"`
	ReadModels                 map[string]ReadModel `json:"readModels,omitempty"`
	Screens                    map[string]Screen    `json:"screens,omitempty"`
	Ingresses                  map[string]Ingress   `json:"ingresses,omitempty"`
	Outputs                    map[string]Output    `json:"outputs,omitempty"`
	Automations                map[string]Chapter   `json:"automations,omitempty"`
	Slices                     []Slice              `json:"slices"`
	Hotspots                   map[string]Hotspot   `json:"hotspots,omitempty"`
	Questions                  map[string]Question  `json:"questions,omitempty"`
	DataSubjects               *DataSubjects        `json:"dataSubjects,omitempty"`
	// Expects (schema 6.2.0) is what this system relies on from others, by
	// each one's document id. Read so a document stating it imports; it
	// generates nothing, since an expected event is never this system's own
	// and nothing here can append one. A coordinating document's checker
	// holds it to the other system's document.
	Expects map[string]Expectation `json:"expects,omitempty"`

	// aside is what reading did about the document's questions.
	aside *questionsAside
}

// Expectation (schema 6.2.0) is what one system relies on from another: the
// public events it uses, each with only the fields it reads, as written
// against that system's release WrittenAgainst.
type Expectation struct {
	WrittenAgainst string          `json:"writtenAgainst"`
	Description    string          `json:"description,omitempty"`
	Events         []ExpectedEvent `json:"events"`
}

// ExpectedEvent is one public event an expectation relies on, at its public
// version.
type ExpectedEvent struct {
	Event       string          `json:"event"`
	Version     int             `json:"version"`
	Description string          `json:"description,omitempty"`
	Fields      []ExpectedField `json:"fields"`
}

// ExpectedField is one field relied on: its name and type, and its
// cardinality where it matters.
type ExpectedField struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Cardinality string `json:"cardinality,omitempty"`
	Description string `json:"description,omitempty"`
}

// DataSubjects is the document-wide dataSubjects (schema 3.2.0): rules for
// the runtime's built-in dataSubject aggregate (package pii), which no
// document declares as an aggregate of its own.
type DataSubjects struct {
	Erasure *ErasureAuthorization `json:"erasure,omitempty"`
}

// ErasureAuthorization is dataSubjects.erasure: who may REQUEST a subject's
// erasure (schema 3.7.1). Self lets a caller request their own subject id's
// (resolved through Via when set: the subject ids, KeyField, of the rows
// whose OwnerField is the caller); Roles may request any subject's. It never
// authorises the erasure itself, nor holding or approving a request.
type ErasureAuthorization struct {
	Self  bool                 `json:"self,omitempty"`
	Roles []string             `json:"roles,omitempty"`
	Via   *CommandOwnershipVia `json:"via,omitempty"`
}

// Swimlane is a team or system lane. Organisational, NOT an aggregate —
// deriving an aggregate from one would merge unrelated stream families.
type Swimlane struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"` // team | system
	Description string `json:"description,omitempty"`
}

// Chapter covers the three registries that are just {name, description}:
// chapters, actor lanes and automations. All the automation WIRING lives on
// the slice, not on the automation definition.
type Chapter struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Event is an event definition. Aggregate is optional and the worked example
// deliberately leaves boundary elements untagged.
type Event struct {
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	SwimlaneID  string  `json:"swimlaneId"`
	Aggregate   string  `json:"aggregate,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
	// EndsStream marks an event that closes its own aggregate's stream (an
	// unassign, a removal): folded, it resets the synthesized `Exists` to
	// false instead of true, so a later create-shaped command on the same
	// stream is legal again. Added in schema 2.2.0.
	EndsStream bool `json:"endsStream,omitempty"`
	// Continues and CarriesTo (schema 6.6.0) name the field holding another
	// stream's id: the one this event's stream continues, and the one its
	// closing brings the state forward into (decider.Decider's fields).
	Continues string `json:"continues,omitempty"`
	CarriesTo string `json:"carriesTo,omitempty"`
	// Public (schema 4.2.0) marks the event part of its system's public
	// contract, at a version: what a coordinating document's edge may use.
	// Read so a document carrying it imports (the importer refuses keys it
	// does not read). An export (made from a running catalog) has none to
	// give. Since 6.2.0 it may list the fields the event publishes, which a
	// coordinating document's edge tables then publish (EdgesFor).
	Public *PublicEventMarker `json:"public,omitempty"`
}

// PublicMarker (schema 4.2.0) is a command's public contract version. It is
// checked across systems by eventmodelschema's architecture-check, not by
// this importer.
type PublicMarker struct {
	Version int `json:"version"`
}

// PublicEventMarker is an event's public marker: its contract version and,
// since schema 6.2.0, the fields it publishes. With Fields, those fields of
// the event leave the system over an internal edge and nothing else of it,
// and an edge may read only those; the system's own document says what
// leaves it. Without, what leaves is what the edges from it map (6.1.0).
type PublicEventMarker struct {
	Version int      `json:"version"`
	Fields  []string `json:"fields,omitempty"`
}

// Command is a command definition. Reason is methodology prose with no
// runtime home here; it survives as a generated comment and in the domain
// doc, one-way.
type Command struct {
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Reason      string  `json:"reason,omitempty"`
	Aggregate   string  `json:"aggregate,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
	// Public (schema 4.2.0): as Event.Public, for a command another system
	// may send. Nothing generated depends on it.
	Public *PublicMarker `json:"public,omitempty"`
	// RequiredRole names the role(s) whose actor may issue this command
	// outright — a single role id, or a list (any one satisfies it). Absent
	// means no role requirement, the default for every command before this.
	// Added in schema 2.5.0 (command authorization).
	RequiredRole RoleList `json:"requiredRole,omitempty"`
	// FieldGatedRole additionally requires a role only when the command's
	// own payload field equals a specific value (e.g. add-member's
	// role="supervisor" needs an administrator actor; setting role="member"
	// needs nobody in particular). Orthogonal to RequiredRole — a command
	// may declare either, both, or neither. Added in schema 2.5.0.
	FieldGatedRole *CommandFieldGatedRole `json:"fieldGatedRole,omitempty"`
	// RequiredOwnership requires the command's own target (resolved via a
	// read model, keyed by the command's aggregateId) to be owned by the
	// actor's own identity, unless the actor's role is one of
	// BypassRoles. Added in schema 2.5.0.
	RequiredOwnership *CommandOwnership `json:"requiredOwnership,omitempty"`
	// Scope requires the actor's own identity to be a MEMBER of a set
	// resolved through two read-model hops — first resolving a value off
	// the command's own target, then checking membership against that
	// value in a second read model — unless the actor's role is one of
	// BypassRoles. The "a supervisor bypasses; otherwise a lead of the
	// target's own team" shape. Kept as its own declaration rather
	// than folded into RequiredOwnership: a genuine second resolution hop
	// (set membership, not equality) RequiredOwnership does not need.
	// Added in schema 2.5.0.
	Scope *CommandScope `json:"scope,omitempty"`
	// RefuseWhen (schema 3.10.0; numeric operators 3.11.0): rules that
	// refuse the command, checked in order after the existence checks; the
	// first that holds refuses with its message. They read only the
	// aggregate's own state and the command.
	RefuseWhen []CommandRefusal `json:"refuseWhen,omitempty"`
}

// CommandRefusal is one refuseWhen rule: when All hold, refuse with Message.
type CommandRefusal struct {
	Message string             `json:"message"`
	All     []RefusalCondition `json:"all"`
}

// RefusalCondition reads one State or Command field and applies exactly one
// operator. The operands are a literal or {"state"|"command": field}, kept
// raw until mapped (refusalOperand).
type RefusalCondition struct {
	State       string          `json:"state,omitempty"`
	Command     string          `json:"command,omitempty"`
	Is          string          `json:"is,omitempty"`
	Equals      json.RawMessage `json:"equals,omitempty"`
	NotEquals   json.RawMessage `json:"notEquals,omitempty"`
	Contains    json.RawMessage `json:"contains,omitempty"`
	LessThan    json.RawMessage `json:"lessThan,omitempty"`
	AtMost      json.RawMessage `json:"atMost,omitempty"`
	GreaterThan json.RawMessage `json:"greaterThan,omitempty"`
	AtLeast     json.RawMessage `json:"atLeast,omitempty"`
}

// RoleList is requiredRole's shape as this package reads it: the source
// schema allows either one role id or an array of them (anyOf id / array of
// id), and this type accepts either JSON form transparently rather than
// forcing every caller to branch on which one a document used.
type RoleList []string

// UnmarshalJSON accepts a bare string or a string array.
func (r *RoleList) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*r = RoleList{single}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("requiredRole must be a string or an array of strings: %w", err)
	}
	*r = RoleList(list)
	return nil
}

// MarshalJSON renders a single-element list as a bare string (the common
// case) and anything else as an array — round-trips a bare string faithfully
// rather than always widening it to a one-element array.
func (r RoleList) MarshalJSON() ([]byte, error) {
	if len(r) == 1 {
		return json.Marshal(r[0])
	}
	return json.Marshal([]string(r))
}

// CommandFieldGatedRole is one field-value-conditional role gate — see
// Command.FieldGatedRole. Value is matched against the payload's own field
// value by JSON-level equality (string/bool/number, per the source schema);
// a payload lacking the field, or carrying a different value, means this
// declaration imposes no additional requirement.
type CommandFieldGatedRole struct {
	Field        string   `json:"field"`
	Value        any      `json:"value"`
	RequiredRole RoleList `json:"requiredRole"`
}

// CommandOwnership is command.requiredOwnership's shape — see
// Command.RequiredOwnership.
type CommandOwnership struct {
	BypassRoles []string             `json:"bypassRoles,omitempty"`
	Via         *CommandOwnershipVia `json:"via,omitempty"`
	// StateField (schema 3.15.0), instead of Via: the field of the
	// aggregate's own state naming its owner. The aggregate's decision
	// compares it with the command's actor and refuses anyone else as
	// forbidden, with Message if given. No read model is consulted, so it
	// never lags.
	StateField string `json:"stateField,omitempty"`
	Message    string `json:"message,omitempty"`
}

// CommandOwnershipVia names the read model that resolves the command's
// target's owning identity: the row where KeyField equals the command's own
// aggregateId, and OwnerField is the column compared against the actor's
// own identity.
type CommandOwnershipVia struct {
	ReadModelID string `json:"readModelId"`
	KeyField    string `json:"keyField"`
	OwnerField  string `json:"ownerField"`
}

// CommandScope is command.scope's shape — see Command.Scope.
type CommandScope struct {
	BypassRoles []string                `json:"bypassRoles,omitempty"`
	ResolveVia  CommandScopeResolveVia  `json:"resolveVia"`
	MemberOfVia CommandScopeMemberOfVia `json:"memberOfVia"`
	// Message (schema 4.0.0) is the refusal's message when the actor is not
	// a member.
	Message string `json:"message,omitempty"`
}

// CommandScopeResolveVia names the read model that resolves a value off the
// command's own target: the row where KeyField equals the command's own
// aggregateId, and SelectField is the column collected from it (e.g. an
// order's own regionId).
type CommandScopeResolveVia struct {
	ReadModelID string `json:"readModelId"`
	KeyField    string `json:"keyField"`
	SelectField string `json:"selectField"`
}

// CommandScopeMemberOfVia names the read model that decides membership:
// the actor is a member when a row has MatchField equal to the value
// ResolveVia collected and ActorField (schema 4.0.0) equal to the actor (e.g.
// region-members where regionId = the order's region and memberId = the
// actor). The document names the member's field; nothing assumes one.
type CommandScopeMemberOfVia struct {
	ReadModelID string `json:"readModelId"`
	MatchField  string `json:"matchField"`
	ActorField  string `json:"actorField"`
}

// ReadModel has no Aggregate by design: read models are cross-cutting, so
// the owning aggregate is only derivable from BuiltFromEventIDs.
type ReadModel struct {
	Name              string   `json:"name"`
	Description       string   `json:"description,omitempty"`
	Question          string   `json:"question,omitempty"`
	BuiltFromEventIDs []string `json:"builtFromEventIds,omitempty"`
	Fields            []Field  `json:"fields,omitempty"`
	// Scopes declares, per non-column query param, how it resolves through
	// another read model (a semi-join) rather than a plain column filter.
	// Added in schema 2.2.0.
	Scopes []ReadModelScope `json:"scopes,omitempty"`
	// Filters declares a single-field WHERE-range query filter against one
	// of this read model's own columns, with named presets rather than a
	// raw date range. Sibling to Scopes, added in schema 2.4.0.
	Filters []ReadModelFilter `json:"filters,omitempty"`
	// RequiredRole names the role(s) that may read this read model at all —
	// a single role id, or a list (any one satisfies it). Absent means no
	// role requirement, the default for every read model before this. The
	// read-side mirror of Command.RequiredRole; unlike the command side
	// there is no separate policy table to build, since this project has no
	// per-command dispatch to hook for reads at all — every read model is
	// already its own PocketBase collection, served by PocketBase's native
	// REST API, not a generated route. See scaffold.Domain.projection's
	// //@rule emission for how this is actually enforced. Added in schema
	// 2.7.0 (dotnetcqrs's own readModel.requiredRole, commit 382fb9e).
	RequiredRole RoleList `json:"requiredRole,omitempty"`
	// SelfAccess (schema 3.2.0; param 3.8.0): a caller without
	// RequiredRole sees only the rows whose SubjectField is their own
	// data-subject id. `via` (a subject resolved through another read
	// model) is not read here, so a document using it is refused.
	SelfAccess *ReadModelSelfAccess `json:"selfAccess,omitempty"`
	// Public (schema 6.3.0): anyone, signed in or not, may read every row. Said
	// explicitly, never assumed; not with RequiredRole or SelfAccess, and a
	// read model holding personal data is refused when it says it.
	Public bool `json:"public,omitempty"`
	// RowKeyField (schema 3.14.0): the field of each event this read model
	// is built from (and removed by) that names the row it updates, in
	// place of the event's stream. Every such event must carry it. Several
	// fields (schema 6.7.0) name the row together.
	RowKeyField scaffold.RowKey `json:"rowKeyField,omitempty"`
	// RowsSharedBecause (schema 6.10.0): why RowKeyField leaves out the id of
	// the stream an event is on, so that two streams may write one row.
	RowsSharedBecause string `json:"rowsSharedBecause,omitempty"`
	// RowsPerListItem (schema 3.16.0): a row per group of a stream's list
	// items. Not with RowKeyField.
	RowsPerListItem *RowsPerListItem `json:"rowsPerListItem,omitempty"`
	// Projection (schema 3.17.0): "generated" (the default) or "hand", a
	// read model whose rows a hand-written projection builds.
	Projection string `json:"projection,omitempty"`
	// RemovedByEventIDs (schema 3.9.0): events that each remove the row
	// they target (their stream). Each must also be in BuiltFromEventIDs.
	RemovedByEventIDs []string `json:"removedByEventIds,omitempty"`
}

// ReadModelSelfAccess is readModel.selfAccess.
type ReadModelSelfAccess struct {
	SubjectField string `json:"subjectField"`
	Param        string `json:"param,omitempty"`
}

// ReadModelScope declares how one query param resolves to a set of this
// read model's own key values via another read model, e.g. `memberId` on
// `orders` resolves through `region-members.memberId` to the `regionId`
// values that member may see.
type ReadModelScope struct {
	Param string            `json:"param"`
	Via   ReadModelScopeVia `json:"via"`
	// GrantsAccess (schema 3.8.0): the param always names the caller, and
	// a caller without RequiredRole also sees the rows this scope admits.
	GrantsAccess bool `json:"grantsAccess,omitempty"`
}

// ReadModelScopeVia names the resolving read model and the fields the
// semi-join joins on: `matchParamTo` filters the via-model by the param
// value, `selectField` is what's collected from the matching rows, and
// `filterLocalField` is this read model's own field that must be in that
// collected set.
type ReadModelScopeVia struct {
	ReadModelID      string `json:"readModelId"`
	MatchParamTo     string `json:"matchParamTo"`
	SelectField      string `json:"selectField"`
	FilterLocalField string `json:"filterLocalField"`
}

// ReadModelFilter declares one query param as a range filter over one of
// this read model's own fields — e.g. `dateRange` narrows `taskDate` between
// two bounds resolved from a named preset. Kind is discriminated the same
// way as FieldDerivation.Kind and Slice.Pattern: currently always
// "dateRange", shaped to admit a future second kind. Presets is required and
// non-empty whenever Kind is "dateRange" (schema-enforced upstream).
//
// The runtime queryParams value shape ({"kind": "last7Days"} or
// {"kind": "custom", "from": "...", "to": "..."}) is a documented
// convention, not part of the schema — see resolveDateRangeFilter.
//
// Schema 3.1.0 adds a second kind, "match": a searchable field. Mode is
// required (exact | prefix | contains), Normalize defaults to caseFold, and
// MinPrefixLength (prefix only, at least 2) defaults to 3 upstream but is
// left nil here when the document omits it, so the mapper can tell "absent"
// from "declared".
type ReadModelFilter struct {
	Param           string   `json:"param"`
	Field           string   `json:"field"`
	Kind            string   `json:"kind"`
	Presets         []string `json:"presets,omitempty"`
	Mode            string   `json:"mode,omitempty"`
	Normalize       string   `json:"normalize,omitempty"`
	MinPrefixLength *int     `json:"minPrefixLength,omitempty"`
}

// ReadModelFilter.Kind values: dateRange (schema 2.4.0) and match (3.1.0).
const (
	FilterDateRange = "dateRange"
	FilterMatch     = "match"
)

// Match modes and normalizers, per the schema's closed enums (3.1.0; the
// normalizers' exact rules are pinned by 3.1.1's design notes).
const (
	MatchModeExact    = "exact"
	MatchModePrefix   = "prefix"
	MatchModeContains = "contains"

	NormalizeNone       = "none"
	NormalizeCaseFold   = "caseFold"
	NormalizeEmail      = "email"
	NormalizePhone      = "phone"
	NormalizePersonName = "personName"
)

// DateRangePreset values, per the schema's closed dateRangePreset enum.
const (
	DateRangePresetLast7Days         = "last7Days"
	DateRangePresetLastCalendarMonth = "lastCalendarMonth"
	DateRangePresetCustom            = "custom"
)

// Screen is design-time notation with no runtime concept here — but it is
// REQUIRED on stateChange and stateView slices, so an export has to
// synthesize one rather than omit it.
type Screen struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ActorLaneID string `json:"actorLaneId,omitempty"`
}

// Field is a typed payload/column field. The type vocabulary is wider than
// this project's five //@schema types; see FoldType.
type Field struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
	Cardinality string `json:"cardinality,omitempty"` // single | list
	IDAttribute bool   `json:"idAttribute,omitempty"`
	NewID       bool   `json:"newId,omitempty"` // schema 6.5.0: the id of something the command makes
	PII         bool   `json:"pii,omitempty"`
	// PIISubject (schema 3.0.0) names the sibling field whose value is the
	// id of the data subject this PII value belongs to: the value is
	// encrypted under that subject's key. Required whenever PII is true and
	// rejected without it; the sibling-reference checks are the mapper's.
	PIISubject string `json:"piiSubject,omitempty"`
	// Subfields is required (non-empty), alongside Cardinality "list", when
	// Derivation.Kind is groupBy (schema 2.3.0) — each entry is one column
	// of the nested row a groupBy derivation produces per distinct group
	// key. Otherwise it is the plain typed-nested-object shape schema v2
	// already had.
	Subfields []Field `json:"subfields,omitempty"`
	// Derivation makes a read-model field a fold over named events instead
	// of a same-named payload copy — a toggle, a count, a sum or (schema
	// 2.3.0) a groupBy. Only meaningful on a readModel field. toggle/count/
	// sum added in schema 2.2.0.
	Derivation *FieldDerivation `json:"derivation,omitempty"`
}

// Derivation kinds, as the schema 2.3.0 discriminated union defines them.
const (
	DerivationToggle     = "toggle"
	DerivationCount      = "count"
	DerivationSum        = "sum"
	DerivationGroupBy    = "groupBy"
	DerivationByEvent    = "byEvent"
	DerivationSumOfItems = "sumOfItems"
)

// ProjectionHand (schema 3.17.0): a read model built by a hand-written
// projection.
const ProjectionHand = "hand"

// FieldDerivation computes a read-model field as a fold over named events.
// Exactly one of the four shapes applies, selected by Kind; the fields
// belonging to the other three are left zero. This mirrors the source
// schema's `oneOf` on `fieldDerivation` — kept flat here, as EventRef/
// ReadModelQuery etc. already do for other kind-discriminated shapes in
// this file, rather than as four separate Go types the mapper would have
// to type-switch on.
type FieldDerivation struct {
	Kind string `json:"kind"`

	// toggle: OnEventIds sets the field true, OffEventIds sets it false.
	OnEventIDs  []string `json:"onEventIds,omitempty"`
	OffEventIDs []string `json:"offEventIds,omitempty"`
	Initial     bool     `json:"initial,omitempty"`

	// count: IncrementOnEventIds add 1, DecrementOnEventIds subtract 1.
	IncrementOnEventIDs []string `json:"incrementOnEventIds,omitempty"`
	DecrementOnEventIDs []string `json:"decrementOnEventIds,omitempty"`

	// sum: AddOnEventIds add AmountField's payload value,
	// SubtractOnEventIds subtract it.
	AddOnEventIDs      []string `json:"addOnEventIds,omitempty"`
	SubtractOnEventIDs []string `json:"subtractOnEventIds,omitempty"`
	AmountField        string   `json:"amountField,omitempty"`

	// RowKeyField names the payload field on the triggering events that
	// carries the target row's key (count/sum only — the events are
	// usually on a different stream than the read model's own, e.g. an
	// assignment event carrying the teamId it should roll up onto).
	// Defaults to the read model's own key-field name when empty.
	RowKeyField string `json:"rowKeyField,omitempty"`

	// groupBy (schema 2.3.0): GroupByField names the payload field on a
	// contributing event whose distinct values become one nested row each
	// in the owning field's own list. The owning Field's Subfields carry
	// the shape of each row — an ordinary Field that may itself declare a
	// toggle/count/sum Derivation, computed WITHIN that row's group rather
	// than across the whole read model. The field named by GroupByField
	// needs no derivation of its own; its value is just the grouping key,
	// copied straight from the matching event payload.
	GroupByField string `json:"groupByField,omitempty"`

	// byEvent (schema 3.16.0): Values maps an event id to the literal the
	// field takes when that event lands.
	Values map[string]json.RawMessage `json:"values,omitempty"`

	// sumOfItems (schema 3.16.0, rowsPerListItem only): the item subfield
	// summed over the row's items.
	Subfield string `json:"subfield,omitempty"`
}

// RowsPerListItem (schema 3.16.0): ListField is a list field the read
// model's events carry; GroupBy is the item subfield naming an item's group.
type RowsPerListItem struct {
	ListField string `json:"listField"`
	GroupBy   string `json:"groupBy"`
}

// Slice is one vertical slice. The pattern-specific fields are flattened
// here rather than modelled as a union, because the source schema uses
// allOf+if/then with a single unevaluatedProperties — a property is only
// legal on the pattern whose branch declares it, which Lint enforces.
type Slice struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	Pattern            string     `json:"pattern"` // stateChange | stateView | automation
	SwimlaneID         string     `json:"swimlaneId"`
	ChapterID          string     `json:"chapterId,omitempty"`
	BusinessCapability string     `json:"businessCapability,omitempty"`
	Status             string     `json:"status"`
	Scenarios          []Scenario `json:"scenarios"`

	// stateChange + stateView
	ScreenID string `json:"screenId,omitempty"`
	// stateChange (schema 3.4.0; only a name from 6.0.0): started by an outside input instead of a screen
	IngressID string `json:"ingressId,omitempty"`
	// stateChange
	CommandID string   `json:"commandId,omitempty"`
	EventIDs  []string `json:"eventIds,omitempty"`
	// stateView + automation (optional there)
	ReadModelID string `json:"readModelId,omitempty"`
	// automation
	AutomationID    string   `json:"automationId,omitempty"`
	TriggerEventIDs []string `json:"triggerEventIds,omitempty"`
	// TargetIDField (schema 5.0.0, required with triggerEventIds) names the
	// trigger events' field whose value is the id of the stream the command
	// acts on; the command declares the same field as its idAttribute.
	TargetIDField string `json:"targetIdField,omitempty"`
	// ForEach (schema 6.5.0): the command is sent once per matching row, and
	// TargetIDField names a field of the row.
	ForEach        *ForEach `json:"forEach,omitempty"`
	ResultEventIDs []string `json:"resultEventIds,omitempty"`
	// Delay (schema 3.5.0; its length only from 6.0.0) and Effect (3.6.0): an
	// automation whose source fires it after a delay, or calls out and sends
	// the answer back as its command. The commands are generated; the firing
	// and the call are the source's (surface tooling), so no reactor is.
	Delay  *Delay  `json:"delay,omitempty"`
	Effect *Effect `json:"effect,omitempty"`
	// stateChange + automation: the alternatives the command may produce
	// (schema 3.3.0; when and set 3.12.0, repeated 3.13.0). See Outcome.
	Outcomes []Outcome `json:"outcomes,omitempty"`
}

// ForEach is which rows an automation sends its command for: those of
// ReadModelID whose fields equal the trigger event's (row field -> event
// field, every pair), as they stood just before the trigger.
type ForEach struct {
	ReadModelID string            `json:"readModelId"`
	Match       map[string]string `json:"match"`
}

// Ingress is a message entering from outside as a command (schema 3.4.0). From
// 6.0.0 it is only what it is: how it is carried and checked is its source's.
type Ingress struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SwimlaneID  string `json:"swimlaneId,omitempty"`
}

// Output is a message leaving after an event, nothing coming back (schema
// 6.0.0). Nothing is generated from it: its carrier is surface tooling's.
type Output struct {
	Name            string   `json:"name"`
	Description     string   `json:"description,omitempty"`
	SwimlaneID      string   `json:"swimlaneId"`
	TriggerEventIDs []string `json:"triggerEventIds"`
	Fields          []string `json:"fields,omitempty"`
}

// Delay is how long after its trigger an automation's command is sent: the
// business's rule (hub I1). Firing it is a source's.
type Delay struct {
	After json.RawMessage `json:"after,omitempty"` // a duration, or {setting, default}
	At    string          `json:"at,omitempty"`
	Key   string          `json:"key,omitempty"`
}

// Effect is an automation's call out: its answer comes back as the slice's
// command, its give-up as GaveUp's.
type Effect struct {
	SwimlaneID  string       `json:"swimlaneId"`
	Description string       `json:"description,omitempty"`
	GaveUp      EffectGaveUp `json:"gaveUp"`
}

// EffectGaveUp is the command a call's give-up comes back as.
type EffectGaveUp struct {
	CommandID      string    `json:"commandId"`
	ResultEventIDs []string  `json:"resultEventIds"`
	Outcomes       []Outcome `json:"outcomes,omitempty"`
}

// Scenario is a given/when/then example. The `when` and `then` shapes depend
// on Kind, so they stay raw until the kind selects one.
type Scenario struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Kind  string          `json:"kind"` // stateChange | stateView | error
	Given []EventRef      `json:"given"`
	When  json.RawMessage `json:"when,omitempty"`
	Then  json.RawMessage `json:"then,omitempty"`
	// stream, when set, is the stream a command scenario runs on, whatever id
	// its given events carry: a link's message names its own (LinkReceive).
	stream string
}

// EventRef names an event and optionally carries example data.
type EventRef struct {
	EventID string `json:"eventId"`
	// Stream (schema 6.6.0) is the stream a command scenario's given event
	// was recorded on, "" for the command's own.
	Stream string          `json:"stream,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	// Unset (schema 6.10.0), in a then only, says how a field has no value:
	// UnsetCleared or UnsetLeftOut. A null in Data means either.
	Unset map[string]string `json:"unset,omitempty"`
}

// How a scenario says a field has no value (schema 6.10.0).
const (
	UnsetCleared = "cleared" // named as null
	UnsetLeftOut = "leftOut" // not mentioned
)

// CommandRef names a command and optionally carries example data.
type CommandRef struct {
	CommandID string          `json:"commandId"`
	Data      json.RawMessage `json:"data,omitempty"`
	// Actor and At (schema 3.10.0) are who sends the command and when, as
	// the host would resolve them: the verifier runs the decider with them
	// as command.actor and command.now, because a decider records both and
	// a rule may read them.
	Actor string `json:"actor,omitempty"`
	At    string `json:"at,omitempty"`
	// Role (schema 4.1.0) is the role the actor holds, as the host would
	// resolve it from the caller: the verifier runs the command's
	// authorization with it, so its role declarations must admit it and
	// its bypass roles apply. Empty, the actor holds the command's
	// required roles and none of its bypass roles.
	Role string `json:"role,omitempty"`
}

// ReadModelQuery is a stateView scenario's `when`.
type ReadModelQuery struct {
	ReadModelID string          `json:"readModelId"`
	QueryParams json.RawMessage `json:"queryParams,omitempty"`
	// AsOf pins what "today" means for a dateRangePreset filter
	// (last7Days/lastCalendarMonth) this scenario's query resolves against,
	// instead of the verifier resolving the preset against the live clock —
	// a scenario with no AsOf keeps that live-clock behavior unchanged. An
	// ISO date string, same format parseFilterDateString already accepts.
	// Added in schema 2.6.0, ported from dotnetcqrs's own verify-runner
	// support (commit 2febf60, v0.7.0) the same day.
	AsOf *string `json:"asOf,omitempty"`
	// Caller (schema 3.8.0) is who the query reads as; verify runs the
	// generated read rule for them (callerverify.go). Absent: a caller
	// holding the read model's requiredRole.
	Caller *ScenarioCaller `json:"caller,omitempty"`
}

// EventsThen is a stateChange scenario's `then`.
type EventsThen struct {
	Events []EventRef `json:"events"`
}

// CommandsThen is an automation scenario's `then` (schema 6.5.0): every
// command sent, in any order; an empty list says none is.
type CommandsThen struct {
	Commands []SentCommand `json:"commands"`
}

// SentCommand is one command an automation sends.
type SentCommand struct {
	CommandID string            `json:"commandId"`
	Data      json.RawMessage   `json:"data,omitempty"`
	Unset     map[string]string `json:"unset,omitempty"` // as an EventRef's
}

// ErrorThen is an error scenario's `then`.
type ErrorThen struct {
	Error struct {
		Code    string `json:"code,omitempty"`
		Message string `json:"message"`
	} `json:"error"`
}

// ResultThen is a stateView scenario's `then`.
//
// NOTE the open question recorded against the schema project: Result is a
// single object, but a read model answering a LIST question ("which orders
// are waiting to be shipped?") has no single-object answer.
type ResultThen struct {
	Result json.RawMessage `json:"result"`
}

// Hotspot is a note pinned to part of the model: something unsettled, or a
// decision once resolved. Design-time
// notation, known-lossy — but it is prose worth carrying into the domain
// doc on import.
type Hotspot struct {
	Note     string          `json:"note"`
	Target   json.RawMessage `json:"target"`
	Resolved bool            `json:"resolved,omitempty"`
	// Settles and Decided (schema 6.5.0): the kinds of finding a decision
	// answers about its target, and when it was made.
	Settles []string `json:"settles,omitempty"`
	Decided string   `json:"decided,omitempty"`
}

// SchemaVersion is the generation this package targets, and what an export
// declares. 2.0.0 (2026-08-06) was the last breaking bump — removal of the
// `translation` pattern; 2.1.0 (2026-08-30) is additive only, a new
// `sliceStatus` value (`accepted`); 2.2.0 (2026-09-01) is additive only,
// `field.derivation`, `event.endsStream`, `readModel.scopes`; 2.3.0
// (2026-09-02) is additive only, `field.derivation` gains kind `groupBy`;
// 2.4.0 (2026-09-02) is additive only, `readModel` gains `filters`; 2.5.0
// (2026-09-03) is additive only, `command` gains `requiredRole`/
// `fieldGatedRole`/`requiredOwnership`/`scope` — command authorization,
// ported from dotnetcqrs's own v0.6.0 (`CommandAuthorization` policy table +
// `MapCqrsGateway`'s `authorize` hook), where it was proved out first. See
// package `authorize` for
// this project's own policy-table + gateway-hook equivalent. 2.6.0 and 2.7.0
// (both 2026-09-08) are additive only, ported the same day dotnetcqrs shipped
// them (v0.7.0/v0.8.0): `readModelQuery.asOf` (a verify-scenario clock pin —
// see verify.go's runViewScenario/filterByFilters) and `readModel.requiredRole`
// (the read-side mirror of 2.5.0's command.requiredRole — see this file's
// ReadModel.RequiredRole doc and scaffold.Domain.projection's //@rule
// emission for how this project enforces it, necessarily differently from
// dotnetcqrs's pluggable resolveOwnRole delegate, since reads here have no
// generated route to hook at all).
//
// 3.0.0 (breaking: field.piiSubject, required whenever pii is true), 3.1.0
// (additive: readModel.filters kind "match") and 3.1.1 (normalizer rules
// pinned, no shape change) were vendored together on 2026-10-05, as the
// first step of porting dotnetcqrs's personal-data support.
//
// 3.17.0 was vendored on 2026-10-14 to make the importer fail closed
// (supported.go): it reads a 3.17.0 document and refuses, by name, every
// feature from 3.2.0 on that it cannot apply yet, instead of dropping it.
// An export uses only what this package reads, so it is a valid 3.17.0
// document (every version since 3.1.1 is additive).
//
// 4.0.0 (breaking: command.scope.memberOfVia requires actorField, the field
// of the membership read model compared with the command's actor) was
// vendored on 2026-10-16, with upstream's examples rewritten in neutral
// domains.
//
// 4.1.0 (additive: a command scenario's when.role, the role its actor holds,
// which verify runs the command's authorization with) was vendored on
// 2026-10-18.
//
// 4.2.0 (additive: public on an event or command, the contract another
// system may use, checked across systems by eventmodelschema's
// architecture-check) was vendored on 2026-11-17. It is read and kept, and
// changes nothing generated.
//
// 5.0.0 (breaking: targetIdField, required on every automation started by an
// event, names the trigger's field whose value is the target stream's id)
// was vendored on 2026-11-18. The generated reactor routes by it; nothing is
// derived from the trigger's own id any more.
//
// 6.0.0 (breaking: the document names messages, never their sources) was
// vendored on 2026-11-18: an ingress loses verification and deliveryIdField;
// schedule, delay.cancelledByEventIds and scenario elapsed are gone; outputs
// are added. This importer now reads ingresses, outputs, delays and effects:
// it generates their commands, and nothing that would fire or carry them.
// An export declares 6.0.0.
//
// 6.1.0 (additive) was vendored on 2026-11-18: a stateChange slice may name
// neither a screen nor an ingress when its command is public; another system
// sends it, over a coordinating document's edge. Its command is generated as
// any other's; the lint refuses neither when the command is not public.
//
// 6.2.0 (additive) was vendored on 2026-11-25: a stateChange scenario's
// `then` may list no events (accepted, nothing recorded: verify passes it
// only when the command is accepted and records nothing); `expects`, what the
// system relies on from others, is read and generates nothing; a public
// event's marker may list the fields it publishes, which its edge tables then
// publish, and an edge may read only those.
//
// 6.3.0 (additive: a read model's public, readable without a sign-in) was
// vendored on 2026-12-03; this mark stayed at 6.2.0 until 6.4.0.
//
// 6.4.0 (additive) was vendored on 2026-12-19: an outcome's set value may copy
// a field of the aggregate's state ({"state": name}, as folded before the
// command) or of the command ({"command": name}), besides a literal. The
// generated deciders copy it; the import checks the field exists with the
// event field's type, and refuses personal data at either end.
//
// 6.4.1 (no structural change: a scenario's field named null means unset)
// was vendored on 2026-12-19.
//
// From v0.39.0 the mark is read from the embedded copy's own default, so a
// bump of the copy moves it: it stayed behind its copy twice (6.2.0 under
// 6.3.0, 6.4.0 under 6.4.1) while it was a constant kept equal by a test.
var SchemaVersion = embeddedSchemaVersion()

// embeddedSchemaVersion is the default the embedded schema gives
// eventModelingSchemaVersion. The copy is part of the build, so a copy without
// one is a broken build, and it stops at start rather than exporting no mark.
func embeddedSchemaVersion() string {
	var s struct {
		Properties struct {
			Version struct {
				Default string `json:"default"`
			} `json:"eventModelingSchemaVersion"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(embeddedSchema, &s); err != nil || s.Properties.Version.Default == "" {
		panic(fmt.Sprintf("emschema: the embedded schema gives eventModelingSchemaVersion no default (%v)", err))
	}
	return s.Properties.Version.Default
}

// Slice patterns and scenario kinds, as the v2 schema defines them.
const (
	PatternStateChange = "stateChange"
	PatternStateView   = "stateView"
	PatternAutomation  = "automation"

	KindStateChange = "stateChange"
	KindStateView   = "stateView"
	KindError       = "error"
	// KindAutomation (schema 6.5.0): what an automation sends for the last
	// event given, every command listed.
	KindAutomation = "automation"
)
