package emschema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/edges"
	"github.com/jamestryand/pocketcqrs/scaffold"
)

// lendingJoinedDoc is receivedDoc's lending with an integer field for the
// sender's stream position.
const lendingJoinedDoc = `{
  "eventModelingSchemaVersion": "6.1.0",
  "id": "lending", "name": "Lending",
  "swimlanes": [{ "id": "lending", "name": "Lending", "kind": "system" }],
  "events": {
    "borrower-registered": { "name": "Borrower Registered", "swimlaneId": "lending", "aggregate": "borrower",
      "fields": [{ "name": "borrowerId", "type": "string", "idAttribute": true }, { "name": "branchId", "type": "string" },
                 { "name": "joinedAt", "type": "integer", "optional": true }] }
  },
  "commands": {
    "register-borrower": { "name": "Register Borrower", "aggregate": "borrower", "public": { "version": 1 },
      "fields": [{ "name": "borrowerId", "type": "string", "idAttribute": true }, { "name": "branchId", "type": "string" },
                 { "name": "joinedAt", "type": "integer", "optional": true }] }
  },
  "slices": [{
    "id": "register", "name": "Register a borrower", "pattern": "stateChange", "swimlaneId": "lending",
    "status": "created", "commandId": "register-borrower", "eventIds": ["borrower-registered"],
    "scenarios": [{ "id": "registers", "name": "registers", "kind": "stateChange", "given": [],
      "when": { "commandId": "register-borrower", "data": { "borrowerId": "b-1", "branchId": "north", "joinedAt": 1 } },
      "then": { "events": [{ "eventId": "borrower-registered", "data": { "borrowerId": "b-1", "branchId": "north", "joinedAt": 1 } }] } }]
  }]
}`

// joinedEdge (coordinating document 0.4.0): the target id joins two fields,
// and the edge derives it and the sender's stream position into the command.
// The example is architecture-check.test.js's and dotnetcqrs's.
const joinedEdge = `{ "id": "member-becomes-borrower", "kind": "internal",
  "from": { "system": "members", "event": "member-joined", "version": 1 },
  "to": { "system": "lending", "command": "register-borrower" },
  "targetId": ["branchId", "memberId"], "fields": { "branchId": "branchId" },
  "derived": { "borrowerId": "targetId", "joinedAt": "sequence" },
  "examples": [{ "name": "the joined id and the position cross", "sequence": 4,
    "given": { "memberId": "m:1%", "branchId": "north", "email": "reader@example.org" },
    "then": { "targetId": "north:m%3A1%25", "fields": { "borrowerId": "north:m%3A1%25", "branchId": "north", "joinedAt": 4 } } }] }`

func joinedEdgesOf(t *testing.T, edge, system string) (*SystemEdges, error) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	members := write("members.eventmodel.json", membersDoc)
	lending := write("lending.eventmodel.json", lendingJoinedDoc)
	arch := write("library.architecture.json", `{
  "architectureSchemaVersion": "0.4.0", "id": "library", "name": "Library",
  "systems": {
    "members": { "name": "Members", "document": { "path": "members.eventmodel.json" } },
    "lending": { "name": "Lending", "document": { "path": "lending.eventmodel.json" } }
  },
  "edges": [`+edge+`]
}`)
	a, err := LoadArchitecture(arch)
	if err != nil {
		t.Fatal(err)
	}
	docPath := lending
	if system == "members" {
		docPath = members
	}
	doc, err := Load(docPath)
	if err != nil {
		t.Fatal(err)
	}
	return EdgesFor(a, system, doc, docPath, Options{})
}

func TestATargetOfSeveralFieldsAndDerivedFieldsAreGenerated(t *testing.T) {
	se, err := joinedEdgesOf(t, joinedEdge, "lending")
	if err != nil {
		t.Fatal(err)
	}
	in := se.In[0]
	if in.TargetField != "" || strings.Join(in.TargetFields, ",") != "branchId,memberId" ||
		in.Derived["borrowerId"] != edges.DerivedTargetID || in.Derived["joinedAt"] != edges.DerivedSequence {
		t.Fatalf("got %+v", in)
	}
	if len(se.Examples) != 1 || !se.Examples[0].Passed {
		t.Fatalf("the example did not hold: %+v", se.Examples)
	}
	src, err := scaffold.GenerateGoEdges("domain", se.Architecture, se.System, se.In, se.Out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`TargetFields: []string{"branchId", "memberId"}`,
		`Derived: map[string]string{"borrowerId": "targetId", "joinedAt": "sequence"}`} {
		if !strings.Contains(src, want) {
			t.Errorf("edges.go lacks %s:\n%s", want, src)
		}
	}
	// the sender publishes both fields the id is made of
	out, err := joinedEdgesOf(t, joinedEdge, "members")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(out.Out[0].Fields, ",") != "branchId,memberId" {
		t.Errorf("published %v", out.Out[0].Fields)
	}
}

// An edge using neither addition is generated as before: no new keys.
func TestAnEdgeWithoutTheAdditionsIsGeneratedAsBefore(t *testing.T) {
	se, err := edgesOf(t, memberBecomesBorrower, "lending")
	if err != nil {
		t.Fatal(err)
	}
	src, err := scaffold.GenerateGoEdges("domain", se.Architecture, se.System, se.In, se.Out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(src, "TargetFields") || strings.Contains(src, "Derived") {
		t.Errorf("an edge without the additions changed:\n%s", src)
	}
}

func TestWhatADerivedFieldMayNotBeIsRefused(t *testing.T) {
	for _, c := range []struct{ name, from, to, want string }{
		{"a field the command lacks", `"joinedAt": "sequence" }`, `"joinedAt": "sequence", "position": "sequence" }`,
			`command "register-borrower" has no field "position"`},
		{"mapped and derived", `"fields": { "branchId": "branchId" }`, `"fields": { "branchId": "branchId", "borrowerId": "memberId" }`,
			`"borrowerId" is both mapped from "memberId" and derived`},
		{"the sequence into text", `"joinedAt": "sequence" }`, `"joinedAt": "sequence", "branchId": "sequence" }`,
			`"branchId" is string, but the sequence is one integer`},
		{"the target id into a number", `"joinedAt": "sequence" }`, `"joinedAt": "targetId" }`,
			`"joinedAt" is integer, but the targetId is one string`},
		{"neither", `"joinedAt": "sequence" }`, `"joinedAt": "position" }`, `which is neither "targetId" nor "sequence"`},
		{"an example without the sequence", `"sequence": 4,`, ``, "carries no sequence"},
		{"a joined value empty", `"branchId": "north", "email"`, `"branchId": "", "email"`, "no value for the target field"},
	} {
		t.Run(c.name, func(t *testing.T) {
			broken := strings.Replace(joinedEdge, c.from, c.to, 1)
			if broken == joinedEdge {
				t.Fatalf("the break did not apply: %s", c.from)
			}
			_, err := joinedEdgesOf(t, broken, "lending")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
	// an example giving a sequence to an edge deriving none
	given := strings.Replace(memberBecomesBorrower, `"examples": [{ "name": "a member becomes a borrower, their email stays",`,
		`"examples": [{ "name": "a member becomes a borrower, their email stays", "sequence": 2,`, 1)
	if _, err := edgesOf(t, given, "lending"); err == nil || !strings.Contains(err.Error(), "does not derive") {
		t.Fatalf("want the stray sequence refused, got %v", err)
	}
}
