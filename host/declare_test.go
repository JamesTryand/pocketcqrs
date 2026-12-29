package host

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/emschema"
)

// Two documents may hold the same command, but not two answers to what a
// request for it must carry: the later would silently win.
func TestOneCommandInTwoDocumentsMustAskAlike(t *testing.T) {
	load := func() *emschema.Document {
		doc, err := emschema.Load(filepath.Join("..", "testdata", "eventmodelschema", "examples", "outcome-copies.json"))
		if err != nil {
			t.Fatal(err)
		}
		for id, c := range doc.Commands {
			c.RequiredRole = nil // a permission may not be declared twice at all
			doc.Commands[id] = c
		}
		return doc
	}
	h := &Host{}
	for range 2 {
		if err := h.DeclareCommands(load()); err != nil {
			t.Fatal(err)
		}
	}
	other := load()
	for _, c := range other.Commands {
		for i := range c.Fields {
			c.Fields[i].Optional = true
		}
	}
	if err := h.DeclareCommands(other); err == nil || !strings.Contains(err.Error(), "is declared twice, and not alike") {
		t.Fatalf("got %v", err)
	}
}
