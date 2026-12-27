package decider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/jamestryand/pocketcqrs/events"
)

// Replay is what a stream's state is folded from: a state to start from and
// the events after it. See events.Carry for how one stream continues another.
type Replay struct {
	// State is the encoded state to start from, nil for the initial one.
	State json.RawMessage
	// Events are the events to fold, oldest first: the streams this one
	// continues, as far back as State does not already cover, then its own.
	Events []events.Event
	// Last is the sequence of the stream's own last event, 0 when it has none.
	Last int64
	// Previous are the other streams Events came from, and where each ended.
	Previous []events.StreamHead
	// Continues is the stream this one continues, "" for none.
	Continues string
	// Forwarded is true once that stream's state was brought forward here,
	// whether or not this replay could start from it.
	Forwarded bool
	// ClosedInto is the stream this one was brought forward into, "" while
	// it is open.
	ClosedInto string
}

// LoadReplay loads what aggregate/id's state is folded from, by one rule:
// a stream with a carried state (sequence 0) starts there; one without, whose
// first event continues another stream, starts with that stream, by the same
// rule; any other starts at its first event.
//
// stateVersion is the reader's own (Decider.StateVersion). A carried state
// made by another version is passed over: the stream it came from is closed
// and kept, so replaying it gives the same answer, only slower.
func LoadReplay(ctx context.Context, loader StreamLoader, aggregate, id, stateVersion string) (*Replay, error) {
	out := &Replay{}
	seen := map[string]bool{}
	var segments [][]events.Event
	for cur := id; ; {
		if seen[cur] {
			return nil, fmt.Errorf("decider: %s/%s continues itself", aggregate, id)
		}
		seen[cur] = true
		stream, err := loader.LoadStream(ctx, aggregate, cur)
		if err != nil {
			return nil, err
		}
		var carried *events.CarriedState
		if len(stream) > 0 && events.IsCarriedState(stream[0]) {
			carried = &events.CarriedState{}
			if err := json.Unmarshal(stream[0].Data, carried); err != nil {
				return nil, fmt.Errorf("decider: %s/%s: the carried state is unreadable: %w", aggregate, cur, err)
			}
			stream = stream[1:]
		}
		var last int64
		continues, closedInto := "", ""
		if n := len(stream); n > 0 {
			last = stream[n-1].Sequence
			continues = events.MetadataString(stream[0].Metadata, events.ContinuesField)
			closedInto = events.MetadataString(stream[n-1].Metadata, events.CarriedToField)
		}
		if cur == id {
			out.Last, out.Continues, out.ClosedInto, out.Forwarded = last, continues, closedInto, carried != nil
		} else {
			out.Previous = append(out.Previous, events.StreamHead{Aggregate: aggregate, AggregateID: cur, Sequence: last})
		}
		segments = append(segments, stream)
		if carried != nil && stateVersion != "" && carried.StateVersion == stateVersion {
			out.State = carried.State
			break
		}
		if continues == "" {
			break
		}
		cur = continues
	}
	for i := len(segments) - 1; i >= 0; i-- {
		out.Events = append(out.Events, segments[i]...)
	}
	return out, nil
}

// then is r as a new stream continuing the one r replays.
func (r *Replay) then(aggregate, id string) *Replay {
	return &Replay{State: r.State, Events: r.Events, Continues: id,
		Previous: append([]events.StreamHead{{Aggregate: aggregate, AggregateID: id, Sequence: r.Last}}, r.Previous...)}
}

// Fold folds the replay with a decider whose state has no static Go type,
// handing each event to prepare first when it is not nil (a dry run's own
// upcasting and checks).
func (r *Replay) Fold(d Untyped, prepare func(events.Event) (events.Event, error)) (any, error) {
	state := d.Initial()
	if r.State != nil {
		if err := json.Unmarshal(r.State, &state); err != nil {
			return nil, fmt.Errorf("the carried state is unreadable: %w", err)
		}
	}
	for _, ev := range r.Events {
		var err error
		if prepare != nil {
			if ev, err = prepare(ev); err != nil {
				return nil, err
			}
		}
		if state, err = d.Evolve(state, ev); err != nil {
			return nil, &FoldError{Event: ev, Err: err}
		}
	}
	return state, nil
}

// FoldError is an event a decider could not fold.
type FoldError struct {
	Event events.Event
	Err   error
}

func (e *FoldError) Error() string {
	return fmt.Sprintf("folding %s#%d: %v", e.Event.Type, e.Event.Sequence, e.Err)
}
func (e *FoldError) Unwrap() error { return e.Err }

func (d erased) fold(r *Replay) (any, error) {
	state := d.initial()
	var err error
	if r.State != nil {
		if state, err = d.decode(r.State); err != nil {
			return nil, fmt.Errorf("the carried state is unreadable: %w", err)
		}
	}
	for _, ev := range r.Events {
		if state, err = d.evolve(state, ev); err != nil {
			return nil, err
		}
	}
	return state, nil
}

// Continuer is a StreamLoader that can say which stream continues another.
// A loader deciding a command that continues a stream must be one:
// *events.Store and the batching writer's overlay are.
type Continuer interface {
	ContinuedBy(ctx context.Context, aggregate, id string) (string, error)
}

// Decision is what a command decided, and everything its append depends on.
type Decision struct {
	Events []events.NewEvent
	// ExpectedSequence is the sequence the stream ended at.
	ExpectedSequence int64
	// Unchanged and Carry are events.DecidedCommand's.
	Unchanged []events.StreamHead
	Carry     *events.Carry
}

// Command is the decision as the event store appends it.
func (d Decision) Command(aggregate, id, commandID string) events.DecidedCommand {
	return events.DecidedCommand{CommandID: commandID, Aggregate: aggregate, AggregateID: id,
		ExpectedSequence: d.ExpectedSequence, NewEvents: d.Events, Unchanged: d.Unchanged, Carry: d.Carry}
}

func refuse(format string, args ...any) error {
	return &RejectionError{Err: fmt.Errorf(format, args...)}
}

// payloadString is one string field of a JSON object, "" when it has none.
func payloadString(data json.RawMessage, field string) string {
	return events.MetadataString(data, field)
}

// opening is the replay a command continuing another stream is decided on:
// the previous stream's, so its rules see what they would have seen there.
func (r *Registry) opening(ctx context.Context, loader StreamLoader, d erased, aggregate, id, previous string, own *Replay) (*Replay, error) {
	if own.Last != 0 {
		return nil, refuse("%s", AlreadyExistsMessage(aggregate))
	}
	if previous == "" || previous == id {
		return nil, refuse("a new %s must name the one it continues", AggregateWords(aggregate))
	}
	before, err := LoadReplay(ctx, loader, aggregate, previous, d.stateVersion)
	if err != nil {
		return nil, &LoadError{Err: err}
	}
	return before.then(aggregate, previous), nil
}

// checkOpened refuses, once the domain's own rules have passed, to continue
// a stream that has no events or is continued already.
func checkOpened(ctx context.Context, loader StreamLoader, aggregate string, rep *Replay) error {
	if rep.Previous[0].Sequence == 0 {
		return refuse("%s", DoesNotExistMessage(aggregate))
	}
	c, ok := loader.(Continuer)
	if !ok {
		return Fault(errors.New("decider: this loader cannot say which stream continues another"))
	}
	other, err := c.ContinuedBy(ctx, aggregate, rep.Continues)
	if err != nil {
		return &LoadError{Err: err}
	}
	if other != "" {
		return refuse("%s %q is already continued by %q", AggregateWords(aggregate), rep.Continues, other)
	}
	return nil
}

// carry works out the state a closing command leaves for the stream that
// continues this one, nil when evs close nothing. It folds again from the
// replay, never from the state decide was given: that one may hold personal
// data revealed for the decision.
func (r *Registry) carry(ctx context.Context, loader StreamLoader, d erased, aggregate, id string, rep *Replay, evs []events.NewEvent) (*events.Carry, error) {
	field := ""
	for i, ne := range evs {
		f, closes := d.carries[ne.Type]
		if !closes {
			continue
		}
		if i != len(evs)-1 {
			return nil, Fault(fmt.Errorf("decider: %s closes %s/%s, so it must be the command's last event", ne.Type, aggregate, id))
		}
		field = f
	}
	if field == "" {
		return nil, nil
	}
	last := &evs[len(evs)-1]
	to := payloadString(last.Data, field)
	if to == "" {
		return nil, refuse("a closed %s must name the one that continues it", AggregateWords(aggregate))
	}
	if rep.Continues != "" && !rep.Forwarded {
		return nil, refuse("%s %q cannot be closed before the one it continues, %q", AggregateWords(aggregate), id, rep.Continues)
	}
	next, err := loader.LoadStream(ctx, aggregate, to)
	if err != nil {
		return nil, &LoadError{Err: err}
	}
	if len(next) == 0 || events.IsCarriedState(next[0]) ||
		events.MetadataString(next[0].Metadata, events.ContinuesField) != id {
		return nil, refuse("%s %q does not continue %q", AggregateWords(aggregate), to, id)
	}
	if d.stateVersion == "" {
		return nil, Fault(fmt.Errorf("decider: %s has no StateVersion, so its state cannot be brought forward", aggregate))
	}
	state, err := d.fold(rep)
	if err != nil {
		return nil, err
	}
	seq := rep.Last
	for _, ne := range evs {
		seq++
		if state, err = d.evolve(state, events.Event{Aggregate: aggregate, AggregateID: id, Sequence: seq,
			Type: ne.Type, Data: ne.Data, Metadata: ne.Metadata, Version: max(ne.Version, 1)}); err != nil {
			return nil, err
		}
	}
	encoded, err := d.encode(state)
	if err != nil {
		return nil, Fault(fmt.Errorf("decider: the state of %s cannot be brought forward: %w", aggregate, err))
	}
	last.Metadata = mergeMeta(last.Metadata, map[string]any{events.CarriedToField: to})
	return &events.Carry{To: to, State: events.CarriedState{
		State: encoded, StateVersion: d.stateVersion, From: id, FromSequence: seq}}, nil
}

// encodeState is S's JSON, refused when reading it back would not give the
// same state: a field JSON leaves out would be lost without a word.
func encodeState[S any](state S) (json.RawMessage, error) {
	if path := unsavable(reflect.TypeFor[S](), map[reflect.Type]bool{}); path != "" {
		return nil, fmt.Errorf("%s is not written as JSON", path)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	var back S
	if err := json.Unmarshal(raw, &back); err != nil {
		return nil, err
	}
	again, err := json.Marshal(back)
	if err != nil {
		return nil, err
	}
	if string(again) != string(raw) {
		return nil, errors.New("it reads back differently from its JSON")
	}
	return raw, nil
}

var jsonMarshaler = reflect.TypeFor[json.Marshaler]()

// unsavable names a struct field of t that encoding/json would skip, "" when
// there is none. A type that writes its own JSON answers for itself.
func unsavable(t reflect.Type, seen map[reflect.Type]bool) string {
	if seen[t] || t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler) {
		return ""
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return unsavable(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if (!f.IsExported() && !f.Anonymous) || f.Tag.Get("json") == "-" {
				return t.String() + "." + f.Name
			}
			if path := unsavable(f.Type, seen); path != "" {
				return path
			}
		}
	}
	return ""
}
