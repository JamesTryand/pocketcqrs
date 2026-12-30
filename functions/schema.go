package functions

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// FieldSpec is one declared projection field.
type FieldSpec struct {
	Name string
	Type string // text | number | bool | date | json | relation
	// RelationTarget names the related collection when Type is "relation".
	RelationTarget string
}

// SchemaSpec is the declared output schema of a JS projection.
type SchemaSpec struct {
	Collection string
	Fields     []FieldSpec
	Key        string // field used for idempotent upserts (unique index)

	// RuleOverride is this collection's //@rule value, if the file declared
	// one; nil means no directive, so createCollection falls back to the
	// deployment-wide --cqrsSchemaDefaultRule. Distinct from "" (which would
	// be indistinguishable from "not set") -- a directive of "public" must
	// still win over a deployment default of "authenticated".
	RuleOverride *string
}

// schemaFieldTypes maps directive types to PocketBase field constructors.
// "relation" is deliberately absent: a relation field needs its target
// collection's id, resolved during the second reconcile pass.
var schemaFieldTypes = map[string]func(name string) core.Field{
	"text":   func(n string) core.Field { return &core.TextField{Name: n} },
	"number": func(n string) core.Field { return &core.NumberField{Name: n} },
	"bool":   func(n string) core.Field { return &core.BoolField{Name: n} },
	"date":   func(n string) core.Field { return &core.DateField{Name: n} },
	"json":   func(n string) core.Field { return &core.JSONField{Name: n} },
}

// relationTypePattern matches relation(<collection>) type strings; the
// capture group is already restricted to validName-conformant names.
var relationTypePattern = regexp.MustCompile(`^relation\(([a-zA-Z][a-zA-Z0-9_]*)\)$`)

// validName restricts collection/field names: they are interpolated into
// index DDL, so anything beyond a simple identifier is rejected outright.
var validName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

// parseSchemaDirective parses "<collection> <field>:<type> ..." and the
// accompanying key field.
func parseSchemaDirective(rest string, key string) (*SchemaSpec, error) {
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return nil, fmt.Errorf("schema directive needs a collection and at least one field, got %q", rest)
	}
	spec := &SchemaSpec{Collection: fields[0], Key: key}
	if !validName.MatchString(spec.Collection) {
		return nil, fmt.Errorf("invalid collection name %q", spec.Collection)
	}
	keySeen := false
	for _, f := range fields[1:] {
		name, typ, ok := strings.Cut(f, ":")
		if !ok || !validName.MatchString(name) {
			return nil, fmt.Errorf("invalid field spec %q (want name:type)", f)
		}
		field := FieldSpec{Name: name, Type: typ}
		if _, ok := schemaFieldTypes[typ]; !ok {
			m := relationTypePattern.FindStringSubmatch(typ)
			if m == nil {
				return nil, fmt.Errorf("invalid field type %q in %q (want text|number|bool|date|json|relation(<collection>))", typ, f)
			}
			field.Type = "relation"
			field.RelationTarget = m[1]
		}
		if name == key {
			keySeen = true
		}
		spec.Fields = append(spec.Fields, field)
	}
	if key == "" {
		return nil, fmt.Errorf("schema for %s is missing its //@key directive", spec.Collection)
	}
	if !validName.MatchString(key) {
		return nil, fmt.Errorf("invalid key field name %q", key)
	}
	if !keySeen {
		return nil, fmt.Errorf("key field %q is not declared in the schema", key)
	}
	return spec, nil
}

// resolveRuleValue turns a //@rule or --cqrsSchemaDefaultRule value into the
// PocketBase rule expression createCollection sets on ListRule/ViewRule.
// "" and "public" both mean no restriction (PocketBase's own meaning of an
// empty rule -- so an unset flag reproduces the pre-Item-9 default exactly);
// "authenticated" requires a non-anonymous request; anything else is used
// verbatim as a raw PocketBase rule expression, the escape hatch the
// decision doc asked for.
func resolveRuleValue(value string) string {
	switch value {
	case "", "public":
		return ""
	case "authenticated":
		return `@request.auth.id != ""`
	default:
		return value
	}
}

// RuleSuperuser is the //@rule value for a collection no record-API caller
// reads: PocketBase's nil rule, superusers only. A projection's own working
// state (rowsPerListItem's companion) is declared with it.
const RuleSuperuser = "superuser"

// readRule is the collection's List/View rule. Precedence: its own
// //@rule, else the deployment-wide --cqrsSchemaDefaultRule, else public
// (the pre-Item-9 default). nil is superusers only (RuleSuperuser).
func (s *SchemaSpec) readRule(defaultRule string) *string {
	rule := defaultRule
	if s.RuleOverride != nil {
		rule = *s.RuleOverride
	}
	if rule == RuleSuperuser {
		return nil
	}
	return types.Pointer(resolveRuleValue(rule))
}

// sameRule reports whether two PocketBase rules are the same, nil (superusers
// only) being its own value.
func sameRule(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// uniqueIndexSQL builds the key index DDL. Names are regex-validated above.
func (s *SchemaSpec) uniqueIndexSQL() string {
	return fmt.Sprintf("CREATE UNIQUE INDEX idx_%s_%s ON %s (%s)", s.Collection, s.Key, s.Collection, s.Key)
}

// ReconcileSchemas materializes declared schemas into PocketBase collections
// at boot time (a restart IS the maintenance window).
//
// Two passes over every schema of every spec: the first creates/extends
// collections with their non-relation fields, the second adds missing
// relation fields and the key indexes. Relation targets may be collections
// declared by other specs (in any order) or pre-existing ones (e.g.
// migration-created or auth collections), so no relation is wired before
// every declared collection exists.
//
// Reconciliation is additive-only, mirroring the append-only event rule:
// missing collections are created, missing fields and the key index are
// added — existing fields are never removed, retyped, or renamed (a
// declared/actual type mismatch is logged and kept as-is).
// defaultRule is the resolved value of --cqrsSchemaDefaultRule: "" (or
// "public") reproduces the pre-Item-9 default, "authenticated" locks every
// newly created //@schema collection down, and anything else is a raw
// PocketBase rule expression. A collection's own //@rule directive
// (SchemaSpec.RuleOverride) wins over this when set.
func ReconcileSchemas(app core.App, specs []*ProjectionSpec, defaultRule string) error {
	for _, spec := range specs {
		for _, s := range spec.Schemas {
			if err := reconcileBase(app, specLogger(spec), s, defaultRule); err != nil {
				return err
			}
		}
	}
	for _, spec := range specs {
		for _, s := range spec.Schemas {
			if err := reconcileRelations(app, specLogger(spec), s); err != nil {
				return err
			}
		}
	}
	return nil
}

// specLogger is the spec's runtime logger, read only when something is
// logged before (a spec built without a runtime logs nothing).
func specLogger(spec *ProjectionSpec) func(string, ...any) {
	return func(msg string, args ...any) {
		if spec.runtime != nil && spec.runtime.logger != nil {
			spec.runtime.logger(msg, args...)
		}
	}
}

// EnsureSchemas is ReconcileSchemas for collections declared by compiled-in
// code (a generated Go domain's read models) rather than by //@schema lines:
// the same two passes, additive only, the read rule following each
// declaration (RuleOverride; nil uses defaultRule). logger may be nil.
func EnsureSchemas(app core.App, schemas []*SchemaSpec, defaultRule string, logger func(string, ...any)) error {
	if logger == nil {
		logger = func(string, ...any) {}
	}
	for _, s := range schemas {
		if err := s.validate(); err != nil {
			return err
		}
	}
	for _, s := range schemas {
		if err := reconcileBase(app, logger, s, defaultRule); err != nil {
			return err
		}
	}
	for _, s := range schemas {
		if err := reconcileRelations(app, logger, s); err != nil {
			return err
		}
	}
	return nil
}

// validate checks a SchemaSpec built in code the way parseSchemaDirective
// checks one read from a directive: names go into index DDL.
func (s *SchemaSpec) validate() error {
	if !validName.MatchString(s.Collection) {
		return fmt.Errorf("invalid collection name %q", s.Collection)
	}
	if !validName.MatchString(s.Key) {
		return fmt.Errorf("collection %s: invalid key field name %q", s.Collection, s.Key)
	}
	keySeen := false
	for _, f := range s.Fields {
		if !validName.MatchString(f.Name) {
			return fmt.Errorf("collection %s: invalid field name %q", s.Collection, f.Name)
		}
		if _, ok := schemaFieldTypes[f.Type]; !ok && !(f.Type == "relation" && validName.MatchString(f.RelationTarget)) {
			return fmt.Errorf("collection %s: field %s has an invalid type %q", s.Collection, f.Name, f.Type)
		}
		keySeen = keySeen || f.Name == s.Key
	}
	if !keySeen {
		return fmt.Errorf("collection %s: key field %q is not declared", s.Collection, s.Key)
	}
	return nil
}

// reconcileBase is pass 1: the collection exists and carries all declared
// non-relation fields.
func reconcileBase(app core.App, logger func(string, ...any), s *SchemaSpec, defaultRule string) error {
	col, err := app.FindCollectionByNameOrId(s.Collection)
	if err != nil {
		return createCollection(app, s, defaultRule)
	}

	changed, err := s.followKey(app, col)
	if err != nil {
		return err
	}

	// The read rule follows the declaration on every reconcile, not only at
	// creation: an access rule added to the model must reach a collection
	// that already exists, or it stays as open as it was first made.
	want := s.readRule(defaultRule)
	if !sameRule(col.ListRule, want) || !sameRule(col.ViewRule, want) {
		shown := RuleSuperuser
		if want != nil {
			shown = *want
		}
		logger("schema read rule changed to follow the declaration",
			"collection", s.Collection, "rule", shown)
		col.ListRule = want
		col.ViewRule = want
		changed = true
	}
	for _, f := range s.Fields {
		if f.Type == "relation" {
			continue // pass 2
		}
		existing := col.Fields.GetByName(f.Name)
		if existing == nil {
			col.Fields.Add(schemaFieldTypes[f.Type](f.Name))
			changed = true
			continue
		}
		if existing.Type() != f.Type {
			logger("schema field type mismatch, keeping existing",
				"collection", s.Collection, "field", f.Name,
				"declared", f.Type, "actual", existing.Type())
		}
	}

	if !changed {
		return nil
	}
	return app.Save(col)
}

// followKey drops from col the index of a key it was declared with before, so
// the declared one's can take its place: rows are found by the key, and the old
// index would refuse the new rows. Only while there are no rows: those there
// stand under the old key, and the events that made them are past, so with
// rows the change is refused before anything is touched.
func (s *SchemaSpec) followKey(app core.App, col *core.Collection) (changed bool, err error) {
	// a store from before v0.52.0 may have both: its rows are found by the
	// declared key already, and the other index only stands in the way
	has := slices.Contains(col.Indexes, s.uniqueIndexSQL())
	for _, f := range col.Fields.FieldNames() {
		old := (&SchemaSpec{Collection: s.Collection, Key: f}).uniqueIndexSQL()
		i := slices.Index(col.Indexes, old)
		if f == s.Key || i < 0 {
			continue
		}
		rows, err := app.CountRecords(col)
		if err != nil {
			return false, fmt.Errorf("schema %s: counting its rows: %w", s.Collection, err)
		}
		if rows > 0 && !has {
			return false, fmt.Errorf("schema %s: its rows are keyed by %q and it now says %q: a view that has rows can't change its key. "+
				"Give it a new name, and it is filled from the events", s.Collection, f, s.Key)
		}
		col.Indexes = slices.Delete(col.Indexes, i, i+1)
		changed = true
	}
	return changed, nil
}

// reconcileRelations is pass 2: missing relation fields are added (the
// target collection id is resolved by name — every declared collection
// exists by now) along with the key index.
func reconcileRelations(app core.App, logger func(string, ...any), s *SchemaSpec) error {
	col, err := app.FindCollectionByNameOrId(s.Collection)
	if err != nil {
		return fmt.Errorf("schema reconcile: collection %s missing after base pass: %w", s.Collection, err)
	}

	changed := false
	for _, f := range s.Fields {
		if f.Type != "relation" {
			continue
		}
		if existing := col.Fields.GetByName(f.Name); existing != nil {
			if existing.Type() != "relation" {
				logger("schema field type mismatch, keeping existing",
					"collection", s.Collection, "field", f.Name,
					"declared", f.Type, "actual", existing.Type())
			}
			continue
		}
		target, err := app.FindCollectionByNameOrId(f.RelationTarget)
		if err != nil {
			return fmt.Errorf("schema %s: relation field %s: target collection %q not found: %w",
				s.Collection, f.Name, f.RelationTarget, err)
		}
		col.Fields.Add(&core.RelationField{Name: f.Name, CollectionId: target.Id, MaxSelect: 1})
		changed = true
	}

	idx := s.uniqueIndexSQL()
	found := false
	for _, existing := range col.Indexes {
		if existing == idx {
			found = true
			break
		}
	}
	if !found {
		col.Indexes = append(col.Indexes, idx)
		changed = true
	}

	if !changed {
		return nil
	}
	return app.Save(col)
}

func createCollection(app core.App, s *SchemaSpec, defaultRule string) error {
	col := core.NewBaseCollection(s.Collection)
	// read side: writes are rejected by the writeguard regardless of this
	// rule (see readRule; reconcileBase keeps it in step afterwards)
	col.ListRule = s.readRule(defaultRule)
	col.ViewRule = s.readRule(defaultRule)
	for _, f := range s.Fields {
		if f.Type == "relation" {
			continue // pass 2: the target collection may not exist yet
		}
		field := schemaFieldTypes[f.Type](f.Name)
		if f.Name == s.Key {
			if tf, ok := field.(*core.TextField); ok {
				tf.Required = true
			}
		}
		col.Fields.Add(field)
	}
	return app.Save(col)
}
