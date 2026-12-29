package emschema

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/functions"
)

// What each command must carry reaches the running server unchanged: the
// fields its document does not call optional, and which one is the id it is
// sent to, by both roads (a compiled program's document, a JavaScript
// decider's //@request lines).
func TestWhatACommandNeedsReachesTheLoadedDecider(t *testing.T) {
	src := strings.Replace(authorizeDoc(), `{"name":"priority","type":"string"}],
			"fieldGatedRole"`, `{"name":"priority","type":"string","optional":true}],
			"fieldGatedRole"`, 1)
	doc, err := Load(writeDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	want := map[cmdauth.Key]cmdauth.Request{
		{Aggregate: "ticket", Command: "OpenTicket"}:     {ID: "ticketId", Needs: []string{"ticketId", "teamId"}},
		{Aggregate: "ticket", Command: "EscalateTicket"}: {ID: "ticketId", Needs: []string{"ticketId"}},
		{Aggregate: "ticket", Command: "NoteTicket"}:     {ID: "ticketId", Needs: []string{"ticketId"}},
	}
	if got := CommandRequests(doc); !reflect.DeepEqual(got, want) {
		t.Fatalf("from the document:\n got %v\nwant %v", got, want)
	}

	mapped, err := Map(doc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := mapped.Domains[0].Generate()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.Name), []byte(f.Source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := functions.LoadDir(functions.NewGojaRuntime(nil), nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	specs := map[string]*functions.DeciderSpec{}
	for _, s := range loaded.Deciders {
		specs[s.Aggregate] = s
	}
	if got := functions.CommandRequests(specs); !reflect.DeepEqual(got, want) {
		t.Fatalf("from the generated decider:\n got %v\nwant %v", got, want)
	}
}

// A field that an accepted scenario leaves out may be left out by a request,
// as in the OpenAPI file: a document never refuses what it shows accepted.
func TestWhatAnAcceptedScenarioLeavesOutIsNotNeeded(t *testing.T) {
	doc, err := Load(fixture(t, "examples/outcome-copies.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := CommandRequests(doc)[cmdauth.Key{Aggregate: "parcel", Command: "ShipParcel"}]
	if want := (cmdauth.Request{ID: "parcelId", Needs: []string{"parcelId"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
