package caller

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

func TestWhoTheCallerIs(t *testing.T) {
	superusers := core.NewAuthCollection("_superusers")
	people := core.NewAuthCollection("buyers")
	people.Fields.Add(&core.TextField{Name: "subject"})
	calls := core.NewAuthCollection("calls")
	calls.Fields.Add(&core.TextField{Name: "subject"}, &core.TextField{Name: "name"})
	of := func(in *core.Collection, subject, name string) *core.Record {
		r := core.NewRecord(in)
		r.Id = "r1"
		r.Set("subject", subject)
		r.Set("name", name)
		return r
	}
	named := Names{SubjectField: "subject", ExternalCallers: "calls"}
	for _, c := range []struct {
		what           string
		names          Names
		auth           *core.Record
		subject, actor string
	}{
		{"nobody", named, nil, "", ""},
		{"no field named", Names{}, of(people, "ann-1", ""), "r1", "r1"},
		{"a subject", named, of(people, "ann-1", ""), "ann-1", "ann-1"},
		{"no subject", named, of(people, "", ""), "", "buyers:r1"},
		{"a blank subject", named, of(people, "  ", ""), "", "buyers:r1"},
		{"an outbound call's caller", named, of(calls, "ann-1", "post"), "ann-1", "extcall:post"},
		{"one with no name", named, of(calls, "ann-1", ""), "ann-1", "calls:r1"},
		{"one, no field named", Names{ExternalCallers: "calls"}, of(calls, "", "post"), "r1", "extcall:post"},
		{"one with no name, no field named", Names{ExternalCallers: "calls"}, of(calls, "", ""), "r1", "r1"},
		{"a collection without the field", named, of(superusers, "", ""), "", "_superusers:r1"},
	} {
		if got := c.names.Subject(c.auth); got != c.subject {
			t.Errorf("%s: the subject is %q, want %q", c.what, got, c.subject)
		}
		if got := c.names.Actor(c.auth); got != c.actor {
			t.Errorf("%s: the actor is %q, want %q", c.what, got, c.actor)
		}
	}
}

func TestTheCallersRole(t *testing.T) {
	people := core.NewAuthCollection("buyers")
	people.Fields.Add(&core.TextField{Name: "role"}, &core.TextField{Name: "job"})
	ann := core.NewRecord(people)
	ann.Set("role", "member")
	ann.Set("job", "manager")
	for field, want := range map[string]string{"": "member", "role": "member", "job": "manager", "none": ""} {
		if got := (Names{RoleField: field}).Role(ann); got != want {
			t.Errorf("role field %q: %q, want %q", field, got, want)
		}
	}
	if got := (Names{}).Role(nil); got != "" {
		t.Errorf("nobody has the role %q", got)
	}
}
