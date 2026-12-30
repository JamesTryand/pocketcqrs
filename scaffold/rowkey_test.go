package scaffold

import (
	"strings"
	"testing"
)

// grantRoundDomain: one grant round records many awards; "awards" has a row
// per award (rowKeyField, schema 3.14.0), plain merge plus a removal, and
// "flags" a toggle keyed the same way.
func grantRoundDomain() Domain {
	awarded := Event{Name: "GrantAwarded", Fields: []Field{{Name: "awardId", Type: "text"}, {Name: "amount", Type: "number"}}}
	reversed := Event{Name: "AwardReversed", Fields: []Field{{Name: "awardId", Type: "text"}}}
	return Domain{
		Aggregate: "grantRound",
		Commands: []Command{
			{Name: "Award", Fields: []Field{{Name: "awardId", Type: "text"}, {Name: "amount", Type: "number"}}, Events: []Event{awarded}},
			{Name: "Reverse", Fields: []Field{{Name: "awardId", Type: "text"}}, Events: []Event{reversed}},
		},
		ReadModels: []ReadModel{
			{Collection: "awards", Key: "awardId", RowKeyField: RowKey{"awardId"},
				Fields:    []Field{{Name: "amount", Type: "number"}},
				On:        []string{"GrantAwarded", "AwardReversed"},
				RemovedBy: []string{"AwardReversed"}},
			{Collection: "flags", Key: "awardId", RowKeyField: RowKey{"awardId"},
				Fields: []Field{{Name: "reversed", Type: "bool", Derivation: &FieldDerivation{
					Kind: DerivationToggle, OnEventIDs: []string{"AwardReversed"}, OffEventIDs: []string{"GrantAwarded"}}}},
				On: []string{"GrantAwarded", "AwardReversed"}},
		},
	}
}

// Both Go projection shapes keyed by a rowKeyField compile, with no stream
// key left in them; the generated code is built in its own module.
func TestGoRowKeyFieldCompiles(t *testing.T) {
	files, err := grantRoundDomain().GenerateGo()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f.Source, "Projection struct") && strings.Contains(f.Source, "ev.AggregateID") {
			t.Errorf("%s still keys a row by the stream:\n%s", f.Name, f.Source)
		}
	}
	runGeneratedGo(t, grantRoundDomain(), "package grantRound\n")
}

// A search of such a view finds its rows: the generated projection writes them,
// the generated search indexes them, and the generated route is asked.
func TestGoSearchFindsRowsNamedByFields(t *testing.T) {
	d := grantRoundDomain()
	for i := range d.Commands {
		for j := range d.Commands[i].Events {
			d.Commands[i].Events[j].Fields = append(d.Commands[i].Events[j].Fields, Field{Name: "to", Type: "text"}, Field{Name: "note", Type: "text"})
		}
		d.Commands[i].Fields = append(d.Commands[i].Fields, Field{Name: "to", Type: "text"}, Field{Name: "note", Type: "text"})
	}
	rm := d.ReadModels[0]
	rm.Key, rm.RowKeyField, rm.Public = "rowId", RowKey{"awardId", "to"}, true
	rm.Fields = append(rm.Fields, Field{Name: "awardId", Type: "text"}, Field{Name: "to", Type: "text"}, Field{Name: "note", Type: "text"})
	rm.Filters = []ReadModelFilter{{Param: "q", Field: "note", Kind: FilterMatch, Mode: "contains"}}
	d.ReadModels = []ReadModel{rm}
	runGeneratedGo(t, d, searchBehaviour)
}

const searchBehaviour = `package grantRound

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/queryroute"
	"github.com/jamestryand/pocketcqrs/searchindex"
)

func TestSearch(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	awards := core.NewBaseCollection("awards")
	for _, f := range []string{"rowId", "awardId", "to", "note"} {
		awards.Fields.Add(&core.TextField{Name: f})
	}
	awards.Fields.Add(&core.NumberField{Name: "amount"})
	if err := app.Save(awards); err != nil {
		t.Fatal(err)
	}
	dir, ctx := t.TempDir(), t.Context()
	es, err := events.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	store, err := searchindex.Open(filepath.Join(dir, "search.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i, to := range []string{"ann", "b:ob"} {
		data, _ := json.Marshal(map[string]any{"awardId": "a1", "to": to, "amount": 5, "note": "for " + to})
		if _, err := es.Append(ctx, "grantRound", "g1", int64(i), []events.NewEvent{{Type: "GrantAwarded", Data: data}}); err != nil {
			t.Fatal(err)
		}
	}
	engine := consumers.NewEngine(es, nil)
	engine.Register(NewAwards(app))
	idx, err := searchindex.Register(ctx, engine, store, AwardsSearch, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	router, _ := apis.NewRouter(app)
	if err := queryroute.Register(&core.ServeEvent{App: app, Router: router}, AwardsQuery,
		queryroute.Config{Indexes: map[string]*searchindex.Index{"awards": idx}}); err != nil {
		t.Fatal(err)
	}
	mux, _ := router.BuildMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for q, want := range map[string]string{"ann": "a1:ann", "b:ob": "a1:b%3Aob"} {
		res, err := http.Get(srv.URL + "/api/cqrs/rm/awards?q=" + q)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var page struct{ Items []struct{ RowID, To string } }
		if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].RowID != want || page.Items[0].To != q {
			t.Fatalf("%s: %d %s", q, res.StatusCode, body)
		}
	}
}
`

// The same with a row named by two fields (schema 6.7.0).
func TestGoRowKeyOfSeveralFieldsCompiles(t *testing.T) {
	d := grantRoundDomain()
	for i := range d.ReadModels {
		d.ReadModels[i].Key, d.ReadModels[i].RowKeyField = "rowId", RowKey{"awardId", "amount"}
	}
	d.Commands[1].Fields = d.Commands[0].Fields
	d.Commands[1].Events[0].Fields = d.Commands[0].Fields
	runGeneratedGo(t, d, "package grantRound\n")
}
