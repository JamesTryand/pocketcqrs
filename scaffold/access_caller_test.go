package scaffold

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	"github.com/jamestryand/pocketcqrs/caller"
)

// A read rule is a text PocketBase reads, so it cannot ask package caller who
// is calling. This holds the two to one answer, whichever fields are named.
func TestAReadRuleKnowsACallerAsTheCallerPackageDoes(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	people := core.NewAuthCollection("people")
	people.Fields.Add(&core.TextField{Name: "role"}, &core.TextField{Name: "job"}, &core.TextField{Name: "subject"})
	tickets := core.NewBaseCollection("tickets")
	tickets.Fields.Add(&core.TextField{Name: "owner"})
	for _, c := range []*core.Collection{people, tickets} {
		if err := app.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	save := func(in *core.Collection, set map[string]string) *core.Record {
		t.Helper()
		r := core.NewRecord(in)
		for k, v := range set {
			r.Set(k, v)
		}
		if in.IsAuth() {
			r.SetRandomPassword()
		}
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	callers := []*core.Record{nil,
		save(people, map[string]string{"id": "annrecordid0001", "email": "a@people.example", "subject": "ann-1", "role": "member", "job": "lead"}),
		save(people, map[string]string{"id": "bobrecordid0001", "email": "b@people.example", "role": "lead"}),
		save(people, map[string]string{"id": "catrecordid0001", "email": "c@people.example", "subject": " "}),
	}
	owners := []string{"", "ann-1", "annrecordid0001", "bobrecordid0001", "catrecordid0001"}
	for _, names := range []caller.Names{{}, {SubjectField: "subject"}, {RoleField: "job", SubjectField: "subject"}} {
		rule, ok := (Domain{RoleField: names.RoleField, SubjectField: names.SubjectField}).readRule(ReadModel{
			RequiredRole: []string{"lead"}, SelfAccess: &SelfAccess{SubjectField: "owner"}})
		if !ok {
			t.Fatal("no rule")
		}
		for _, owner := range owners {
			ticket := save(tickets, map[string]string{"owner": owner})
			for _, who := range callers {
				got, err := app.CanAccessRecord(ticket, &core.RequestInfo{Auth: who}, &rule)
				if err != nil {
					t.Fatal(err)
				}
				subject := names.Subject(who)
				want := names.Role(who) == "lead" || subject != "" && subject == owner
				if got != want {
					t.Errorf("%+v, a row of %q, caller %q: the rule says %v, package caller %v (%s)", names, owner, subject, got, want, rule)
				}
			}
		}
	}
}
