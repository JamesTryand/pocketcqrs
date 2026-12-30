package scaffold

import (
	"slices"
	"testing"

	"github.com/jamestryand/pocketcqrs/edges"
)

// A program that has already run is past the events recorded before a link
// was made: they are never sent, so making the link says so.
func TestANewLinkSaysWhatItLeavesOut(t *testing.T) {
	joined := edges.Out{EventType: "MemberJoined", System: "club", Event: "member-joined", Version: 1, Fields: []string{"memberId", "name"}}
	left := edges.Out{EventType: "MemberLeft", System: "club", Event: "member-left", Version: 1, Fields: []string{"memberId"}}
	file := func(outs ...edges.Out) string {
		src, err := GenerateGoEdges("domain", "a", "club", nil, outs)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	more, newer := joined, joined
	more.Fields, newer.Version = []string{"memberId", "name", "town"}, 2
	fewer := joined
	fewer.Fields = []string{"memberId"}
	for name, c := range map[string]struct {
		was  string
		now  []edges.Out
		want []string
	}{
		"the first table": {"", []edges.Out{joined}, nil},
		"the same":        {file(joined, left), []edges.Out{joined, left}, nil},
		"one fewer":       {file(joined, left), []edges.Out{joined}, nil},
		"a field fewer":   {file(joined), []edges.Out{fewer}, nil},
		"one more":        {file(joined), []edges.Out{joined, left}, []string{`"member-left" is published from now on: a program that has already run does not send the ones it recorded before`}},
		"after none":      {file(), []edges.Out{left}, []string{`"member-left" is published from now on: a program that has already run does not send the ones it recorded before`}},
		"a field more":    {file(joined), []edges.Out{more}, []string{`"member-joined" carries town from now on: the ones already sent went without`}},
		"another version": {file(joined), []edges.Out{newer}, []string{`"member-joined" is sent as version 2 from now on: the ones already sent went as version 1`}},
	} {
		if got := NewlyPublished(c.was, c.now); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
