package signin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/gateway"
)

// Who owns something is asked in two places: read rules compare the owner with
// the caller's subject id, and an aggregate that knows its owner
// (requiredOwnership.stateField) compares it with the command's actor. A person
// passed on by a frontend has to be the same one to both, by the id that other
// programs know them by.
func TestAnOwnerIsTheSameToReadsAndToCommands(t *testing.T) {
	s := newServer(t)
	v, err := New(Config{Issuer: s.issuer, Audiences: []string{"the-app"}, Role: "member", SubjectField: "subject"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	if err := v.EnsureCollection(app); err != nil {
		t.Fatal(err)
	}
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	registry := decider.NewRegistry(store)
	const owner = "somebody" // as the program that sold it says
	decider.Register(registry, "journal", &decider.Decider[struct{}]{
		InitialState: func() struct{} { return struct{}{} },
		Decide: func(cmd decider.Command, _ struct{}) ([]events.NewEvent, error) { // as the generator writes it
			if owner != cmd.Actor {
				return nil, decider.Forbidden("this is not your journal")
			}
			return []events.NewEvent{{Type: "Logged", Data: json.RawMessage("{}")}}, nil
		},
		Evolve: func(s struct{}, _ events.Event) (struct{}, error) { return s, nil },
	})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	e := &core.ServeEvent{App: app, Router: router}
	Register(e, v)
	gateway.RegisterRoutes(e, registry, gateway.Config{SubjectField: "subject"})
	router.GET("/own", func(re *core.RequestEvent) error {
		return re.JSON(http.StatusOK, map[string]any{"own": re.Auth.GetString("subject")})
	}).Bind(apis.RequireAuth())
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	token := s.token(t, nil)
	if _, who := get(t, srv.URL+"/own", token); who["own"] != owner {
		t.Errorf("to a read they are %v, want %s", who["own"], owner)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cqrs/journal/j1/Log", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if raw, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK {
		t.Errorf("their own command: %d %s", resp.StatusCode, raw)
	}
}
