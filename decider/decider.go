// Package decider implements the functional event-sourcing Decider pattern
// (see https://thinkbeforecoding.com/post/2021/12/17/functional-event-sourcing-decider):
// commands are decided against a folded stream state, producing the events
// that get appended to the event store.
package decider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// ErrUnknownAggregate is returned when no decider is registered for an aggregate.
var ErrUnknownAggregate = errors.New("decider: unknown aggregate")

// RejectionError marks an error as the decider's own verdict on a command —
// a domain rejection — as opposed to anything else that can fail on the
// way to or from Decide (loading or upcasting the stream, folding it,
// appending). The registry applies it to whatever Decide returns; deciders
// never construct it and nothing about Decide's contract changes. It is
// transparent: Error() is the decider's message and Unwrap exposes the
// original, so errors.Is/As on it behave exactly as before.
type RejectionError struct {
	Err error
}

func (e *RejectionError) Error() string { return e.Err.Error() }
func (e *RejectionError) Unwrap() error { return e.Err }

// IsRejection reports whether err is (or wraps) a decider's domain
// rejection. Callers mapping errors to outcomes (the gateway: 400 vs 5xx)
// use this instead of treating every unrecognized error as a rejection.
func IsRejection(err error) bool {
	var r *RejectionError
	return errors.As(err, &r)
}

// ForbiddenError is a decider refusing a command because of WHO sent it
// (schema 3.15.0 requiredOwnership.stateField: only the owner its own state
// names), as opposed to what the command says. The gateway answers it with
// 403, not 400. A JS decider throws an Error named "Forbidden".
type ForbiddenError struct{ Message string }

func (e *ForbiddenError) Error() string { return e.Message }

// Forbidden returns the forbidden verdict with message.
func Forbidden(message string) error { return &ForbiddenError{Message: message} }

// IsForbidden reports whether err is (or wraps) a forbidden verdict.
func IsForbidden(err error) bool {
	var f *ForbiddenError
	return errors.As(err, &f)
}

// LoadError is the stream failing to load (read or upcast) before the
// command was decided: nothing was decided and nothing applied, so the
// gateway answers 503, not 500 (command gateway contract v0.1, G3). It is
// transparent: Error() is the load's own message and Unwrap exposes it, so
// errors.Is/As on it (events.IsUnavailable, say) behave as before.
type LoadError struct{ Err error }

func (e *LoadError) Error() string { return e.Err.Error() }
func (e *LoadError) Unwrap() error { return e.Err }

// IsLoadFailure reports whether err is (or wraps) a LoadError.
func IsLoadFailure(err error) bool {
	var l *LoadError
	return errors.As(err, &l)
}

// ErrRevealRequired is what a decide returns (wrapped) when it read a stored
// personal-data value that hasn't been decrypted yet (package pii's
// Value.Get on a Pending value). It isn't a verdict: a shell with a
// personal-data protector reveals the state's pending values in one batch
// and runs decide again. It lives here rather than in package pii so the
// registry can recognise it without importing pii (which imports decider).
var ErrRevealRequired = errors.New("decider: decide read personal data that has not been revealed yet")

// ErrDecideFault lets a Decide ADAPTER — not domain code — say that an
// error is not a verdict: the decider did not reach a decision at all (the
// JS runtime's execution timeout, a decider returning a malformed result).
// Wrap it (Fault(err), or fmt.Errorf("%w: ...", ErrDecideFault)) and the registry leaves
// the error unmarked, so it surfaces as a platform failure, not a 400.
var ErrDecideFault = errors.New("decider: decide did not reach a verdict")

// Fault marks err as ErrDecideFault without changing its message: the
// result's Error() is err's, and errors.Is matches both ErrDecideFault and
// anything err itself wraps. Nil stays nil.
func Fault(err error) error {
	if err == nil {
		return nil
	}
	return &faultError{err: err}
}

type faultError struct{ err error }

func (e *faultError) Error() string   { return e.err.Error() }
func (e *faultError) Unwrap() []error { return []error{ErrDecideFault, e.err} }

// Command is an incoming intent: a name plus its JSON payload.
//
// Actor and Now mirror exactly what the JS decider binding already receives
// (command.actor, command.now) — populated by Register[S]'s closure from the
// meta map HandleWithMeta/DecideWithMeta thread through (meta["actor"],
// meta["now"]), before Decide is called. Both are the empty string when the
// caller supplied no meta (e.g. an anonymous command, or a bare Handle call
// with no HandleWithMeta wrapper) — a decider checking Actor for
// authorization should treat "" as "no actor", the same way an untyped/JS
// decider already must.
//
// Historically these reached a typed Decider[S]'s own Decide only via the
// lower-level RegisterUntyped path (used in this codebase exclusively for
// the JS adapter) — Register[S]'s generated closure discarded the meta
// parameter entirely. That made any authorization logic ("does this actor
// hold permission for this command") impossible to express in the
// documented, idiomatic Go decider pattern.
//
// Provenance is a separate question from Actor: Actor answers "who/what
// issued this command" (a user id, or "reactor:<name>" for reactor
// automation); Provenance answers "did the causal chain behind this command
// cross a trust boundary" (e.g. a peer deployment, once federation exists).
// It is empty for everything the gateway and local reactors produce today —
// only a trusted local write path is meant to ever set it — so a decider
// checking it for elevated trust is trusting whatever wrote that meta, not
// pattern-matching Actor's string convention: which writers are trusted is
// a federation trust-model question this package does not settle.
type Command struct {
	Name       string          `json:"name"`
	Payload    json.RawMessage `json:"payload"`
	Actor      string          `json:"actor,omitempty"`
	Now        string          `json:"now,omitempty"`
	Provenance string          `json:"provenance,omitempty"`

	// reveals carries sealed personal-data values a Protector revealed for a
	// second decide (WithReveals/Revealed). Unexported, so never serialized.
	reveals map[revealKey]Reveal
}

// Decider is the write-side model of one aggregate type.
//
//	InitialState: the state before any event
//	Decide:       (command, state) -> new events (or a domain error)
//	Evolve:       (state, event)   -> new state
type Decider[S any] struct {
	InitialState func() S
	Decide       func(cmd Command, state S) ([]events.NewEvent, error)
	Evolve       func(state S, ev events.Event) (S, error)
	// Commands optionally names the commands this decider accepts.
	//
	// It is documentation, not enforcement: Decide still adjudicates, and an
	// unlisted command is not rejected here. It exists because commands
	// leave NO trace in the log — events are recoverable empirically,
	// commands are not — so without a declaration the catalog cannot show
	// them, an export cannot reproduce them, and nothing can validate a
	// payload later.
	Commands []string

	// StateVersion names how Evolve folds this state: change it whenever
	// Evolve or the state's shape changes. A state brought forward from an
	// earlier stream is read only by the version that made it; any other
	// replays that stream. Without one, no stream of this aggregate can be
	// brought forward.
	StateVersion string
	// Continues names, for each command that opens a stream continuing
	// another, the payload field holding that other stream's id. Such a
	// command is decided on the other stream's state.
	Continues map[string]string
	// CarriesTo names, for each event that closes its stream, the field
	// holding the id of the stream that continues it. The state is written
	// there, as sequence 0, with the event; the closed stream then refuses
	// every command.
	CarriesTo map[string]string
}

// Registry maps aggregate names to their deciders and executes commands.
// The map is mutex-guarded so deciders can be swapped (hot reload) while
// the gateway is serving commands.
type Registry struct {
	store    *events.Store
	mu       sync.RWMutex
	deciders map[string]erased
}

// erased is a type-erased Decider[S].
type erased struct {
	initial  func() any
	decide   func(Command, any, map[string]any) ([]events.NewEvent, error)
	evolve   func(any, events.Event) (any, error)
	commands []string

	encode       func(any) (json.RawMessage, error)
	decode       func(json.RawMessage) (any, error)
	stateVersion string
	continues    map[string]string
	carries      map[string]string

	// personal-data hooks, set by RegisterProtected; nil means none.
	reveal  func(context.Context, any, Command) (any, Command, error)
	protect func(context.Context, string, []events.NewEvent) ([]events.NewEvent, error)
	seal    func(context.Context, Command) (json.RawMessage, error)
}

// Untyped is a type-erased decider contract, used by adapters whose state
// has no static Go type (e.g. JavaScript deciders).
type Untyped struct {
	Initial func() any
	Decide  func(cmd Command, state any, meta map[string]any) ([]events.NewEvent, error)
	Evolve  func(state any, ev events.Event) (any, error)
	// Commands optionally names the commands accepted — see Decider.Commands.
	Commands []string
	// StateVersion, Continues and CarriesTo are Decider's.
	StateVersion string
	Continues    map[string]string
	CarriesTo    map[string]string
}

// NewRegistry creates a Registry executing commands against store.
func NewRegistry(store *events.Store) *Registry {
	return &Registry{store: store, deciders: map[string]erased{}}
}

// Register adds a decider for an aggregate name.
func Register[S any](r *Registry, aggregate string, d *Decider[S]) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deciders[aggregate] = erased{
		initial: func() any { return d.InitialState() },
		decide: func(cmd Command, state any, meta map[string]any) ([]events.NewEvent, error) {
			// Fill Command.Actor/Now from meta before Decide sees it — see
			// Command's own doc comment for why this exists. meta may
			// be nil (a bare Handle call with no HandleWithMeta wrapper);
			// the type assertions below leave Actor/Now as "" in that case,
			// same as an anonymous command.
			if actor, ok := meta["actor"].(string); ok {
				cmd.Actor = actor
			}
			if now, ok := meta["now"].(string); ok {
				cmd.Now = now
			}
			if provenance, ok := meta["provenance"].(string); ok {
				cmd.Provenance = provenance
			}
			return d.Decide(cmd, state.(S))
		},
		evolve: func(state any, ev events.Event) (any, error) {
			return d.Evolve(state.(S), ev)
		},
		commands: d.Commands,
		encode:   func(state any) (json.RawMessage, error) { return encodeState(state.(S)) },
		decode: func(raw json.RawMessage) (any, error) {
			var state S
			err := json.Unmarshal(raw, &state)
			return state, err
		},
		stateVersion: d.StateVersion, continues: d.Continues, carries: d.CarriesTo,
	}
}

// RegisterUntyped adds an adapter-provided decider (e.g. a JavaScript one).
func (r *Registry) RegisterUntyped(aggregate string, d Untyped) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deciders[aggregate] = erased{
		initial: d.Initial, decide: d.Decide, evolve: d.Evolve, commands: d.Commands,
		encode: func(state any) (json.RawMessage, error) { return json.Marshal(state) },
		decode: func(raw json.RawMessage) (any, error) {
			var state any
			err := json.Unmarshal(raw, &state)
			return state, err
		},
		stateVersion: d.StateVersion, continues: d.Continues, carries: d.CarriesTo,
	}
}

// Unregister drops the decider for aggregate (no-op if absent): a JS
// decider whose file was removed stops serving commands (404).
func (r *Registry) Unregister(aggregate string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.deciders, aggregate)
}

// Has reports whether an aggregate is registered.
func (r *Registry) Has(aggregate string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.deciders[aggregate]
	return ok
}

// Aggregates returns the registered aggregate names, sorted.
func (r *Registry) Aggregates() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.deciders))
	for name := range r.deciders {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Commands returns the commands an aggregate declares, sorted, or nil when
// it declares none. Declaring is optional, so an empty result means "not
// stated" — never "accepts nothing".
func (r *Registry) Commands(aggregate string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.deciders[aggregate]
	if !ok || len(d.commands) == 0 {
		return nil
	}
	out := append([]string(nil), d.commands...)
	sort.Strings(out)
	return out
}

// CommandApplied reports whether a command has already produced events on a
// stream, by delegating to the event store.
//
// It is on the registry because the registry is what callers deciding commands
// already hold — a reactor dispatching a reaction has no reason to be handed
// the store as well, and asking it to be would put the check somewhere it can
// be forgotten.
func (r *Registry) CommandApplied(ctx context.Context, aggregate, aggregateID, commandID string, afterPosition int64) (bool, error) {
	return r.store.CommandApplied(ctx, aggregate, aggregateID, commandID, afterPosition)
}

// EventsBefore reads the log below a position (events.Store.EventsBefore),
// for a reactor whose reaction depends on rows made of earlier events.
func (r *Registry) EventsBefore(ctx context.Context, types []string, before int64) ([]events.Event, error) {
	return r.store.EventsBefore(ctx, types, before)
}

// Handle loads the stream, folds it into state, decides the command and
// appends the resulting events with optimistic concurrency.
//
// Domain errors from Decide are returned wrapped; events.ErrConcurrency is
// returned if the stream changed between load and append.
func (r *Registry) Handle(ctx context.Context, aggregate, id string, cmd Command) ([]events.Event, error) {
	return r.HandleWithMeta(ctx, aggregate, id, cmd, nil)
}

// HandleWithMeta is Handle with caller-supplied metadata (e.g. the
// authenticated actor) merged into every appended event's metadata.
// Caller-supplied keys win over decider-supplied ones.
//
// The registry stamps "now" (UTC, PocketBase timestamp format) into meta
// if absent, before deciding: deciders receive it as part of the command
// context, and it is recorded in the produced events — the time the
// decider saw is part of history.
func (r *Registry) HandleWithMeta(ctx context.Context, aggregate, id string, cmd Command, meta map[string]any) ([]events.Event, error) {
	decision, err := r.Decide(ctx, r.store, aggregate, id, cmd, meta)
	if err != nil {
		return nil, err
	}
	if len(decision.Events) == 0 {
		return nil, nil
	}
	return r.store.AppendDecided(ctx, decision.Command(aggregate, id, ""))
}

// EventsWithIdempotencyID is what one keyed request appended to a stream
// (see events.Store.EventsWithIdempotencyID): the command gateway's answer
// to a retry whose saved answer was lost.
func (r *Registry) EventsWithIdempotencyID(ctx context.Context, aggregate, id, idempotencyID string) ([]events.Event, error) {
	return r.store.EventsWithIdempotencyID(ctx, aggregate, id, idempotencyID)
}

// StreamLoader loads a stream. *events.Store satisfies it (the ordinary
// case, via HandleWithMeta); a caller controlling its own append — the
// batching writer, deciding several commands before committing any of them
// — can supply one that also sees not-yet-durable events from earlier in
// the same batch, transparently to the decider itself.
type StreamLoader interface {
	LoadStream(ctx context.Context, aggregate, id string) ([]events.Event, error)
}

// DecideWithMeta is Decide for a caller that appends with events.Store.Append,
// which can neither check another stream nor bring a state forward: it
// refuses a decision needing either, rather than let half of it be stored.
func (r *Registry) DecideWithMeta(ctx context.Context, loader StreamLoader, aggregate, id string, cmd Command, meta map[string]any) ([]events.NewEvent, int64, error) {
	d, err := r.Decide(ctx, loader, aggregate, id, cmd, meta)
	if err != nil {
		return nil, 0, err
	}
	if len(d.Unchanged) > 0 || d.Carry != nil {
		return nil, 0, Fault(fmt.Errorf("decider: %s/%s continues or closes a stream; use Registry.Decide and events.Store.AppendDecided", aggregate, id))
	}
	return d.Events, d.ExpectedSequence, nil
}

// Decide is HandleWithMeta's fold-and-decide half, without the
// append: it loads the stream via loader (not necessarily the registry's
// own store), folds state, decides, merges meta onto every produced event's
// metadata exactly as HandleWithMeta does, and returns the decision: the
// events and what they were decided against — leaving the caller in
// control of when and how the append transaction happens.
//
// "now" is stamped into meta under the same rule HandleWithMeta documents:
// once at the top, if absent, before deciding — a caller that needs a
// decide replayed later to reproduce byte-identical events (see the
// batching writer's crash-recovery requirements) must capture and reuse
// meta itself; Decide only ever fills in what's missing, never
// re-derives what's already there.
func (r *Registry) Decide(ctx context.Context, loader StreamLoader, aggregate, id string, cmd Command, meta map[string]any) (Decision, error) {
	none := Decision{}
	r.mu.RLock()
	d, ok := r.deciders[aggregate]
	r.mu.RUnlock()
	if !ok {
		return none, fmt.Errorf("%w: %q", ErrUnknownAggregate, aggregate)
	}

	if meta == nil {
		meta = map[string]any{}
	}
	if _, ok := meta["now"]; !ok {
		meta["now"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	// the registry's own words: nobody else says what a stream continues
	delete(meta, events.ContinuesField)
	delete(meta, events.CarriedToField)

	rep, err := LoadReplay(ctx, loader, aggregate, id, d.stateVersion)
	if err != nil {
		return none, &LoadError{Err: err}
	}
	if rep.ClosedInto != "" {
		return none, refuse("%s", ClosedMessage(aggregate, id, rep.ClosedInto))
	}
	field, opens := d.continues[cmd.Name]
	if opens {
		if rep, err = r.opening(ctx, loader, d, aggregate, id, payloadString(cmd.Payload, field), rep); err != nil {
			return none, err
		}
	}

	state, err := d.fold(rep)
	if err != nil {
		return none, fmt.Errorf("decider: evolve %s/%s: %w", aggregate, id, err)
	}

	newEvents, err := d.decide(cmd, state, meta)
	// A decide that read personal data still sealed: reveal it (one batch)
	// and decide once more. Pure decide makes the rerun safe; a second
	// ErrRevealRequired, or one with no protector, is a fault, never a
	// rejection — the command wasn't judged.
	if err != nil && errors.Is(err, ErrRevealRequired) && d.reveal != nil {
		state, cmd, err = d.reveal(ctx, state, cmd)
		if err != nil {
			return none, fmt.Errorf("decider: reveal %s/%s: %w", aggregate, id, err)
		}
		newEvents, err = d.decide(cmd, state, meta)
	}
	if err != nil {
		if errors.Is(err, ErrDecideFault) || errors.Is(err, ErrRevealRequired) {
			return none, err
		}
		return none, &RejectionError{Err: err}
	}

	if d.protect != nil && len(newEvents) > 0 {
		if newEvents, err = d.protect(ctx, id, newEvents); err != nil {
			return none, fmt.Errorf("decider: protect %s/%s: %w", aggregate, id, err)
		}
	}
	for i := range newEvents {
		if err := encodePayload(&newEvents[i]); err != nil {
			return none, fmt.Errorf("decider: encode %s/%s %s: %w", aggregate, id, newEvents[i].Type, err)
		}
		newEvents[i].Metadata = mergeMeta(newEvents[i].Metadata, meta)
	}

	out := Decision{Events: newEvents, ExpectedSequence: rep.Last, Unchanged: rep.Previous}
	if len(newEvents) == 0 {
		return out, nil
	}
	if opens {
		if err := checkOpened(ctx, loader, aggregate, rep); err != nil {
			return none, err
		}
		newEvents[0].Metadata = mergeMeta(newEvents[0].Metadata, map[string]any{events.ContinuesField: rep.Continues})
	}
	if out.Carry, err = r.carry(ctx, loader, d, aggregate, id, rep, newEvents); err != nil {
		return none, err
	}
	return out, nil
}

// encodePayload marshals a typed Payload into Data. It runs after the
// protector, so a personal-data value is an envelope by now; one that isn't
// (no protector registered, or one that missed a field) refuses to marshal,
// and the command fails instead of writing plaintext.
func encodePayload(ne *events.NewEvent) error {
	if ne.Payload == nil {
		return nil
	}
	if len(ne.Data) > 0 {
		return errors.New("event sets both Data and Payload")
	}
	data, err := json.Marshal(ne.Payload)
	if err != nil {
		return err
	}
	if ne.Trim != nil {
		if data, err = ne.Trim(data); err != nil {
			return err
		}
	}
	ne.Data, ne.Payload, ne.Trim = data, nil, nil
	return nil
}

// mergeMeta overlays extra onto the event's existing metadata (existing keys
// are kept unless also present in extra).
func mergeMeta(existing json.RawMessage, extra map[string]any) json.RawMessage {
	m := map[string]any{}
	if len(existing) > 0 {
		_ = json.Unmarshal(existing, &m)
	}
	for k, v := range extra {
		m[k] = v
	}
	out, _ := json.Marshal(m)
	return out
}
