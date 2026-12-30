package functions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/dop251/goja"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// DeciderSpec is a JS decider: its aggregate, declared event coverage,
// transforms and code.
type DeciderSpec struct {
	Aggregate string
	Handles   []string
	// Commands is the optional //@commands declaration — see
	// decider.Decider.Commands for why it exists.
	Commands []string
	// Produces is the optional //@produces declaration: command -> the
	// events it may append. //@commands and //@handles each name one side
	// and nothing joined a pair, so before this an export could not say
	// which command caused which event and had to list them all.
	Produces   map[string][]string
	Transforms []TransformSpec
	// Hooks are the hand-written functions (//@hooks) the decider calls,
	// compiled in from its //@hand file; loading refuses one not defined.
	Hooks []string
	// Authorize is the optional //@authorize declaration: command -> who
	// may send it. Nil or empty: no command of this decider is checked.
	Authorize map[string]cmdauth.Policy
	// Requests is the optional //@request declaration: command -> what a
	// request for it must carry.
	Requests map[string]cmdauth.Request
	// StateVersion, Continues and CarriesTo are decider.Decider's, from
	// //@stateVersion (the source's own hash without one), //@continues and
	// //@carriesTo.
	StateVersion string
	Continues    map[string]string
	CarriesTo    map[string]string
	Prog         *goja.Program
	runtime      *GojaRuntime
}

// CommandPolicies is the gateway policy table the active JS deciders
// declare, keyed by (aggregate, command) as a request names them. A decider
// with no //@authorize adds nothing, so a deployment that declares none gets
// an empty table and every command is allowed, as before.
func CommandPolicies(deciders map[string]*DeciderSpec) map[cmdauth.Key]cmdauth.Policy {
	out := map[cmdauth.Key]cmdauth.Policy{}
	for _, spec := range deciders {
		for cmd, p := range spec.Authorize {
			out[cmdauth.Key{Aggregate: spec.Aggregate, Command: cmd}] = p
		}
	}
	return out
}

// CommandRequests is what each command of the active JS deciders must carry
// (//@request), for the gateway, keyed as CommandPolicies is.
func CommandRequests(deciders map[string]*DeciderSpec) map[cmdauth.Key]cmdauth.Request {
	out := map[cmdauth.Key]cmdauth.Request{}
	for _, spec := range deciders {
		for cmd, r := range spec.Requests {
			out[cmdauth.Key{Aggregate: spec.Aggregate, Command: cmd}] = r
		}
	}
	return out
}

// TransformSpec declares an upcaster transform_<Type>_<From>_to_<To>(data).
type TransformSpec struct {
	Type string
	From int64
	To   int64
}

// UntypedDecider adapts the spec to the decider registry's Untyped contract.
//
// Events handed to Evolve are expected to be upcast already: the store's
// read path applies the transform chains (see BuildUpcaster), and every
// production/validation/dry-run fold reads through the store. Validation
// and dry-run additionally apply spec.upcast themselves so they stay
// correct regardless of how the store's upcaster is currently wired
// (idempotent: a transform only fires on an exact From == version match).
func (spec *DeciderSpec) UntypedDecider() decider.Untyped {
	return decider.Untyped{
		Commands:     spec.Commands,
		StateVersion: spec.StateVersion,
		Continues:    spec.Continues,
		CarriesTo:    spec.CarriesTo,
		Initial: func() any {
			state, err := spec.runtime.runInitial(spec)
			if err != nil {
				// initialState must not fail; a zero map keeps the system
				// alive and surfaces the real error on first use
				spec.runtime.logger("initialState failed", "decider", spec.Aggregate, "error", err)
				return map[string]any{}
			}
			return state
		},
		Decide: func(cmd decider.Command, state any, meta map[string]any) ([]events.NewEvent, error) {
			return spec.runtime.runDecide(spec, cmd, state, meta)
		},
		Evolve: func(state any, ev events.Event) (any, error) {
			return spec.runtime.runEvolve(spec, state, ev)
		},
	}
}

// ---------------------------------------------------------------------
// tier-3 VM: structurally neutered for decider execution
// ---------------------------------------------------------------------

// newDeciderVM builds a VM for decider code: console is available, but
// Math.random throws, Date is absent, and there are NO pb bindings —
// deciders decide from command+state only. Time comes through the command
// envelope (command.now), injected by the registry and recorded in the
// produced events' metadata.
func (r *GojaRuntime) newDeciderVM(name string) (*goja.Runtime, *time.Timer) {
	vm, timer := r.newVM(name)

	vm.Set("pb", goja.Undefined())
	vm.Set("Date", goja.Undefined())
	if math := vm.Get("Math"); math != nil {
		_ = math.ToObject(vm).Set("random", vm.ToValue(func() {
			panic(vm.NewTypeError("Math.random is not available in decider functions"))
		}))
	}

	return vm, timer
}

func (r *GojaRuntime) runInitial(spec *DeciderSpec) (any, error) {
	vm, timer := r.newDeciderVM(spec.Aggregate)
	defer timer.Stop()
	if _, err := vm.RunProgram(spec.Prog); err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(vm.Get("initialState"))
	if !ok {
		return nil, fmt.Errorf("decider %s does not define initialState()", spec.Aggregate)
	}
	v, err := fn(goja.Undefined())
	if err != nil {
		return nil, err
	}
	return v.Export(), nil
}

func (r *GojaRuntime) runDecide(spec *DeciderSpec, cmd decider.Command, state any, meta map[string]any) (result []events.NewEvent, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			result = nil
			err = decider.Fault(fmt.Errorf("%v", rec))
		}
	}()

	vm, timer := r.newDeciderVM(spec.Aggregate)
	defer timer.Stop()
	if _, err := vm.RunProgram(spec.Prog); err != nil {
		return nil, decider.Fault(err)
	}

	var payload any
	if len(cmd.Payload) > 0 {
		if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
			return nil, err
		}
	}
	command := map[string]any{
		"name":       cmd.Name,
		"payload":    payload,
		"now":        meta["now"],
		"actor":      meta["actor"],
		"provenance": meta["provenance"],
	}

	fn, ok := goja.AssertFunction(vm.Get("decide"))
	if !ok {
		return nil, decider.Fault(fmt.Errorf("decider %s does not define decide(command, state)", spec.Aggregate))
	}
	v, err := fn(goja.Undefined(), vm.ToValue(command), vm.ToValue(state))
	if err != nil {
		// a throw is the decider's rejection; the execution timeout (an
		// interrupt) is the decider never reaching a verdict at all
		var interrupted *goja.InterruptedError
		if errors.As(err, &interrupted) {
			return nil, decider.Fault(err)
		}
		return nil, rejection(err)
	}
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}

	exported := v.Export()
	list, ok := exported.([]any)
	if !ok {
		return nil, decider.Fault(fmt.Errorf("decider %s: decide must return an array of events, got %T", spec.Aggregate, exported))
	}
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, decider.Fault(fmt.Errorf("decider %s: event must be {type, data}, got %T", spec.Aggregate, item))
		}
		typ, _ := m["type"].(string)
		if typ == "" {
			return nil, decider.Fault(fmt.Errorf("decider %s: event is missing its type", spec.Aggregate))
		}
		leaveOutUndefined(vm, v.ToObject(vm).Get(strconv.Itoa(i)), "data", m["data"])
		data, err := json.Marshal(m["data"])
		if err != nil {
			return nil, decider.Fault(err)
		}
		ne := events.NewEvent{Type: typ, Data: data}
		if ver, ok := m["version"]; ok {
			ne.Version = toInt64(ver)
		}
		result = append(result, ne)
	}
	return result, nil
}

// leaveOutUndefined drops from an exported object each field the function set
// to undefined, as JSON.stringify does: the object in item's property prop.
// Exported, undefined and null are both nil, and they differ: a
// field left out stays as it was, one given as null is cleared
// (eventmodelschema 6.9.0).
func leaveOutUndefined(vm *goja.Runtime, item goja.Value, prop string, exported any) {
	fields, ok := exported.(map[string]any)
	if !ok {
		return
	}
	value := item.ToObject(vm).Get(prop).ToObject(vm)
	for k, v := range fields {
		if v == nil && goja.IsUndefined(value.Get(k)) {
			delete(fields, k)
		}
	}
}

func (r *GojaRuntime) runEvolve(spec *DeciderSpec, state any, ev events.Event) (result any, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			result = state
			err = fmt.Errorf("%v", rec)
		}
	}()

	vm, timer := r.newDeciderVM(spec.Aggregate)
	defer timer.Stop()
	if _, err := vm.RunProgram(spec.Prog); err != nil {
		return nil, err
	}

	var data any
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return nil, err
	}
	event := map[string]any{
		"type":    ev.Type,
		"data":    data,
		"version": ev.Version,
	}

	fn, ok := goja.AssertFunction(vm.Get("evolve"))
	if !ok {
		return nil, fmt.Errorf("decider %s does not define evolve(state, event)", spec.Aggregate)
	}
	v, err := fn(goja.Undefined(), vm.ToValue(state), vm.ToValue(event))
	if err != nil {
		return nil, err
	}
	return v.Export(), nil
}

// ---------------------------------------------------------------------
// transforms (upcasters)
// ---------------------------------------------------------------------

// BuildUpcaster composes the per-decider transform chains into one
// store-level upcaster (events.Store.SetUpcaster): events route by
// aggregate to their decider's chain; events of aggregates without a JS
// decider pass through untouched. Returns nil when there are no specs.
func BuildUpcaster(specs []*DeciderSpec) func(events.Event) (events.Event, error) {
	if len(specs) == 0 {
		return nil
	}
	byAggregate := make(map[string]*DeciderSpec, len(specs))
	for _, spec := range specs {
		byAggregate[spec.Aggregate] = spec
	}
	return func(ev events.Event) (events.Event, error) {
		spec, ok := byAggregate[ev.Aggregate]
		if !ok {
			return ev, nil
		}
		return spec.upcast(ev)
	}
}

// upcast applies the declared transform chain to bring ev to the latest
// version of its type before evolve sees it.
func (spec *DeciderSpec) upcast(ev events.Event) (events.Event, error) {
	for {
		var next *TransformSpec
		for i := range spec.Transforms {
			if spec.Transforms[i].Type == ev.Type && spec.Transforms[i].From == ev.Version {
				next = &spec.Transforms[i]
				break
			}
		}
		if next == nil {
			return ev, nil
		}
		data, err := spec.runtime.runTransform(spec, *next, ev.Data)
		if err != nil {
			return ev, err
		}
		ev.Data = data
		ev.Version = next.To
	}
}

func (spec *DeciderSpec) transformName(t TransformSpec) string {
	return fmt.Sprintf("transform_%s_%d_to_%d", t.Type, t.From, t.To)
}

func (r *GojaRuntime) runTransform(spec *DeciderSpec, t TransformSpec, data json.RawMessage) (json.RawMessage, error) {
	vm, timer := r.newDeciderVM(spec.Aggregate)
	defer timer.Stop()
	if _, err := vm.RunProgram(spec.Prog); err != nil {
		return nil, err
	}

	name := spec.transformName(t)
	fn, ok := goja.AssertFunction(vm.Get(name))
	if !ok {
		return nil, fmt.Errorf("decider %s declares //@transform %s %d %d but does not define %s(data)",
			spec.Aggregate, t.Type, t.From, t.To, name)
	}

	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	v, err := fn(goja.Undefined(), vm.ToValue(parsed))
	if err != nil {
		return nil, err
	}
	return json.Marshal(v.Export())
}

// ---------------------------------------------------------------------
// boot-time dry-run validation
// ---------------------------------------------------------------------

// ValidateDeciderSpec dry-runs the decider against existing history before
// it is registered: the program must define the contract functions plus all
// declared transforms, and every existing stream of the aggregate must fold
// through evolve without error, with every event type covered by
// //@handles. (Historical commands are not persisted, so validation covers
// the "prior events" half of the dry-run harness.)
func ValidateDeciderSpec(store *events.Store, spec *DeciderSpec) error {
	ctx := context.Background()

	// contract probe: required functions exist
	if _, err := spec.runtime.runInitial(spec); err != nil {
		return fmt.Errorf("validation: %w", err)
	}
	vm, timer := spec.runtime.newDeciderVM(spec.Aggregate)
	if _, err := vm.RunProgram(spec.Prog); err != nil {
		timer.Stop()
		return fmt.Errorf("validation: %w", err)
	}
	for _, fnName := range []string{"decide", "evolve"} {
		if _, ok := goja.AssertFunction(vm.Get(fnName)); !ok {
			timer.Stop()
			return fmt.Errorf("validation: decider %s does not define %s", spec.Aggregate, fnName)
		}
	}
	for _, h := range spec.Hooks {
		if _, ok := goja.AssertFunction(vm.Get(h)); !ok {
			timer.Stop()
			return fmt.Errorf("validation: decider %s calls the hand-written hook %s, which its hand file does not define",
				spec.Aggregate, h)
		}
	}
	for _, t := range spec.Transforms {
		if _, ok := goja.AssertFunction(vm.Get(spec.transformName(t))); !ok {
			timer.Stop()
			return fmt.Errorf("validation: decider %s declares //@transform %s %d %d but does not define %s(data)",
				spec.Aggregate, t.Type, t.From, t.To, spec.transformName(t))
		}
	}
	timer.Stop()

	// fold every existing stream of this aggregate
	streamIDs, err := store.ListStreams(ctx, spec.Aggregate)
	if err != nil {
		return err
	}
	for _, id := range streamIDs {
		if _, _, err := spec.foldStream(ctx, store, id); err != nil {
			return fmt.Errorf("validation: decider %s: %w", spec.Aggregate, err)
		}
	}
	return nil
}

// foldStream folds one stream as the registry would (decider.LoadReplay),
// returning its state and how many events that took.
//
// Each event is upcast with THIS spec first: validation and a dry run must
// not depend on how the store's upcaster is wired, which knows only the
// deployed specs (idempotent otherwise: a transform fires only on an exact
// version match).
func (spec *DeciderSpec) foldStream(ctx context.Context, store *events.Store, id string) (state any, folded int, err error) {
	replay, err := decider.LoadReplay(ctx, store, spec.Aggregate, id, spec.StateVersion)
	if err != nil {
		return nil, 0, err
	}
	state, err = replay.Fold(spec.UntypedDecider(), func(ev events.Event) (events.Event, error) {
		up, err := spec.upcast(ev)
		if err != nil {
			return ev, fmt.Errorf("upcasting stream %s failed at %s#%d: %w", id, ev.Type, ev.Sequence, err)
		}
		if !contains(spec.Handles, up.Type) {
			return ev, fmt.Errorf("stream %s contains %s which is not declared in //@handles", id, up.Type)
		}
		return up, nil
	})
	var failed *decider.FoldError
	if errors.As(err, &failed) {
		return nil, 0, fmt.Errorf("folding stream %s failed at %s#%d: %w", id, failed.Event.Type, failed.Event.Sequence, failed.Err)
	}
	return state, len(replay.Events), err
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		s := fmt.Sprint(v)
		var i int64
		_, _ = fmt.Sscan(s, &i)
		return i
	}
}

// jsRejection is a decider's refusal: the text it threw, without the stack
// goja appends ("Error: order already exists at decide (order.js:21:33)").
// The text is the domain's answer, so it is what a caller is told and what
// an error scenario compares (schema 3.10.0: a scenario of kind error
// names the message). The goja exception, stack included, stays reachable
// through Unwrap.
type jsRejection struct {
	message string
	err     error
}

func (r *jsRejection) Error() string { return r.message }
func (r *jsRejection) Unwrap() error { return r.err }

// rejection turns a throw from decide into the decider's refusal: a plain
// Error's message, or the thrown value itself (`throw 'no'`). Any other
// error class keeps its name ("TypeError: ..."): that is the decider
// failing, not a rule refusing, and the name says so.
func rejection(err error) error {
	var exc *goja.Exception
	if !errors.As(err, &exc) || exc.Value() == nil {
		return err
	}
	v := exc.Value()
	if obj, ok := v.(*goja.Object); ok {
		if m := obj.Get("message"); m != nil && !goja.IsUndefined(m) && !goja.IsNull(m) {
			msg := m.String()
			if n := obj.Get("name"); n != nil && !goja.IsUndefined(n) && n.String() == "Forbidden" {
				return decider.Forbidden(msg)
			}
			if n := obj.Get("name"); n != nil && !goja.IsUndefined(n) && n.String() != "Error" {
				msg = n.String() + ": " + msg
			}
			return &jsRejection{message: msg, err: err}
		}
	}
	return &jsRejection{message: v.String(), err: err}
}
