package functions

import (
	"slices"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

// A view that has rows can't have its key changed: the rows stand under the
// old one. It is refused by name, with the way out, and nothing is touched.
// While it has none, the old key's index goes and the new one takes its place.
func TestAViewsKeyChangesOnlyWhileItHasNoRows(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	keyed := func(key string) []*ProjectionSpec {
		return []*ProjectionSpec{{Name: "lines", runtime: NewGojaRuntime(nil), Schemas: []*SchemaSpec{{Collection: "lines", Key: key,
			Fields: []FieldSpec{{Name: "paymentId", Type: "text"}, {Name: "lineId", Type: "text"}}}}}}
	}
	indexes := func() []string {
		col, err := app.FindCollectionByNameOrId("lines")
		if err != nil {
			t.Fatal(err)
		}
		return col.Indexes
	}
	for _, key := range []string{"paymentId", "lineId", "paymentId"} { // no rows: either way
		if err := ReconcileSchemas(app, keyed(key), ""); err != nil {
			t.Fatal(err)
		}
		if got := indexes(); !slices.Equal(got, []string{"CREATE UNIQUE INDEX idx_lines_" + key + " ON lines (" + key + ")"}) {
			t.Fatalf("keyed by %s: %v", key, got)
		}
	}
	col, _ := app.FindCollectionByNameOrId("lines")
	row := core.NewRecord(col)
	row.Set("paymentId", "p1")
	if err := app.Save(row); err != nil {
		t.Fatal(err)
	}
	before := indexes()
	err = ReconcileSchemas(app, keyed("lineId"), "")
	if err == nil {
		t.Fatal("the key of a view with rows was changed, and nothing said so")
	}
	for _, want := range []string{"lines", "paymentId", "lineId", "new name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if !slices.Equal(indexes(), before) {
		t.Fatalf("refused, and changed all the same: %v", indexes())
	}
	if err := ReconcileSchemas(app, keyed("paymentId"), ""); err != nil {
		t.Fatalf("the key it has: %v", err)
	}

	// A store an earlier version left with both: its rows are already found by
	// the declared key, so it starts, and the old index refuses no more rows.
	col, _ = app.FindCollectionByNameOrId("lines")
	col.Indexes = append(col.Indexes, "CREATE UNIQUE INDEX idx_lines_lineId ON lines (lineId)")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	if err := ReconcileSchemas(app, keyed("lineId"), ""); err != nil {
		t.Fatalf("both keys, from before: %v", err)
	}
	if got := indexes(); !slices.Equal(got, []string{"CREATE UNIQUE INDEX idx_lines_lineId ON lines (lineId)"}) {
		t.Fatalf("both keys, from before: %v", got)
	}
}
