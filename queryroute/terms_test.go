package queryroute_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/queryroute"
)

// A term is read as what its column holds: a yes or no, a day, a number. One that cannot be is refused, never answered
// with a page of nothing that looks like the truth. emschema's OpenAPI describes exactly this, so a change here changes that.
func TestATermIsReadAsItsColumn(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	col := core.NewBaseCollection("visits")
	col.Fields.Add(&core.TextField{Name: "visitId"}, &core.BoolField{Name: "paid"}, &core.DateField{Name: "at"}, &core.NumberField{Name: "cost"})
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		id   string
		paid bool
		at   string
		cost float64
	}{
		{"early", false, "2026-12-27 23:59:59.999Z", 1}, {"midnight", true, "2026-12-28 00:00:00.000Z", 2},
		{"noon", true, "2026-12-28 12:30:00.000Z", 2.5}, {"next", false, "2026-12-29 00:00:00.000Z", 0}, {"unset", false, "", 0},
	} {
		rec := core.NewRecord(col)
		rec.Set("visitId", v.id)
		rec.Set("paid", v.paid)
		rec.Set("at", v.at)
		rec.Set("cost", v.cost)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	spec := queryroute.Spec{Collection: "visits", Key: "visitId", Columns: []string{"visitId", "paid", "at", "cost"}, Public: true}
	if err := queryroute.Register(&core.ServeEvent{App: app, Router: router}, spec, queryroute.Config{}); err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	for _, c := range []struct{ term, value, body, want string }{
		{"paid", "true", "true", "midnight noon"},
		{"paid", "false", "false", "early next unset"},
		{"paid", "1", "1", "midnight noon"},
		{"paid", "0", "0", "early next unset"},
		{"at", "2026-12-28", `"2026-12-28"`, "midnight noon"},
		{"at", "2026-12-28 12:30:00.000Z", `"2026-12-28 12:30:00.000Z"`, "noon"},
		{"at", "2026-12-28T12:30:00Z", `"2026-12-28T12:30:00Z"`, "noon"},
		{"at", "2026-12-28T14:30:00+02:00", `"2026-12-28T14:30:00+02:00"`, "noon"},
		{"at", "2026-12-28T00:00:00Z", `"2026-12-28T00:00:00Z"`, "midnight"},
		{"at", "", `""`, "unset"},
		{"cost", "2.5", "2.5", "noon"},
		{"cost", "2.0", "2.0", "midnight"},
		{"paid", "yes", `"yes"`, "refused"},
		{"paid", "", `""`, "refused"},
		{"at", "2026-12", `"2026-12"`, "refused"},
		{"at", "2026-02-30", `"2026-02-30"`, "refused"},
		{"at", "28/12/2026", `"28/12/2026"`, "refused"},
		{"at", "true", "true", "refused"},
		{"cost", "two", `"two"`, "refused"},
		{"cost", "NaN", `"NaN"`, "refused"},
		{"cost", "true", "true", "refused"},
	} {
		read := func(resp *http.Response, err error) string {
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode == 400 {
				if !strings.Contains(string(b), "'"+c.term+"'") {
					t.Errorf("%s=%s: the refusal does not name the term: %s", c.term, c.value, b)
				}
				return "refused"
			}
			var p page
			if err := json.Unmarshal(b, &p); err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			var ids []string
			for _, it := range p.Items {
				ids = append(ids, it["visitId"].(string))
			}
			sort.Strings(ids)
			return strings.Join(ids, " ")
		}
		at := srv.URL + "/api/cqrs/rm/visits"
		if got := read(http.Get(at + "?" + c.term + "=" + url.QueryEscape(c.value))); got != c.want {
			t.Errorf("%s=%s in the address: %q, want %q", c.term, c.value, got, c.want)
		}
		if got := read(http.Post(at, "application/json", strings.NewReader(`{"`+c.term+`":`+c.body+`}`))); got != c.want {
			t.Errorf("%s: %s in the body: %q, want %q", c.term, c.body, got, c.want)
		}
	}
}
