package functions

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/caller"
)

// An http function is told who is calling by the id their reads and commands
// go by, beside the record's own.
func TestAnHTTPFunctionKnowsItsCallerAsCommandsDo(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	people := core.NewAuthCollection("people")
	people.Fields.Add(&core.TextField{Name: "subject"})
	if err := app.Save(people); err != nil {
		t.Fatal(err)
	}
	reg := NewHTTPRegistry(NewGojaRuntime(nil))
	reg.Callers = caller.Names{SubjectField: "subject"}
	reg.register("who", compile(t, `function handle(request) {
		return {status: 200, body: request.auth.id + "|" + request.auth.collection + "|" + request.auth.subject}
	}`))
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterHTTPRoutes(&core.ServeEvent{App: app, Router: router}, reg, true)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for email, subject := range map[string]string{"ann@people.example": "ann-1", "bob@people.example": ""} {
		rec := core.NewRecord(people)
		rec.SetEmail(email)
		rec.SetRandomPassword()
		rec.Set("subject", subject)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
		token, err := rec.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/fn/who", nil)
		req.Header.Set("Authorization", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want := `"` + rec.Id + "|people|" + subject + `"`; resp.StatusCode != http.StatusOK || string(raw) != want+"\n" && string(raw) != want {
			t.Errorf("%d %s, want %s", resp.StatusCode, raw, want)
		}
	}
}
