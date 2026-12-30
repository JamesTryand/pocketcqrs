package functions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/dop251/goja"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/reactors"
)

// ReactorSpec is a compiled JS reactor: a durable consumer that maps
// committed events to COMMANDS.
//
// The file defines reactTo(event) and RETURNS dispatch descriptors —
// {aggregate, id, command, payload} — rather than calling a host binding
// that dispatches for it. That mirrors project() returning row ops and
// decide() returning events: the function stays pure, so a dry run can
// report what it WOULD send without stubbing anything out, and the one rule
// that matters is enforced in exactly one place. The rule is that a reaction
// enters as a COMMAND through the decider registry — appending directly
// would make the resulting event an unconditional pass-through rather than
// a decision, which is precisely what the write side exists to prevent.
type ReactorSpec struct {
	// Reactor is the logical name (the file's basename, no extension).
	Reactor string
	// EventTypes are the //@trigger reactor types.
	EventTypes []string
	// Dispatches are the declared "<aggregate>/<Command>" pairs, if any.
	// Declared because a command LEAVES NO TRACE: the event it causes is
	// recoverable from the log, but only once the reactor has actually
	// fired, so an automation that has never run is invisible without this.
	Dispatches []string
	// Target is the declared //@target: the triggering event's field that
	// names the target stream (eventmodelschema 5.0.0 targetIdField).
	Target string
	// Rows is the declared //@rows: the projection, by the file's own
	// project(event), of the rows reactTo(event, rows) is given. Nil without it.
	Rows    *ProjectionSpec
	Prog    *goja.Program
	runtime *GojaRuntime
}

// rowsSpec is a parsed //@rows directive.
type rowsSpec struct {
	name, key string
	on        []string
}

// eventsBefore reads the log below a position: a registry's or a store's.
type eventsBefore func(ctx context.Context, types []string, before int64) ([]events.Event, error)

// rowsFor is the reactor's rows as they stood just before ev, ordered by key.
//
// They are folded from the log, never read from the read model of the same
// name: that lags, while the events below ev's position are settled, so a
// retry of ev gets the rows its first attempt had. Reading them costs one
// query over those event types per triggering event.
func (s *ReactorSpec) rowsFor(ctx context.Context, before eventsBefore, ev events.Event) ([]any, error) {
	if s.Rows == nil {
		return nil, nil
	}
	history, err := before(ctx, s.Rows.EventTypes, ev.Position)
	if err != nil {
		return nil, fmt.Errorf("reactor %s: reading the events its rows are made of: %w", s.Reactor, err)
	}
	return s.foldRows(history)
}

func (s *ReactorSpec) foldRows(history []events.Event) ([]any, error) {
	run, err := runProjectionOver(s.Rows, history)
	if err != nil {
		return nil, &rowsError{fmt.Errorf("reactor %s: its rows: %w", s.Reactor, err)}
	}
	byKey := run.Rows[s.Rows.Schemas[0].Collection]
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]any, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, byKey[k])
	}
	return rows, nil
}

// rowsError is project() failing over the history: the code's fault, which no
// retry mends, unlike a failed read.
type rowsError struct{ err error }

func (e *rowsError) Error() string { return e.err.Error() }
func (e *rowsError) Unwrap() error { return e.err }

// Name implements consumers.Consumer — and is the durable checkpoint key.
//
// "fn-reactor:", NOT "reactor:", which Go reactors already use
// (reactors.consumer.Name). A JS reactor sharing that prefix with a
// same-named Go reactor would share its CHECKPOINT, silently skipping events
// for both. The metadata actor stamped on dispatched commands is a separate
// decision that goes the other way — see reactors.Dispatch.
func (s *ReactorSpec) Name() string { return "fn-reactor:" + s.Reactor }

// IsEffect implements consumers.Effect: a reactor dispatches commands, so
// an imported event is not acted on. reactTo is pure and keeps no state, so
// there is nothing to fold.
func (s *ReactorSpec) IsEffect() bool { return true }

// SetsAside implements consumers.SetsAside, as a Go reactor does: a reaction
// that keeps failing for any reason but its target's refusal is kept as a
// dead letter after the engine's retries, and the reactor goes on.
func (s *ReactorSpec) SetsAside() bool { return true }

// Apply implements consumers.Consumer: runs reactTo() for a matching event and
// dispatches whatever it returned.
//
// A reactor that throws is dead-lettered at once, like an effect function and
// unlike a projection: it causes writes, so it is effect-tier at most, a poison
// reaction must not block the log, and retrying would repeat any outside call
// it made ($http is never retried). What it dispatches that fails for any
// reason but a refusal goes back to the engine, which retries it and then
// keeps it as a dead letter (v0.41.0). While a person replays a letter
// (consumers.Redelivering) the error is returned instead, so the replay keeps
// the one letter and counts the attempt.
func (s *ReactorSpec) Apply(ctx context.Context, ev events.Event) error {
	if !contains(s.EventTypes, ev.Type) {
		return nil
	}
	rt := s.runtime

	registry := rt.Registry()
	if registry == nil {
		// Loud, not silent. Without a registry there is nothing to dispatch
		// THROUGH, and quietly doing nothing would look like a reactor whose
		// triggers never matched.
		return fmt.Errorf("functions: reactor %s: no decider registry installed (call SetRegistry)", s.Reactor)
	}

	rows, err := s.rowsFor(ctx, registry.EventsBefore, ev)
	var broken *rowsError
	if err != nil && !errors.As(err, &broken) {
		return err // the log could not be read: the engine retries
	}
	var result any
	if err == nil {
		result, err = rt.runReactor(s, ev, rows)
	}
	if err != nil {
		if consumers.Redelivering(ctx) {
			return err
		}
		rt.warnf("reactor failed, dead-lettered",
			"reactor", s.Reactor, "position", ev.Position, "error", err)
		rt.deadLetter(ctx, s.Name(), ev, err)
		return nil
	}
	reactions, ignored, err := normalizeDispatches(result)
	if err != nil {
		if consumers.Redelivering(ctx) {
			return err
		}
		rt.warnf("reactor returned an unusable dispatch, dead-lettered",
			"reactor", s.Reactor, "position", ev.Position, "error", err)
		rt.deadLetter(ctx, s.Name(), ev, err)
		return nil
	}
	// Count what is discarded and say so. A reactor returning plain objects
	// would otherwise dispatch NOTHING, forever, with the log showing only a
	// consumer that keeps up perfectly — the same shape of quiet wrong-doing
	// as a projection returning non-ops.
	if ignored > 0 {
		rt.logger("reactor returned values that are not dispatches; discarded",
			"reactor", s.Reactor, "position", ev.Position, "count", ignored)
	}
	return reactors.Dispatch(ctx, registry, s.Reactor, ev, reactions, rt.logger, rt.warn)
}

// CommandTarget is the slice of the decider registry that ValidateReactorSpec
// needs: which aggregates exist, and which commands each DECLARES.
//
// It is an interface rather than *decider.Registry because a hot reload must
// validate against the registry it is ABOUT to have, not the one it has — see
// reload.go. At boot the live registry is the right answer, because deciders
// are registered before reactors there.
type CommandTarget interface {
	Has(aggregate string) bool
	Commands(aggregate string) []string
}

// ValidateReactorSpec checks every //@dispatches claim against target, so a
// reactor wired to a command that cannot succeed is refused AT LOAD rather
// than silently dropping its reactions at runtime.
//
// This is the same gate //@handles already applies to deciders, one tier
// over: both directives are a claim about what the file talks to, and both
// are checkable before the file goes live.
//
// The three-outcome rule matters and is not obvious:
//
//   - target declares the command               -> pass
//   - target declares commands, this is not one -> REFUSE
//   - target declares NO commands               -> pass, unverifiable
//
// The third case is deliberate. decider.Decider.Commands is documentation,
// not enforcement — Decide still adjudicates, and an unlisted command is not
// rejected there. Refusing an undeclaring target would reject every reactor
// pointing at a hand-written aggregate that never declared, so this gate can
// only tighten what is already claimed. Do not "fix" it into a refusal.
//
// A nil target disables the gate rather than failing everything: callers with
// no registry to check against (dry-run paths, tests) must not be forced to
// invent one.
func ValidateReactorSpec(target CommandTarget, spec *ReactorSpec) error {
	if target == nil {
		return nil
	}
	for _, d := range spec.Dispatches {
		aggregate, command, ok := strings.Cut(d, "/")
		if !ok || aggregate == "" || command == "" {
			// the loader already enforces this shape; kept so the gate is
			// sound on its own rather than by someone else's invariant
			return fmt.Errorf("validation: reactor %s declares //@dispatches %q, which is not <aggregate>/<Command>",
				spec.Reactor, d)
		}
		if !target.Has(aggregate) {
			// distinct from the command case below: <aggregate>/<Command>
			// has two halves, and a missing aggregate is a different
			// operator error from a command typo
			return fmt.Errorf("validation: reactor %s dispatches %s, but no decider is registered for aggregate %q",
				spec.Reactor, d, aggregate)
		}
		declared := target.Commands(aggregate)
		if len(declared) == 0 {
			continue // unverifiable, not invalid — see the doc comment
		}
		if !contains(declared, command) {
			return fmt.Errorf("validation: reactor %s dispatches %s, but aggregate %q accepts only [%s]",
				spec.Reactor, d, aggregate, strings.Join(declared, " "))
		}
	}
	return nil
}

// buildReactorSpec compiles a reactor file.
func buildReactorSpec(rt *GojaRuntime, filename string, src string, t triggers) (*ReactorSpec, error) {
	name := strings.TrimSuffix(filename, ".js")
	prog, err := goja.Compile(filename, src, false)
	if err != nil {
		return nil, fmt.Errorf("functions: compile %s: %w", filename, err)
	}
	spec := &ReactorSpec{
		Reactor:    name,
		EventTypes: t.reactor,
		Dispatches: t.dispatches,
		Target:     t.target,
		Prog:       prog,
		runtime:    rt,
	}
	if t.rows != nil {
		spec.Rows = &ProjectionSpec{Name: spec.Name() + " rows", EventTypes: t.rows.on, Prog: prog, runtime: rt,
			Schemas: []*SchemaSpec{{Collection: t.rows.name, Key: t.rows.key}}}
	}
	return spec, nil
}

// LoadReactorSource loads a JS reactor from source held in memory (the
// editor's candidate code, and the dry run).
func LoadReactorSource(rt *GojaRuntime, name, src string) (*ReactorSpec, error) {
	t, err := parseTriggers(src)
	if err != nil {
		return nil, fmt.Errorf("functions: %s: %w", name, err)
	}
	if len(t.reactor) == 0 {
		return nil, fmt.Errorf("functions: %s: missing //@trigger reactor directive", name)
	}
	return buildReactorSpec(rt, name, src, t)
}

// runReactor executes reactTo(event) in a fresh VM and returns what it gave
// back, un-normalized.
//
// Math.random is seeded from the event position, exactly as a projection's
// is. Delivery is at-least-once, so a replay must produce the SAME
// reactions — an unseeded random would make a retry dispatch something
// different from the attempt it is retrying.
func (r *GojaRuntime) runReactor(spec *ReactorSpec, ev events.Event, rows []any) (result any, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			result = nil
			err = fmt.Errorf("%v", rec)
		}
	}()

	vm, timer := r.newOutboundVM(spec.Reactor)
	defer timer.Stop()
	seedRandom(vm, ev.Position)
	// no read side (P2): which command to send is a write-side decision, and
	// a read model lags. The facts come from the event; the target decider
	// refuses what doesn't hold.
	vm.Set("pb", goja.Undefined())

	var data any
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return nil, fmt.Errorf("reactor %s: event data decode: %w", spec.Reactor, err)
	}
	event := map[string]any{
		"position":    ev.Position,
		"id":          ev.ID,
		"aggregate":   ev.Aggregate,
		"aggregateId": ev.AggregateID,
		"sequence":    ev.Sequence,
		"type":        ev.Type,
		"data":        data,
		"version":     ev.Version,
		"created":     ev.Created,
	}
	vm.Set("event", event)

	if _, err := vm.RunProgram(spec.Prog); err != nil {
		return nil, err
	}
	reactTo, ok := goja.AssertFunction(vm.Get("reactTo"))
	if !ok {
		return nil, fmt.Errorf("reactor %s does not define reactTo(event)", spec.Reactor)
	}
	args := []goja.Value{vm.ToValue(event)}
	if spec.Rows != nil {
		args = append(args, vm.ToValue(rows))
	}
	v, err := reactTo(goja.Undefined(), args...)
	if err != nil {
		return nil, err
	}
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	// a payload field set to undefined is left out of the command, never sent as null
	result = v.Export()
	switch out := result.(type) {
	case []any:
		for i, item := range out {
			if m, ok := item.(map[string]any); ok {
				leaveOutUndefined(vm, v.ToObject(vm).Get(strconv.Itoa(i)), "payload", m["payload"])
			}
		}
	case map[string]any:
		leaveOutUndefined(vm, v, "payload", out["payload"])
	}
	return result, nil
}

// normalizeDispatches turns what reactTo() returned into reactions, counting
// anything that is not a dispatch descriptor rather than dropping it
// silently. A descriptor is {aggregate, id, command, payload?}.
//
// An error means the shape was recognisably a dispatch but unusable (a
// missing aggregate, say) — worth failing loudly, because the author clearly
// meant to send something. A non-descriptor is merely counted: returning a
// stray value is a mistake the count names without failing the delivery.
func normalizeDispatches(result any) ([]reactors.Reaction, int, error) {
	if result == nil {
		return nil, 0, nil
	}
	var raw []any
	switch v := result.(type) {
	case []any:
		raw = v
	case map[string]any:
		raw = []any{v}
	default:
		return nil, 1, nil
	}

	var out []reactors.Reaction
	ignored := 0
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			ignored++
			continue
		}
		aggregate, _ := m["aggregate"].(string)
		id, _ := m["id"].(string)
		command, _ := m["command"].(string)
		if aggregate == "" && id == "" && command == "" {
			ignored++
			continue
		}
		if aggregate == "" || id == "" || command == "" {
			return nil, ignored, fmt.Errorf(
				"dispatch needs aggregate, id and command (got aggregate=%q id=%q command=%q)",
				aggregate, id, command)
		}
		payload := json.RawMessage(`{}`)
		if p, present := m["payload"]; present && p != nil {
			encoded, err := json.Marshal(p)
			if err != nil {
				return nil, ignored, fmt.Errorf("dispatch payload for %s/%s is not encodable: %w", aggregate, command, err)
			}
			payload = encoded
		}
		out = append(out, reactors.Reaction{
			Aggregate: aggregate,
			ID:        id,
			Command:   decider.Command{Name: command, Payload: payload},
		})
	}
	return out, ignored, nil
}

// ReactorDryRun reports what a candidate reactor WOULD dispatch.
type ReactorDryRun struct {
	Reactor string
	// Events is how many matching events were replayed.
	Events int
	// Dispatches is what reactTo() returned across those events. Named for
	// its own shape: `events` already means a count in other modes, and one
	// field meaning two things by mode is a trap for every client.
	Dispatches []DispatchPreview
	// IgnoredValues counts returned values that were not dispatches.
	IgnoredValues int
}

// DispatchPreview is one command a reactor would send.
type DispatchPreview struct {
	CausedBy  int64           `json:"causedBy"`
	Aggregate string          `json:"aggregate"`
	ID        string          `json:"id"`
	Command   string          `json:"command"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// DryRunReactor replays the log through a candidate reactor and reports the
// commands it would dispatch. NOTHING is dispatched: no registry is touched,
// so no decider runs and no event is appended.
func DryRunReactor(store *events.Store, spec *ReactorSpec) (*ReactorDryRun, error) {
	ctx := context.Background()
	out := &ReactorDryRun{Reactor: spec.Reactor}

	var pos int64
	for {
		batch, err := store.Poll(ctx, pos, 100)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		for _, ev := range batch {
			pos = ev.Position
			if !contains(spec.EventTypes, ev.Type) {
				continue
			}
			out.Events++
			rows, err := spec.rowsFor(ctx, store.EventsBefore, ev)
			if err != nil {
				return nil, fmt.Errorf("dryrun: %w", err)
			}
			if err := out.react(spec, ev, rows); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (out *ReactorDryRun) react(spec *ReactorSpec, ev events.Event, rows []any) error {
	result, err := spec.runtime.runReactor(spec, ev, rows)
	if err != nil {
		return fmt.Errorf("dryrun: reactor %s failed at event %d: %w", spec.Reactor, ev.Position, err)
	}
	reactions, ignored, err := normalizeDispatches(result)
	if err != nil {
		return fmt.Errorf("dryrun: reactor %s at event %d: %w", spec.Reactor, ev.Position, err)
	}
	out.IgnoredValues += ignored
	for _, r := range reactions {
		out.Dispatches = append(out.Dispatches, DispatchPreview{
			CausedBy:  ev.Position,
			Aggregate: r.Aggregate,
			ID:        r.ID,
			Command:   r.Command.Name,
			Payload:   r.Command.Payload,
		})
	}
	return nil
}

// DryRunReactorOver reports what a candidate reactor would dispatch for the
// last event of fixture, the ones before it being the history its rows are
// made of. No store is read.
func DryRunReactorOver(spec *ReactorSpec, fixture []events.Event) (*ReactorDryRun, error) {
	out := &ReactorDryRun{Reactor: spec.Reactor}
	if len(fixture) == 0 {
		return out, nil
	}
	ev := fixture[len(fixture)-1]
	if !contains(spec.EventTypes, ev.Type) {
		return out, nil
	}
	out.Events = 1
	var rows []any
	if spec.Rows != nil {
		var err error
		if rows, err = spec.foldRows(fixture[:len(fixture)-1]); err != nil {
			return nil, err
		}
	}
	return out, out.react(spec, ev, rows)
}

// compile-time proof that a spec really is a consumer
var _ interface {
	Name() string
	Apply(context.Context, events.Event) error
} = (*ReactorSpec)(nil)
