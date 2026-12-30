package scaffold

import (
	"slices"
	"strings"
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

// A program that listens to a system already has passed by every message no
// link named, so one it starts to listen to later is only heard from then on.
// A system it did not listen to is read from the beginning.
func TestANewListenerSaysWhatItPassedBy(t *testing.T) {
	joined := edges.In{ID: "j", FromSystem: "club", FromEvent: "member-joined", FromVersion: 1, Aggregate: "card", Command: "PrintCard",
		TargetField: "memberId", Fields: map[string]string{"memberId": "memberId"}, Derived: map[string]string{"order": "sequence"}}
	left := edges.In{ID: "l", FromSystem: "club", FromEvent: "member-left", FromVersion: 1, Aggregate: "card", Command: "StopCard",
		TargetFields: []string{"memberId", "clubId"}, Fields: map[string]string{"memberId": "memberId"}}
	file := func(ins ...edges.In) string {
		src, err := GenerateGoEdges("domain", "a", "cards", ins, nil)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	named, newer, more, other, letter := joined, joined, joined, joined, joined
	named.ID, newer.FromVersion, other.FromSystem, letter.Command = "renamed", 2, "gym", "WriteLetter"
	more.Fields = map[string]string{"memberId": "memberId", "name": "fullName"}
	again := `"member-left" from club is heard from now on: a program that has already run passed by the ones sent before`
	for name, c := range map[string]struct {
		was  string
		now  []edges.In
		want []string
	}{
		"the first table":       {"", []edges.In{joined}, nil},
		"the same":              {file(joined, left), []edges.In{joined, left}, nil},
		"one fewer":             {file(joined, left), []edges.In{left}, nil},
		"another id":            {file(joined), []edges.In{named}, nil},
		"a newer version":       {file(joined), []edges.In{newer}, nil}, // those sent meanwhile are held for it
		"a system not heard":    {file(joined), []edges.In{joined, other}, nil},
		"one more":              {file(joined), []edges.In{joined, left}, []string{again}},
		"on Windows":            {strings.ReplaceAll(file(joined), "\n", "\r\n"), []edges.In{joined, left}, []string{again}},
		"the same, more to do":  {file(joined), []edges.In{joined, letter}, []string{`"member-joined" from club sends WriteLetter from now on: the ones heard before did not`}},
		"a field more":          {file(joined), []edges.In{more}, []string{`PrintCard takes name from "member-joined" from now on: the ones heard before went without`}},
		"after none but a send": {file(), []edges.In{left}, nil},
	} {
		if got := NewlyHeard(c.was, c.now); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
