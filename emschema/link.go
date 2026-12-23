package emschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/jamestryand/pocketcqrs/edges"
	"github.com/jamestryand/pocketcqrs/events"
)

// A link between two systems, tested in code only: no server, carrier or
// container. LinkSend runs the sender's own scenarios and returns the messages
// its code really publishes; LinkReceive gives those messages to the
// receiver's code, starting from the receiver's own scenarios. Between them is
// only edgeMessage JSON, the contract both runtimes read, so either end may be
// pocketcqrs (JS or Go) or dotnetcqrs.

// LinkResult is one check of one edge.
type LinkResult struct {
	Edge string
	// Name is the message checked (its id: the sender's scenario and event).
	Name   string
	Passed bool
	// Hand: the outcome is a hand-written hook's, which only the host's own
	// code decides (VerifyOptions.Host). Neither a pass nor a failure.
	Hand bool
	// Dropped: the message names no target, so a carrier drops it. Neither a
	// pass nor a failure, unless every message of the edge is.
	Dropped bool
	Detail  string
}

// LinkSend runs the scenarios of doc that record an event an edge out of this
// system starts from (only the edges named, when any are), against the code
// opts names, and returns each such event as the message it is published as.
// An edge whose event no scenario records is a failure: nothing tests it.
func LinkSend(doc *Document, mapped *Mapped, dir string, opts VerifyOptions, se *SystemEdges, only []string) ([]edges.Message, []LinkResult, error) {
	from := make([]EdgeFrom, 0, len(se.From))
	ids := make([]string, 0, len(se.From))
	for _, f := range se.From {
		ids = append(ids, f.ID)
		if len(only) == 0 || slices.Contains(only, f.ID) {
			from = append(from, f)
		}
	}
	if err := knownEdges(only, ids, "out of", se.System); err != nil {
		return nil, nil, err
	}

	selected := *doc
	selected.Slices = make([]Slice, len(doc.Slices))
	for i, s := range doc.Slices {
		all := s.Scenarios
		s.Scenarios = nil
		for _, sc := range all {
			if sc.Kind != KindStateChange {
				continue
			}
			then, err := sc.EventsThen()
			if err == nil && slices.ContainsFunc(then.Events, func(e EventRef) bool {
				return slices.ContainsFunc(from, func(f EdgeFrom) bool { return f.Event == e.EventID })
			}) {
				s.Scenarios = append(s.Scenarios, sc)
			}
		}
		selected.Slices[i] = s
	}
	results, err := VerifyWith(&selected, mapped, dir, opts)
	if err != nil {
		return nil, nil, err
	}

	var msgs []edges.Message
	for _, r := range results {
		// a scenario that fails does not say what the system sends
		if !r.Passed {
			continue
		}
		for _, ev := range r.Produced {
			m, ok, err := edges.Publish(se.Out, ev)
			if err != nil {
				return nil, nil, err
			}
			if ok && slices.ContainsFunc(from, func(f EdgeFrom) bool { return f.Event == m.Event && f.Version == m.Version }) {
				msgs = append(msgs, m)
			}
		}
	}

	var out []LinkResult
	for _, f := range from {
		n := 0
		for _, m := range msgs {
			if m.Event == f.Event && m.Version == f.Version {
				n++
			}
		}
		res := LinkResult{Edge: f.ID, Name: f.Event, Passed: n > 0, Detail: fmt.Sprintf("%d message(s)", n)}
		if n == 0 {
			res.Detail = fmt.Sprintf("no scenario records %q, so nothing shows what is sent", f.Event)
			var why []string
			for _, s := range selected.Slices {
				for _, sc := range s.Scenarios {
					then, _ := sc.EventsThen()
					if !slices.ContainsFunc(then.Events, func(e EventRef) bool { return e.EventID == f.Event }) {
						continue
					}
					for _, r := range results {
						if r.SliceID == s.ID && r.ScenarioID == sc.ID {
							res.Hand = res.Hand || r.Hand
							why = append(why, sc.ID+": "+r.Detail)
						}
					}
				}
			}
			if len(why) > 0 {
				res.Detail = "no scenario recording it passes: " + strings.Join(why, "; ")
			}
		}
		out = append(out, res)
	}
	return msgs, out, nil
}

// LinkReceive gives each message to the edges into this system it starts (only
// the edges named, when any are), as a host's carrier would: translated into
// the edge's command, then decided by the code opts names.
//
// A message says nothing about what the receiver already holds, so the
// receiver's own scenarios say it: the command runs from the given events of
// each stateChange scenario of that command, on the stream the message names,
// as that scenario's actor and role. The message is accepted when one of them
// ends as its scenario says, in the kinds of event recorded. A value that is
// not the type the command declares, or a required one that is missing, fails
// before that: a JS decider would not notice.
func LinkReceive(doc *Document, mapped *Mapped, dir string, opts VerifyOptions, se *SystemEdges, only []string, msgs []edges.Message) ([]LinkResult, error) {
	var ids []string
	for _, in := range se.In {
		ids = append(ids, in.ID)
	}
	if err := knownEdges(only, ids, "into", se.System); err != nil {
		return nil, err
	}

	type attempt struct {
		scenario Scenario
		id       string
		want     []string
	}
	type check struct {
		result   int
		attempts []attempt
	}
	var out []LinkResult
	var checks []check
	synthetic := Slice{ID: "link", Name: "link", Pattern: PatternStateChange}
	for _, in := range se.In {
		if len(only) > 0 && !slices.Contains(only, in.ID) {
			continue
		}
		commandID, command := commandOf(doc, in)
		matched, dropped := 0, 0
		for _, m := range msgs {
			if m.System == in.FromSystem && m.Event == in.FromEvent && m.Version != in.FromVersion {
				matched++
				out = append(out, LinkResult{Edge: in.ID, Name: m.ID,
					Detail: fmt.Sprintf("the message is %s v%d, but the edge reads v%d", m.Event, m.Version, in.FromVersion)})
				continue
			}
			if !in.Matches(m) {
				continue
			}
			matched++
			res := LinkResult{Edge: in.ID, Name: m.ID}
			_, stream, cmd, err := in.Translate(m)
			if errors.Is(err, edges.ErrNoTarget) {
				// what a carrier does too: the command has nowhere to go
				dropped++
				res.Dropped, res.Detail = true, "dropped: it names no target"
				out = append(out, res)
				continue
			}
			if err != nil {
				res.Detail = err.Error()
				out = append(out, res)
				continue
			}
			if problems := payloadProblems(command.Fields, cmd.Payload); len(problems) > 0 {
				res.Detail = strings.Join(problems, "; ")
				out = append(out, res)
				continue
			}
			c := check{result: len(out)}
			for _, s := range doc.Slices {
				for _, sc := range s.Scenarios {
					ref, err := sc.CommandRef()
					if sc.Kind != KindStateChange || err != nil || ref.CommandID != commandID {
						continue
					}
					then, err := sc.EventsThen()
					if err != nil {
						continue
					}
					ref.Data = cmd.Payload
					// the kinds of event, not the example's data: the values
					// are the message's
					kinds := EventsThen{Events: []EventRef{}}
					a := attempt{id: sc.ID}
					for _, e := range then.Events {
						kinds.Events = append(kinds.Events, EventRef{EventID: e.EventID})
						a.want = append(a.want, eventTypeOf(doc, e.EventID))
					}
					a.scenario = Scenario{ID: fmt.Sprintf("%s/%s/%s/%s", in.ID, m.ID, s.ID, sc.ID), Name: sc.Name,
						Kind: KindStateChange, Given: sc.Given, stream: stream}
					if a.scenario.When, err = json.Marshal(ref); err != nil {
						return nil, err
					}
					if a.scenario.Then, err = json.Marshal(kinds); err != nil {
						return nil, err
					}
					c.attempts = append(c.attempts, a)
					synthetic.Scenarios = append(synthetic.Scenarios, a.scenario)
				}
			}
			if len(c.attempts) == 0 {
				res.Detail = fmt.Sprintf("this system has no scenario in which %q is accepted, so nothing says what it should do", commandID)
			}
			out = append(out, res)
			checks = append(checks, c)
		}
		switch {
		case matched == 0 && len(only) > 0:
			out = append(out, LinkResult{Edge: in.ID, Name: in.FromEvent, Detail: "no message for it"})
		case matched > 0 && matched == dropped:
			out = append(out, LinkResult{Edge: in.ID, Name: in.FromEvent, Detail: "every message was dropped, so nothing was accepted"})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("none of the %d message(s) is for an edge into %q", len(msgs), se.System)
	}

	// the document with these scenarios instead of its own
	asked := *doc
	asked.Slices = []Slice{synthetic}
	results, err := VerifyWith(&asked, mapped, dir, opts)
	if err != nil {
		return nil, err
	}
	byID := map[string]ScenarioResult{}
	for _, r := range results {
		byID[r.ScenarioID] = r
	}
	for _, c := range checks {
		res := &out[c.result]
		var why []string
		for _, a := range c.attempts {
			r := byID[a.scenario.ID]
			got := kindsOf(r.Produced)
			if r.Produced != nil && slices.Equal(got, slices.Compact(slices.Clone(a.want))) {
				res.Passed, res.Hand = true, false
				res.Detail = fmt.Sprintf("accepted, as its scenario %q: %s", a.id, recorded(got))
				break
			}
			res.Hand = res.Hand || r.Hand
			reason := r.Detail
			if r.Produced != nil {
				reason = fmt.Sprintf("accepted, but %s where the scenario has %s", recorded(got), recorded(a.want))
			}
			why = append(why, fmt.Sprintf("from %q: %s", a.id, reason))
		}
		if !res.Passed && len(why) > 0 {
			res.Detail = "not accepted from any of its scenarios: " + strings.Join(why, "; ")
		}
	}
	return out, nil
}

// kindsOf is the events' types, a run of one type said once: how many an event
// repeats for is the message's, not the scenario's.
func kindsOf(evs []events.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Type)
	}
	return slices.Compact(out)
}

func recorded(types []string) string {
	if len(types) == 0 {
		return "nothing recorded"
	}
	return "records " + strings.Join(types, ", ")
}

func eventTypeOf(doc *Document, id string) string { return TypeName(doc.Events[id].Name, id) }

// commandOf is the document's command an edge sends.
func commandOf(doc *Document, in edges.In) (string, Command) {
	for id, c := range doc.Commands {
		if c.Public != nil && TypeName(c.Name, id) == in.Command {
			return id, c
		}
	}
	return "", Command{}
}

func knownEdges(only, have []string, way, system string) error {
	for _, id := range only {
		if !slices.Contains(have, id) {
			return fmt.Errorf("no edge %q %s %q; there is: %s", id, way, system, strings.Join(have, ", "))
		}
	}
	if len(have) == 0 {
		return fmt.Errorf("the coordinating document has no internal edge %s %q", way, system)
	}
	return nil
}

// payloadProblems checks a command's payload against the fields it declares.
func payloadProblems(fields []Field, payload json.RawMessage) []string {
	var data map[string]any
	if err := json.Unmarshal(payload, &data); err != nil {
		return []string{"the payload is not an object: " + err.Error()}
	}
	return fieldProblems("", fields, data)
}

func fieldProblems(at string, fields []Field, data map[string]any) []string {
	var out []string
	for _, f := range fields {
		name := at + f.Name
		v, ok := data[f.Name]
		if !ok || v == nil {
			if !f.Optional {
				out = append(out, fmt.Sprintf("%s is required, and the message gives none", name))
			}
			continue
		}
		if f.Cardinality != "list" {
			out = append(out, valueProblems(name, f, v)...)
			continue
		}
		list, ok := v.([]any)
		if !ok {
			out = append(out, fmt.Sprintf("%s is a list of %s, not %s", name, f.Type, jsonKind(v)))
			continue
		}
		for i, item := range list {
			out = append(out, valueProblems(fmt.Sprintf("%s[%d]", name, i), f, item)...)
		}
	}
	return out
}

func valueProblems(name string, f Field, v any) []string {
	if len(f.Subfields) > 0 { // an object, whatever the field's own type says
		if obj, ok := v.(map[string]any); ok {
			return fieldProblems(name+".", f.Subfields, obj)
		}
		return []string{fmt.Sprintf("%s is an object, not %s", name, jsonKind(v))}
	}
	ok := true
	switch f.Type {
	case "string", "uuid", "date", "dateTime":
		_, ok = v.(string)
	case "boolean":
		_, ok = v.(bool)
	case "integer", "long":
		var n float64
		n, ok = v.(float64)
		ok = ok && n == math.Trunc(n)
	case "decimal", "double":
		_, ok = v.(float64)
	}
	if ok {
		return nil
	}
	return []string{fmt.Sprintf("%s is a %s, not %s", name, f.Type, jsonKind(v))}
}

func jsonKind(v any) string {
	switch t := v.(type) {
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case float64:
		return fmt.Sprintf("the number %v", t)
	case []any:
		return "a list"
	case nil:
		return "null"
	default:
		return "an object"
	}
}
