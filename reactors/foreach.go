package reactors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/edges"
	"github.com/jamestryand/pocketcqrs/events"
)

// RowReactor is a Reactor whose reactions depend on earlier events too: rows
// made of them, as they stood just before the triggering event. The runtime
// reads those events from the log for each trigger and calls ReactOver in
// place of React, so a redelivery sees what the first delivery saw.
type RowReactor interface {
	Reactor
	// Triggers reports whether an event starts the reactor.
	Triggers(ev events.Event) bool
	// RowEvents are the event types the rows are made of.
	RowEvents() []string
	// ReactOver maps an event to reactions, given the row events before it.
	ReactOver(ev events.Event, history []events.Event) ([]Reaction, error)
}

// react is what r sends for ev, before reading the log for a RowReactor.
func react(ctx context.Context, r Reactor, ev events.Event,
	before func(ctx context.Context, types []string, before int64) ([]events.Event, error)) ([]Reaction, error) {
	rr, ok := r.(RowReactor)
	if !ok {
		return r.React(ev), nil
	}
	if !rr.Triggers(ev) {
		return nil, nil
	}
	history, err := before(ctx, rr.RowEvents(), ev.Position)
	if err != nil {
		return nil, fmt.Errorf("reactor %s: reading the events its rows are made of: %w", r.Name(), err)
	}
	return rr.ReactOver(ev, history)
}

// ReactLast is what r sends for the last of evs, the ones before it being its
// history. It reads no store: a check of a scenario uses it.
func ReactLast(r Reactor, evs []events.Event) ([]Reaction, error) {
	if len(evs) == 0 {
		return nil, nil
	}
	earlier, last := evs[:len(evs)-1], evs[len(evs)-1]
	return react(context.Background(), r, last, func(_ context.Context, types []string, _ int64) ([]events.Event, error) {
		var out []events.Event
		for _, ev := range earlier {
			if slices.Contains(types, ev.Type) {
				out = append(out, ev)
			}
		}
		return out, nil
	})
}

// ForEach is a generated automation that sends one command for every matching
// row (eventmodelschema 6.5.0 forEach). The rows follow a read model's own
// rules, made here from its events: the read model itself lags.
type ForEach struct {
	// Key is the field holding a row's key; RowKeyField the event field that
	// names the row, or "" for the event's own stream.
	Key, RowKeyField string
	// RowKeyFields are the event fields that name the row together, in place
	// of RowKeyField (schema 6.7.0): the row's key is their values joined.
	RowKeyFields []string
	// Events are every event type the rows are made of; Copies those whose
	// fields are copied onto the row, Removes those that remove it, and Sets
	// the literals an event sets, by type and field.
	Events, Copies, Removes []string
	Sets                    map[string]map[string]any
	// Fields are the row fields the automation uses.
	Fields []string
	// Match pairs a row's field with the triggering event's it must equal.
	Match [][2]string
	// Aggregate, ID and Command are where each command goes: ID is a row field.
	Aggregate, ID, Command string
	// FromRow and FromEvent are the command's fields, by where each comes from.
	FromRow, FromEvent []string
}

type row = map[string]json.RawMessage

// Reactions is the command for each row, in the order of the rows' keys.
func (f ForEach) Reactions(ev events.Event, history []events.Event) ([]Reaction, error) {
	rows, err := f.rows(history)
	if err != nil {
		return nil, err
	}
	data, err := fieldsOf(ev)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Reaction
	for _, k := range keys {
		r := rows[k]
		if !f.matches(r, data) {
			continue
		}
		payload := row{}
		for _, name := range f.FromRow {
			if !unset(r[name]) {
				payload[name] = r[name]
			}
		}
		for _, name := range f.FromEvent {
			if v, said := data[name]; said { // null too: it clears (schema 6.9.0)
				payload[name] = v
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		var id string
		_ = json.Unmarshal(r[f.ID], &id) // not a string: no target, which Dispatch drops loudly
		out = append(out, Reaction{Aggregate: f.Aggregate, ID: id, Command: decider.Command{Name: f.Command, Payload: raw}})
	}
	return out, nil
}

func (f ForEach) rows(history []events.Event) (map[string]row, error) {
	rows := map[string]row{}
	for _, ev := range history {
		copies, sets := slices.Contains(f.Copies, ev.Type), f.Sets[ev.Type]
		removes := slices.Contains(f.Removes, ev.Type)
		if !copies && !removes && sets == nil {
			continue
		}
		data, err := fieldsOf(ev)
		if err != nil {
			return nil, err
		}
		key := ev.AggregateID
		if f.RowKeyField != "" {
			if key, err = text(data[f.RowKeyField]); err != nil || key == "" {
				return nil, fmt.Errorf("event %s carries no %s to key its row", ev.Type, f.RowKeyField)
			}
		}
		if len(f.RowKeyFields) > 0 {
			parts := make([]string, len(f.RowKeyFields))
			for i, name := range f.RowKeyFields {
				if parts[i], err = text(data[name]); err != nil || parts[i] == "" {
					return nil, fmt.Errorf("event %s carries no %s to key its row", ev.Type, name)
				}
			}
			key = edges.JoinTarget(parts)
		}
		if removes {
			delete(rows, key)
			continue
		}
		r := rows[key]
		if r == nil {
			r = row{}
			rows[key] = r
		}
		if copies {
			for _, name := range f.Fields {
				if v, ok := data[name]; ok {
					r[name] = v
				}
			}
		}
		for name, v := range sets {
			if r[name], err = json.Marshal(v); err != nil {
				return nil, err
			}
		}
		if r[f.Key], err = json.Marshal(key); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func (f ForEach) matches(r, data row) bool {
	for _, m := range f.Match {
		want := data[m[1]]
		if unset(want) || unset(r[m[0]]) || !same(r[m[0]], want) {
			return false
		}
	}
	return true
}

func fieldsOf(ev events.Event) (row, error) {
	out := row{}
	if len(ev.Data) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(ev.Data, &out); err != nil {
		return nil, fmt.Errorf("event %s at %d: %w", ev.Type, ev.Position, err)
	}
	return out, nil
}

func unset(v json.RawMessage) bool { return len(v) == 0 || string(bytes.TrimSpace(v)) == "null" }

// same compares two JSON scalars by value: "é" however escaped, 1 and 1.0.
func same(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && !composite(x) && !composite(y) && x == y
}

func composite(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// text is a scalar as a row key: a string as it is, anything else as written.
func text(v json.RawMessage) (string, error) {
	if unset(v) {
		return "", nil
	}
	if v[0] != '"' {
		return string(v), nil
	}
	var s string
	err := json.Unmarshal(v, &s)
	return s, err
}
