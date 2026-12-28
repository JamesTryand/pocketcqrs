package gateway_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/authorize"
	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/gateway"
)

// An owner is compared with the caller in two places: a read model's row with
// the caller's own subject id (requiredOwnership.via, selfAccess), and an
// aggregate's own state with the command's actor (stateField). Where a
// deployment keeps that id in a field of its own (--cqrsSubjectField), the two
// have to name one person the same. No sign-in from elsewhere is in this.
func TestAnOwnerIsTheSameToAReadModelAndToAnAggregate(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	people := core.NewAuthCollection("buyers")
	people.Fields.Add(&core.TextField{Name: "subject"})
	things := core.NewBaseCollection("things")
	things.Fields.Add(&core.TextField{Name: "thingId"}, &core.TextField{Name: "ownerId"})
	for _, c := range []*core.Collection{people, things} {
		if err := app.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	ann := core.NewRecord(people)
	ann.Set("email", "ann@people.example")
	ann.Set("subject", "ann-1")
	ann.SetRandomPassword()
	hers := core.NewRecord(things)
	hers.Set("thingId", "t1")
	hers.Set("ownerId", "ann-1")
	for _, r := range []*core.Record{ann, hers} {
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	token, err := ann.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	registry := decider.NewRegistry(store)
	decider.Register(registry, "thing", &decider.Decider[struct{}]{
		InitialState: func() struct{} { return struct{}{} },
		Decide: func(cmd decider.Command, _ struct{}) ([]events.NewEvent, error) {
			if cmd.Name == "ByState" && cmd.Actor != "ann-1" { // as the generator writes it
				return nil, decider.Forbidden("not yours")
			}
			return []events.NewEvent{{Type: "Done", Data: json.RawMessage("{}")}}, nil
		},
		Evolve: func(s struct{}, _ events.Event) (struct{}, error) { return s, nil },
	})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	gateway.RegisterRoutes(&core.ServeEvent{App: app, Router: router}, registry, gateway.Config{
		SubjectField: "subject",
		Authorize: authorize.StockWith(authorize.StockConfig{SubjectField: "subject", Fixed: map[authorize.Key]authorize.Policy{
			{Aggregate: "thing", Command: "ByView"}: {Ownership: &cmdauth.OwnershipPolicy{Collection: "things", KeyField: "thingId", OwnerField: "ownerId"}},
		}}),
	})
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for _, command := range []string{"ByView", "ByState"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cqrs/thing/t1/"+command, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d %s", command, resp.StatusCode, raw)
		}
	}
}

// Who a command is recorded as, by what the caller's record holds.
func TestWhoACommandIsRecordedAs(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	people := core.NewAuthCollection("buyers")
	people.Fields.Add(&core.TextField{Name: "subject"})
	machines := core.NewAuthCollection("machines")
	calls := core.NewAuthCollection("calls")
	calls.Fields.Add(&core.TextField{Name: "name"}, &core.TextField{Name: "subject"})
	for _, c := range []*core.Collection{people, machines, calls} {
		if err := app.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	registry := decider.NewRegistry(store)
	decider.Register(registry, "thing", &decider.Decider[struct{}]{
		InitialState: func() struct{} { return struct{}{} },
		Decide: func(decider.Command, struct{}) ([]events.NewEvent, error) {
			return []events.NewEvent{{Type: "Done", Data: json.RawMessage("{}")}}, nil
		},
		Evolve: func(s struct{}, _ events.Event) (struct{}, error) { return s, nil },
	})
	const ownID, apart = "the record's id", "its collection and the record's id"
	for i, c := range []struct {
		name, field   string
		in            *core.Collection
		subject, call string
		id            string
		want          string // "" is refused
	}{
		{name: "a subject", field: "subject", in: people, subject: "ann-1", want: "ann-1"},
		{name: "no field named", in: people, subject: "ann-1", want: ownID},
		{name: "a blank subject", field: "subject", in: people, subject: "  ", want: apart},
		{name: "a collection without the field", field: "subject", in: machines, want: apart},
		{name: "a record whose id is somebody's subject", field: "subject", in: people, id: "victimsubject01", want: "buyers:victimsubject01"},
		{name: "an outbound call's caller", field: "subject", in: calls, call: "post", subject: "ann-1", want: "extcall:post"},
		{name: "an outbound call's caller with no name", field: "subject", in: calls, subject: "ann-1", want: apart},
		{name: "a reactor's name", field: "subject", in: people, subject: "Reactor:billing"},
		{name: "an outbound call's name", field: "subject", in: people, subject: "extcall:post"},
		{name: "the platform's name", field: "subject", in: people, subject: "system:clock"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := core.NewRecord(c.in)
			if c.id != "" {
				rec.Id = c.id // as anybody may choose who registers
			}
			rec.Set("email", fmt.Sprintf("caller%d@people.example", i))
			rec.Set("subject", c.subject)
			rec.Set("name", c.call)
			rec.SetRandomPassword()
			if err := app.Save(rec); err != nil {
				t.Fatal(err)
			}
			token, err := rec.NewAuthToken()
			if err != nil {
				t.Fatal(err)
			}
			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			gateway.RegisterRoutes(&core.ServeEvent{App: app, Router: router}, registry,
				gateway.Config{SubjectField: c.field, ExternalCallerCollection: "calls"})
			mux, err := router.BuildMux()
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(mux)
			defer srv.Close()
			stream := fmt.Sprintf("t%d", i)
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cqrs/thing/"+stream+"/Do", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if c.want == "" {
				logged, err := store.LoadStream(t.Context(), "thing", stream)
				if resp.StatusCode != http.StatusForbidden || err != nil || len(logged) != 0 {
					t.Fatalf("%d %s, %d events, %v; want 403 and nothing recorded", resp.StatusCode, raw, len(logged), err)
				}
				return
			}
			want := c.want
			switch want {
			case ownID:
				want = rec.Id
			case apart:
				want = c.in.Name + ":" + rec.Id
			}
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"actor":"`+want+`"`) {
				t.Errorf("%d %s; want the actor %s", resp.StatusCode, raw, want)
			}
		})
	}
}
