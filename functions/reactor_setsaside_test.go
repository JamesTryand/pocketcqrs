package functions

import (
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
)

// A JS reactor sets aside as a Go reactor does (v0.41.0): a reaction that
// keeps failing for any reason but its target's refusal is kept as a dead
// letter after the engine's retries, and the reactor goes on.
func TestAJSReactorSetsAsideAsAGoReactorDoes(t *testing.T) {
	var c consumers.Consumer = &ReactorSpec{Reactor: "offerHolding"}
	s, ok := c.(consumers.SetsAside)
	if !ok || !s.SetsAside() {
		t.Fatal("a JS reactor must set aside, or one failing reaction stops it")
	}
	if _, commits := c.(consumers.Committer); commits {
		t.Fatal("a reactor that commits its own position cannot be set aside")
	}
}
