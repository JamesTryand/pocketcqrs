// Package caller says who is calling: the one place that turns a signed-in
// record into a role, a subject id, and the actor its commands are recorded by.
//
// The command gateway, the authorization policies, the read routes and the http
// functions all ask here. One mirror cannot: a collection's access rule is a
// text PocketBase reads (scaffold's read rules), so a test there holds the two
// together.
package caller

import (
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

// Names are the auth-record fields and the collection a deployment keeps its
// callers' identity in.
type Names struct {
	// RoleField holds a caller's role (--cqrsRoleField); empty: "role".
	RoleField string
	// SubjectField holds a caller's subject id (--cqrsSubjectField); empty:
	// the record's own id is it.
	SubjectField string
	// ExternalCallers is the auth collection of the programs that bring the
	// answers of outbound calls; empty: there is none.
	ExternalCallers string
}

// Role is the caller's role, "" for none.
func (n Names) Role(auth *core.Record) string {
	if auth == nil {
		return ""
	}
	if n.RoleField == "" {
		return auth.GetString("role")
	}
	return auth.GetString(n.RoleField)
}

// Subject is the caller's own subject id, "" for none: what an owner is
// compared with. A field holding only spaces is none. (A read rule, which can
// only compare, would take it for an id: users.RefuseBlankSubject keeps one
// from being stored.)
func (n Names) Subject(auth *core.Record) string {
	if auth == nil {
		return ""
	}
	if n.SubjectField == "" {
		return auth.Id
	}
	if s := auth.GetString(n.SubjectField); strings.TrimSpace(s) != "" {
		return s
	}
	return ""
}

// External reports a caller of ExternalCallers.
func (n Names) External(auth *core.Record) bool {
	return auth != nil && n.ExternalCallers != "" && auth.Collection().Name == n.ExternalCallers
}

// Actor is who the caller's commands are recorded by: their subject id, so an
// owner is the same person to a read and to a command. A program of
// ExternalCallers is "extcall:<name>". A caller with no subject, or a program
// with no name, is "<collection>:<record id>" where a subject field is named,
// for a record's bare id may be chosen by whoever registers it and could be
// somebody's subject; and the record's id where none is.
func (n Names) Actor(auth *core.Record) string {
	if auth == nil {
		return ""
	}
	if n.External(auth) {
		if name := auth.GetString("name"); name != "" {
			return "extcall:" + name
		}
	} else if s := n.Subject(auth); s != "" {
		return s
	}
	if n.SubjectField == "" {
		return auth.Id
	}
	return auth.Collection().Name + ":" + auth.Id
}
