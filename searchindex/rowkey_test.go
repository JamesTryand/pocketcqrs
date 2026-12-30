package searchindex_test

import (
	"encoding/json"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/match"
	"github.com/jamestryand/pocketcqrs/searchindex"
)

// A view whose rows are named by a field, or several, of an event is searched
// by the names its rows have, not by the streams the events are on.
func TestASearchFindsRowsNamedByFields(t *testing.T) {
	titleHas := searchindex.Field{Param: "q", Field: "title", Mode: match.Contains}
	add := func(t *testing.T, f *fx, stream string, seq int64, data map[string]any) {
		t.Helper()
		b, _ := json.Marshal(data)
		if _, err := f.events.Append(f.ctx, "shelf", stream, seq, []events.NewEvent{{Type: "BookPlaced", Data: b}}); err != nil {
			t.Fatal(err)
		}
	}
	index := func(t *testing.T, f *fx, s *searchindex.Store, rowKey ...string) *searchindex.Index {
		t.Helper()
		engine := consumers.NewEngine(f.events, nil)
		idx, err := searchindex.Register(f.ctx, engine, s, searchindex.Spec{Collection: "books", Events: []string{"BookPlaced"},
			RowKey: rowKey, Fields: []searchindex.Field{titleHas}}, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.RunOnce(f.ctx); err != nil {
			t.Fatal(err)
		}
		return idx
	}
	want := func(t *testing.T, idx *searchindex.Index, term string, keys ...string) {
		t.Helper()
		got := find(t, idx, titleHas, term)
		if len(got) != len(keys) {
			t.Fatalf("%q: %v, want %v", term, got, keys)
		}
		for i := range keys {
			if got[i] != keys[i] {
				t.Fatalf("%q: %v, want %v", term, got, keys)
			}
		}
	}
	f := newFx(t)
	add(t, f, "s1", 0, map[string]any{"bookId": "b1", "copy": "a:1", "title": "Red"})
	add(t, f, "s1", 1, map[string]any{"bookId": "b2", "copy": "2", "title": "Red and blue"})
	add(t, f, "s2", 0, map[string]any{"bookId": "b1", "copy": "a:1", "title": "Green"}) // the same row, from another stream

	t.Run("one field", func(t *testing.T) {
		idx := index(t, f, f.open(t, "one.db"), "bookId")
		want(t, idx, "red", "b2")
		want(t, idx, "green", "b1")
	})
	t.Run("several, joined as the view joins them", func(t *testing.T) {
		idx := index(t, f, f.open(t, "several.db"), "bookId", "copy")
		want(t, idx, "green", "b1:a%3A1")
	})
	t.Run("an index filled by stream before is filled again", func(t *testing.T) {
		s := f.open(t, "again.db")
		want(t, index(t, f, s), "blue", "s1")
		idx := index(t, f, s, "bookId")
		want(t, idx, "blue", "b2")
		want(t, index(t, f, s, "bookId"), "green", "b1") // and kept after that
	})
}
