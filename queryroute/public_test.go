package queryroute_test

import (
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/queryroute"
)

// A public read model (schema 6.3.0): anyone reads every row on the read route, signed in or not.
var publicTickets = queryroute.Spec{
	Collection: "tickets",
	Key:        "ticketId",
	Columns:    []string{"ticketId", "agentId", "teamId"},
	Public:     true,
}

func TestAPublicReadModelIsReadWithoutSigningIn(t *testing.T) {
	srv, _, tokens := accessFixture(t, publicTickets)
	for who, token := range map[string]string{"anonymous": "", "an agent": tokens["a2"], "nobody": tokens["nobody"]} {
		code, keys := keysOf(t, srv, token, "/api/cqrs/rm/tickets")
		if code != 200 || keys != "t1,t2,t3,t4" {
			t.Errorf("%s: %d %q, want 200 and every row", who, code, keys)
		}
	}
}

// Without Public, the same spec with no access rule still needs a signed-in caller.
func TestWithoutPublicAnonymousIsStillRefused(t *testing.T) {
	spec := publicTickets
	spec.Public = false
	srv, _, tokens := accessFixture(t, spec)
	if code, _ := keysOf(t, srv, "", "/api/cqrs/rm/tickets"); code != 401 {
		t.Errorf("anonymous: %d, want 401", code)
	}
	if code, keys := keysOf(t, srv, tokens["a2"], "/api/cqrs/rm/tickets"); code != 200 || keys != "t1,t2,t3,t4" {
		t.Errorf("signed in: %d %q", code, keys)
	}
}

// Public never opens personal data, nor a read model that narrows who may read it: Register refuses both.
func TestPublicIsRefusedWithPersonalDataOrAnAccessRule(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	withPII := publicTickets
	withPII.PII = map[string]string{"teamId": "agentId"}
	withRole := publicTickets
	withRole.RequiredRole = []string{"supervisor"}
	for name, spec := range map[string]queryroute.Spec{"personal data": withPII, "a required role": withRole} {
		err := queryroute.Register(&core.ServeEvent{App: app, Router: router}, spec, queryroute.Config{
			ResolveOwnRole: func(*core.Record) string { return "" }})
		if err == nil || !strings.Contains(err.Error(), "public") {
			t.Errorf("%s: %v, want a refusal naming public", name, err)
		}
	}
}
