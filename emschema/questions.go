package emschema

import (
	"fmt"
	"sort"
	"strings"
)

// Question (schema 6.5.0) is a message not worked out yet: it holds a place
// in the flow until events replace it. What starts an automation, and what a
// read model is built from, may name it where they would name an event.
type Question struct {
	Name string `json:"name"`
	// Note is read by people. Nothing here acts on what it says.
	Note       string   `json:"note"`
	After      []string `json:"after,omitempty"`
	ReplacedBy []string `json:"replacedBy,omitempty"`
	Decided    string   `json:"decided,omitempty"`
}

// Open says whether the question still waits for its answer.
func (q Question) Open() bool { return len(q.ReplacedBy) == 0 }

// OpenQuestions is the ids of the document's open questions, sorted. A
// release has none: a flow with a step missing must be stopped there, never by
// code that is already running.
func (d *Document) OpenQuestions() []string {
	var open []string
	for id, q := range d.Questions {
		if q.Open() {
			open = append(open, id)
		}
	}
	sort.Strings(open)
	return open
}

// questionsAside is what reading the document did about its questions, for
// Lint to report: the document it checks no longer holds what was left out.
type questionsAside struct {
	errors   []string
	warnings []string
}

// setQuestionsAside leaves out what cannot be generated while a question is
// open, so that nothing after the load has to know about questions: each
// automation one starts (even one that other events start too: half a step is
// not the step), and the question's place in each read model.
func (d *Document) setQuestionsAside() {
	if len(d.Questions) == 0 {
		return
	}
	a := &questionsAside{}
	d.aside = a
	errorf := func(format string, args ...any) { a.errors = append(a.errors, fmt.Sprintf(format, args...)) }
	ids := make([]string, 0, len(d.Questions))
	for id := range d.Questions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		q := d.Questions[id]
		if _, ok := d.Events[id]; ok {
			errorf("%q is both an event and a question", id)
		}
		for _, list := range []struct {
			key string
			ids []string
		}{{"after", q.After}, {"replacedBy", q.ReplacedBy}} {
			for _, ev := range list.ids {
				if _, ok := d.Events[ev]; !ok {
					errorf("question %q: %s names event %q, which does not exist", id, list.key, ev)
				}
			}
		}
	}

	// split keeps the events of a list, and returns the open questions in it
	split := func(where string, list []string) (events, open []string) {
		for _, id := range list {
			q, ok := d.Questions[id]
			switch {
			case !ok:
				events = append(events, id)
			case q.Open():
				open = append(open, id)
			default:
				errorf("%s names question %q, which is answered: name the event that took its place (%s)",
					where, id, strings.Join(q.ReplacedBy, ", "))
			}
		}
		return events, open
	}

	waiting := map[string][]string{} // question -> what it holds back
	var kept []Slice
	left := map[string]bool{} // the commands of the slices left out
	for _, s := range d.Slices {
		events, open := split(fmt.Sprintf("slice %q", s.ID), s.TriggerEventIDs)
		if len(open) == 0 {
			s.TriggerEventIDs = events
			kept = append(kept, s)
			continue
		}
		left[s.CommandID] = true
		for _, q := range open {
			waiting[q] = append(waiting[q], fmt.Sprintf("slice %q is left out", s.ID))
		}
	}
	d.Slices = kept
	for _, s := range kept {
		delete(left, s.CommandID)
	}
	if len(left) > 0 {
		commands := map[string]Command{}
		for id, c := range d.Commands {
			if !left[id] {
				commands[id] = c
			}
		}
		d.Commands = commands
	}

	views := make([]string, 0, len(d.ReadModels))
	for id := range d.ReadModels {
		views = append(views, id)
	}
	sort.Strings(views)
	for _, id := range views {
		rm := d.ReadModels[id]
		events, open := split(fmt.Sprintf("read model %q", id), rm.BuiltFromEventIDs)
		if len(open) == 0 {
			continue
		}
		rm.BuiltFromEventIDs = events
		d.ReadModels[id] = rm
		for _, q := range open {
			waiting[q] = append(waiting[q], fmt.Sprintf("read model %q is built without it", id))
		}
	}

	for _, id := range d.OpenQuestions() {
		held := "nothing waits for it"
		if len(waiting[id]) > 0 {
			held = strings.Join(waiting[id], "; ")
		}
		a.warnings = append(a.warnings, fmt.Sprintf("question %q is open (%s): %s", id, d.Questions[id].Name, held))
	}
}
