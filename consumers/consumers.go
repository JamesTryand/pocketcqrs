// Package consumers provides the shared checkpointed-consumption engine:
// named consumers follow the event log in position order with durable
// checkpoints, so delivery survives restarts. Checkpoints normally live in
// the same event store being polled (NewEngine); a read-only replica polls
// one store but checkpoints to a different, locally writable one
// (NewEngineWithCheckpoints).
//
// Projections and event-triggered functions are both consumers. Delivery is
// at-least-once: a consumer's Apply must be idempotent, or accept that a
// crash between Apply and checkpoint advance replays the event.
package consumers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// Consumer processes events from the log in position order.
type Consumer interface {
	// Name is the durable checkpoint key.
	Name() string
	// Apply handles one event. Must be idempotent.
	Apply(ctx context.Context, ev events.Event) error
}

// ReadModel is an optional interface a Consumer implements to say whether
// queries read its output. A read model's lag, and whether it is blocked,
// count toward the node's readiness (health/telemetry contract section 4.5);
// reactors and effect functions only delay side effects, so they are reported
// as metrics instead. A consumer without it is a read model exactly when it
// owns collections (Collections() []string, as every Go and JS projection
// does).
type ReadModel interface {
	IsReadModel() bool
}

// IsReadModel reports whether c counts toward readiness (see ReadModel).
func IsReadModel(c Consumer) bool {
	if r, ok := c.(ReadModel); ok {
		return r.IsReadModel()
	}
	_, owns := c.(interface{ Collections() []string })
	return owns
}

// Effect is an optional interface a Consumer implements to say it acts on
// the world: dispatches commands (a reactor), calls out (an event-triggered
// function, the external caller), sends mail. An event brought in by an
// import (events.IsImported) already happened at another deployment, side
// effects included, so the engine does not Apply it to an effect consumer.
// It is not hidden either: a consumer that folds its own state from the
// events (a process manager, which must never read a projection instead)
// implements Folder and is handed the event there, so its running state is
// right for the next native event. Its checkpoint passes the event as usual.
//
// This is the one place the skip lives, for every effect consumer, whatever
// its lag, on replay, and with a server running: no checkpoint is moved by
// the import itself.
type Effect interface {
	IsEffect() bool
}

// Folder is implemented by an Effect consumer that folds state from the
// events it is given: Fold takes an imported event into that state without
// acting on it.
type Folder interface {
	Fold(ctx context.Context, ev events.Event) error
}

// IsEffect reports whether c acts on the world (see Effect).
func IsEffect(c Consumer) bool {
	e, ok := c.(Effect)
	return ok && e.IsEffect()
}

// Committer is a consumer that applies an event and records its position in
// one transaction of its own store: a projection's row ops and its
// position in data.db, so a crash between them can't apply an event twice
// or lose one. The engine calls Commit instead of Apply then SaveCheckpoint,
// and reads the position from the consumer's own store (OwnCheckpoints).
type Committer interface {
	Commit(ctx context.Context, ev events.Event) error
}

// ErrNoCheckpoint is a consumer's own store saying it holds no position for
// the name yet: the engine reads the name's position from its own store
// instead, once (a projection moving its position into data.db carries on
// where it was rather than replaying everything).
var ErrNoCheckpoint = errors.New("consumers: no checkpoint recorded")

// deliver hands ev to c: Commit for a Committer, else Apply, except that an
// effect consumer folds an imported event instead of acting on it (see
// Effect).
func deliver(ctx context.Context, c Consumer, ev events.Event) error {
	if cm, ok := c.(Committer); ok {
		return cm.Commit(ctx, ev)
	}
	if IsEffect(c) && events.IsImported(ev) {
		if f, ok := c.(Folder); ok {
			return f.Fold(ctx, ev)
		}
		return nil
	}
	return c.Apply(ctx, ev)
}

// RebuildRequests is where "rebuild this projection" is recorded, by the
// CLI, the admin API or the dashboard, for the engine to consume. It belongs
// to the node whose engine acts on it (the node's own data, never the
// replicated log). A request is per name, so a repeated one is harmless.
type RebuildRequests interface {
	// Pending lists the names with a rebuild requested.
	Pending(ctx context.Context) ([]string, error)
	// Done takes a request off once the engine has acted on it.
	Done(ctx context.Context, name string) error
}

// takeRebuilds consumes the pending rebuild requests, between passes. A
// rebuild is done by this engine, never by a second one beside it: wipe the
// projection's collections (e.Wipe), reset its checkpoint to 0, take the
// request off, and let the pass replay it from the start. The projection's
// read model is empty or partial until the replay catches up, which is
// accepted (eventual consistency). Each step is repeatable, so a crash
// anywhere leaves the request to be done again from the start.
func (e *Engine) takeRebuilds(ctx context.Context, cs []Consumer) {
	if e.Rebuilds == nil || e.Wipe == nil {
		return
	}
	names, err := e.Rebuilds.Pending(ctx)
	if err != nil {
		e.logger("rebuild requests unreadable", "error", err)
		return
	}
	for _, name := range names {
		var c Consumer
		for _, candidate := range cs {
			if candidate.Name() == name {
				c = candidate
				break
			}
		}
		if c == nil {
			continue // not run by this engine (yet): kept for when it is
		}
		if _, ok := c.(interface{ Collections() []string }); !ok {
			e.logger("only a projection can be rebuilt; request dropped", "consumer", name)
			if err := e.Rebuilds.Done(ctx, name); err != nil {
				e.logger("rebuild request not taken off", "consumer", name, "error", err)
			}
			continue
		}
		if err := e.Wipe(ctx, c); err != nil {
			e.logger("rebuild: wiping the projection failed; retrying next pass", "projection", name, "error", err)
			continue
		}
		if err := e.checkpointsFor(c).SaveCheckpoint(ctx, name, 0); err != nil {
			e.logger("rebuild: resetting the checkpoint failed; retrying next pass", "projection", name, "error", err)
			continue
		}
		if err := e.Rebuilds.Done(ctx, name); err != nil {
			e.logger("rebuild request not taken off; it will be done again", "projection", name, "error", err)
		}
		e.logger("projection rebuild started: replaying from the start", "projection", name)
	}
}

// OwnCheckpoints is an optional interface a Consumer implements to keep its
// position somewhere other than the engine's checkpoint store. For a consumer
// whose progress belongs to the process rather than the database: the
// personal-data cache evictor empties a per-process cache, so a durable,
// shared position would let one process skip an erasure its cache never saw.
// Engine.Checkpoint reports this store's position for such a consumer.
type OwnCheckpoints interface {
	Checkpoints() CheckpointStore
}

// MemoryCheckpoints is a process-local CheckpointStore, for OwnCheckpoints.
// A name never saved reads as Start.
type MemoryCheckpoints struct {
	Start int64

	mu  sync.Mutex
	pos map[string]int64
}

func (m *MemoryCheckpoints) Checkpoint(_ context.Context, name string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pos[name]; ok {
		return p, nil
	}
	return m.Start, nil
}

func (m *MemoryCheckpoints) SaveCheckpoint(_ context.Context, name string, position int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pos == nil {
		m.pos = map[string]int64{}
	}
	m.pos[name] = position
	return nil
}

// HeadSource is an optional interface a PollSource implements to report the
// newest committed position, for each consumer's lag in positions.
// *events.Store satisfies it. Without it that lag is unknown.
type HeadSource interface {
	MaxPosition(ctx context.Context) (int64, error)
}

// State is a consumer's state, as the health/telemetry contract names it
// (STATE-MACHINES.md, machine 2, ReadModelConsumer). Stopped needs no value:
// an unregistered consumer is simply not listed.
type State int

const (
	// Current: lag within the engine's LagThreshold.
	Current State = iota
	// Behind: lag over the threshold, or not yet measured (the consumer has
	// not run a pass).
	Behind
	// Blocked: stuck on a failing event (or failing to read), retrying
	// every pass (after growing gaps for a consumer that sets aside).
	Blocked
)

func (s State) String() string {
	switch s {
	case Current:
		return "current"
	case Behind:
		return "behind"
	default:
		return "blocked"
	}
}

// Status is one consumer's progress, from Engine.Status.
type Status struct {
	Name string
	// ReadModel: counts toward readiness (see ReadModel).
	ReadModel bool
	State     State
	// Checkpoint is the last position it applied; nil before its first pass.
	Checkpoint *int64
	// LagPositions is how far behind the log head it was as of its last
	// pass; nil when the source has no HeadSource, or before its first pass.
	LagPositions *int64
	// LagSeconds is the age of the oldest event it has not yet applied (0
	// when caught up); nil before its first pass.
	LagSeconds *float64
}

// DefaultLagThreshold is Engine.LagThreshold's default.
const DefaultLagThreshold = 5 * time.Second

// progress is a consumer's progress as of its latest pass: its checkpoint,
// the log head that pass saw (nil: unknown), when the oldest event it has not
// applied was committed (zero: caught up), and whether it is blocked.
type progress struct {
	checkpoint   int64
	head         *int64
	pendingSince time.Time
	blocked      bool
}

// PollSource is the event feed an Engine follows: Poll for catch-up batches,
// Subscribe for the in-process nudge that shortens the usual tick latency.
// *events.Store satisfies this whether opened with Open or OpenReadOnly.
type PollSource interface {
	Poll(ctx context.Context, after int64, limit int) ([]events.Event, error)
	Subscribe(fn func(events.Event))
}

// CheckpointStore durably persists consumer progress. *events.Store
// satisfies this, but only when opened with Open — a Store opened with
// OpenReadOnly returns events.ErrReadOnly from SaveCheckpoint, which is why
// a secondary polling a read-only replica needs a *different*,
// locally-writable CheckpointStore (see NewEngineWithCheckpoints).
type CheckpointStore interface {
	Checkpoint(ctx context.Context, name string) (int64, error)
	SaveCheckpoint(ctx context.Context, name string, position int64) error
}

// Engine polls an event source and feeds every registered consumer
// independently, each with its own durable checkpoint.
type Engine struct {
	source      PollSource
	checkpoints CheckpointStore

	// mu guards consumers so the set can be swapped (hot reload) while
	// the poll loop runs.
	mu        sync.RWMutex
	consumers []Consumer

	nudge  chan struct{}
	tick   time.Duration
	logger func(msg string, args ...any)

	// LagThreshold is how old the oldest unapplied event may be before a
	// consumer counts as Behind rather than Current. Set it before Start.
	LagThreshold time.Duration

	// Rebuilds and Wipe, set together before Start, let the engine rebuild
	// a projection on request (see takeRebuilds): Rebuilds is where the
	// requests are recorded, Wipe empties a projection's collections. With
	// either nil, requests are not consumed.
	Rebuilds RebuildRequests
	Wipe     func(ctx context.Context, c Consumer) error

	// progressMu guards progress: each consumer's progress as of its latest
	// pass, for Status. Written only by the pass.
	progressMu sync.Mutex
	progress   map[string]progress

	// watchers are told (coalesced, never blocking the engine) when a consumer's checkpoint, head or blocked state
	// changes (WatchProgress, v0.37.0)
	watchMu  sync.Mutex
	watchers map[chan struct{}]struct{}
	now      func() time.Time

	// DeadLetters, set before Start, is where an event a consumer that sets
	// aside (SetsAside) could not apply is kept once the engine stops
	// retrying it. nil: such an event is retried every pass, for ever, as
	// before v0.41.0.
	DeadLetters DeadLetterSink
	// RetryFor is how long a consumer that sets aside has an event retried,
	// with growing gaps, before it is kept as a dead letter; zero or less is
	// DefaultRetryFor. The time starts at the first failed try this process
	// saw: a restart starts it again, so an event can wait longer than
	// RetryFor across restarts, never shorter.
	RetryFor time.Duration

	// failing is each consumer that sets aside's event being retried: when
	// it first failed and when it is tried next. Written only by the pass.
	failMu  sync.Mutex
	failing map[string]failure
}

// SetsAside is a consumer whose event, when it keeps failing, may be kept as
// a dead letter so that the events after it go on: a reactor, whose work is a
// command a person can send again once its cause is mended (the venture hub's
// QUESTIONS GM1, 2026-12-22). The engine retries the event with growing gaps
// for RetryFor, then keeps it in DeadLetters, says so, and moves the
// consumer's position past it; a failure that says it is permanent
// (IsPermanent, such as an erased data subject) is kept at once. A projection
// never sets aside: a read model that skipped an event would be wrong for
// good. A Committer is never set aside (its position lives in its own store).
type SetsAside interface {
	SetsAside() bool
}

// DeadLetterSink keeps an event a consumer could not apply, with the streams
// it holds (Holding), and finds the pending letter a later reaction to a
// stream waits behind. *events.Store satisfies it.
type DeadLetterSink interface {
	AddDeadLetterHolding(ctx context.Context, consumer string, ev events.Event, cause error, holds []events.Stream) (int64, error)
	HoldingBefore(ctx context.Context, stream events.Stream, position int64) (id, eventPos int64, found bool, err error)
}

// Holding is an error naming the streams its event's reactions not yet
// applied were bound for (the venture hub's QUESTIONS GM4 (b), 2026-12-22).
// While the event is retried, a later reaction to one of them, by any
// reactor of this engine, waits behind it; once it is kept as a dead letter,
// the letter holds them (events.DeadLetter.Holds) until a person replays or
// dismisses it. reactors.Dispatch returns such errors.
type Holding interface {
	Holds() []events.Stream
}

// Hold wraps err with the streams it holds. A nil err, or no streams, is
// returned as it is.
func Hold(err error, holds []events.Stream) error {
	if err == nil || len(holds) == 0 {
		return err
	}
	return &holdingError{err: err, holds: holds}
}

type holdingError struct {
	err   error
	holds []events.Stream
}

func (h *holdingError) Error() string          { return h.err.Error() }
func (h *holdingError) Unwrap() error          { return h.err }
func (h *holdingError) Holds() []events.Stream { return h.holds }

func holdsOf(err error) []events.Stream {
	var h Holding
	if errors.As(err, &h) {
		return h.Holds()
	}
	return nil
}

// WaitingError is a reaction to Stream that waits behind an earlier one to
// the same stream: a pending dead letter (Letter, kept at once: nothing
// changes until a person replays or dismisses that letter, so replaying in
// order recovers both), or a reaction still being retried (Consumer, waited
// for without a retry time of its own).
type WaitingError struct {
	Stream events.Stream
	// Letter is the dead letter it waits behind; 0 when it waits behind a
	// reaction still being retried.
	Letter int64
	// Position is the event position of what it waits behind.
	Position int64
	// Consumer is the reactor whose reaction is still being retried.
	Consumer string
}

func (w *WaitingError) Error() string {
	if w.Letter != 0 {
		return fmt.Sprintf("waits behind dead letter #%d (position %d) for %s: replay or dismiss that one first", w.Letter, w.Position, w.Stream)
	}
	return fmt.Sprintf("waits behind %s's reaction at position %d for %s, still being retried", w.Consumer, w.Position, w.Stream)
}

// Permanent: behind a dead letter, no retry can succeed until a person acts.
func (w *WaitingError) Permanent() bool { return w.Letter != 0 }

// Holds: what waits holds its own stream too, so the reactions after it keep
// their order.
func (w *WaitingError) Holds() []events.Stream { return []events.Stream{w.Stream} }

type deliveryKey struct{}

type delivery struct {
	e        *Engine
	consumer string
}

// Held reports whether a reaction to stream, from the event at position, must
// wait behind an earlier one to the same stream: a *WaitingError, or nil. It
// asks the engine delivering the event (nil outside one): a pending dead
// letter holding stream from an earlier position, read from the store each
// time, or a reaction from an earlier position still being retried by any
// consumer of the engine. A reaction from the same or an earlier position
// never waits.
func Held(ctx context.Context, stream events.Stream, position int64) error {
	d, _ := ctx.Value(deliveryKey{}).(*delivery)
	if d == nil {
		return nil
	}
	return d.e.held(ctx, stream, position)
}

func (e *Engine) held(ctx context.Context, stream events.Stream, position int64) error {
	if e.DeadLetters != nil {
		id, pos, found, err := e.DeadLetters.HoldingBefore(ctx, stream, position)
		if err != nil {
			return fmt.Errorf("finding what a reaction to %s waits behind: %w", stream, err)
		}
		if found {
			return &WaitingError{Stream: stream, Letter: id, Position: pos}
		}
	}
	e.failMu.Lock()
	defer e.failMu.Unlock()
	var behind *WaitingError
	for name, f := range e.failing {
		if f.position >= position || (behind != nil && f.position >= behind.Position) {
			continue
		}
		for _, h := range f.holds {
			if h == stream {
				behind = &WaitingError{Stream: stream, Position: f.position, Consumer: name}
				break
			}
		}
	}
	if behind != nil {
		return behind
	}
	return nil
}

// withDelivery marks ctx as this engine delivering to the consumer named
// name, so its reactions can ask Held.
func (e *Engine) withDelivery(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, deliveryKey{}, &delivery{e: e, consumer: name})
}

// DefaultRetryFor is how long an event of a consumer that sets aside is
// retried before it is kept as a dead letter, when Engine.RetryFor is unset:
// long enough to ride out a restart or a short outage of something it needs.
const DefaultRetryFor = time.Hour

// The gaps between tries grow from firstRetryGap, doubling, to maxRetryGap.
const (
	firstRetryGap = time.Second
	maxRetryGap   = 5 * time.Minute
)

// ErrNoConsumer is Redeliver finding no consumer of that name in this
// process.
var ErrNoConsumer = errors.New("consumers: no consumer of that name runs here")

// ErrNotSetAside is Redeliver finding a consumer of that name that does not
// set events aside, so it has no dead letters to replay.
var ErrNotSetAside = errors.New("consumers: that consumer does not set events aside")

// IsPermanent reports whether err says, anywhere in its chain, that no retry
// can ever succeed (a Permanent() bool method answering true): such an event
// is kept as a dead letter at once rather than retried for RetryFor.
func IsPermanent(err error) bool {
	var p interface{ Permanent() bool }
	return errors.As(err, &p) && p.Permanent()
}

type failure struct {
	position    int64
	first, next time.Time
	attempts    int
	// waiting: it waits behind an earlier reaction still being retried, so
	// its retry time has not started and its tries count as waits.
	waiting bool
	waits   int
	// holds: the streams its reactions not yet applied were bound for.
	holds []events.Stream
}

func setsAside(c Consumer) bool {
	s, ok := c.(SetsAside)
	_, commits := c.(Committer)
	return ok && s.SetsAside() && !commits
}

func retryGap(attempts int) time.Duration {
	if attempts > 20 {
		return maxRetryGap
	}
	gap := firstRetryGap << (attempts - 1)
	if gap > maxRetryGap {
		return maxRetryGap
	}
	return gap
}

func (e *Engine) retryFor() time.Duration {
	if e.RetryFor <= 0 {
		return DefaultRetryFor
	}
	return e.RetryFor
}

// waiting reports whether the consumer named name is waiting out the gap
// before its failing event's next try.
func (e *Engine) waiting(name string) bool {
	e.failMu.Lock()
	defer e.failMu.Unlock()
	f, ok := e.failing[name]
	return ok && e.now().Before(f.next)
}

func (e *Engine) clearFailure(name string) {
	e.failMu.Lock()
	delete(e.failing, name)
	e.failMu.Unlock()
}

// setAside is the engine's answer to a failed delivery of ev to c: true when
// ev has been kept as a dead letter and the consumer goes on past it; false
// when ev is retried (after a gap, for a consumer that sets aside; next pass
// otherwise). The error is a dead letter that could not be written.
func (e *Engine) setAside(ctx context.Context, c Consumer, name string, ev events.Event, cause error) (bool, error) {
	if e.DeadLetters == nil || !setsAside(c) {
		return false, nil
	}
	now := e.now()
	e.failMu.Lock()
	f, ok := e.failing[name]
	if !ok || f.position != ev.Position || f.waiting {
		// waiting behind another reaction started no retry time of its own
		f = failure{position: ev.Position, first: now}
	}
	f.attempts++
	f.next = now.Add(retryGap(f.attempts))
	f.holds = holdsOf(cause)
	if e.failing == nil {
		e.failing = map[string]failure{}
	}
	e.failing[name] = f
	e.failMu.Unlock()

	permanent := IsPermanent(cause)
	if !permanent && now.Sub(f.first) < e.retryFor() {
		return false, nil
	}
	id, err := e.DeadLetters.AddDeadLetterHolding(ctx, name, ev, cause, f.holds)
	if err != nil {
		return false, fmt.Errorf("keeping position %d as a dead letter: %w", ev.Position, err)
	}
	e.clearFailure(name)
	why := "it kept failing for " + e.retryFor().String()
	var w *WaitingError
	switch {
	case errors.As(cause, &w) && w.Permanent():
		why = fmt.Sprintf("it waits behind dead letter #%d", w.Letter)
	case permanent:
		why = "its failure is permanent"
	}
	e.logger("event kept as a dead letter, the consumer goes on: replay it once the cause is mended",
		"consumer", name, "position", ev.Position, "event", ev.Type, "why", why,
		"attempts", f.attempts, "letter", id, "holds", fmt.Sprint(f.holds), "error", cause)
	return true, nil
}

// wait records that the consumer named name's event at position waits behind
// an earlier reaction still being retried: tried again after growing gaps,
// with no retry time of its own and no attempts counted, until that one
// applies (then this one goes) or is kept as a dead letter (then this one is
// kept behind it at its next try). It reports whether it waits.
func (e *Engine) wait(c Consumer, name string, position int64, cause error) bool {
	var w *WaitingError
	if e.DeadLetters == nil || !setsAside(c) || !errors.As(cause, &w) || w.Permanent() {
		return false
	}
	now := e.now()
	e.failMu.Lock()
	defer e.failMu.Unlock()
	f, ok := e.failing[name]
	if !ok || f.position != position {
		f = failure{position: position, first: now}
	}
	f.waiting = true
	f.waits++
	f.next = now.Add(retryGap(f.waits))
	f.holds = holdsOf(cause)
	if e.failing == nil {
		e.failing = map[string]failure{}
	}
	e.failing[name] = f
	return true
}

// Redeliver hands ev, kept as a dead letter, to the consumer named name
// again: how a person replays it once its cause is mended (the dead-letter
// retry of the CLI, the admin API and the dashboard). Only a consumer that
// sets aside is replayed. nil means the event was applied this time (for a
// reactor: dispatched, already applied, or refused by its target); an error
// means it still fails, and the letter stays. The consumer's position does
// not move.
func (e *Engine) Redeliver(ctx context.Context, name string, ev events.Event) error {
	e.mu.RLock()
	var c Consumer
	for _, x := range e.consumers {
		if x.Name() == name {
			c = x
		}
	}
	e.mu.RUnlock()
	if c == nil {
		return fmt.Errorf("%w: %s (replay a reactor's dead letter from the running server: the dashboard or the admin API)", ErrNoConsumer, name)
	}
	if !setsAside(c) {
		return fmt.Errorf("%w: %s, so it has no dead letters to replay", ErrNotSetAside, name)
	}
	return deliver(context.WithValue(e.withDelivery(ctx, name), redeliveryKey{}, true), c, ev)
}

type redeliveryKey struct{}

// Redelivering reports whether ctx is a person's replay of a dead letter
// (Redeliver), not the engine's own delivery. A consumer that keeps its own
// failures as dead letters returns the error instead while replaying, so the
// replay's caller keeps the one letter and counts the attempt, rather than a
// second letter being written and the first marked resolved.
func Redelivering(ctx context.Context) bool {
	v, _ := ctx.Value(redeliveryKey{}).(bool)
	return v
}

// NewEngine creates an Engine that both polls store and checkpoints
// against it — the ordinary single-node/master shape. logger may be nil
// (defaults to no-op).
func NewEngine(store *events.Store, logger func(string, ...any)) *Engine {
	return NewEngineWithCheckpoints(store, store, logger)
}

// NewEngineWithCheckpoints creates an Engine that polls source but saves
// checkpoints to a separate checkpoints store. Use this on a
// single-writer/multi-reader secondary: source is a Store opened with
// events.OpenReadOnly against the replicated events.db, and checkpoints is
// a normal, locally writable *events.Store (or anything else satisfying
// CheckpointStore) the secondary owns outright. logger may be nil (defaults
// to no-op).
func NewEngineWithCheckpoints(source PollSource, checkpoints CheckpointStore, logger func(string, ...any)) *Engine {
	if logger == nil {
		logger = func(string, ...any) {}
	}
	return &Engine{
		source:       source,
		checkpoints:  checkpoints,
		nudge:        make(chan struct{}, 1),
		tick:         time.Second,
		logger:       logger,
		LagThreshold: DefaultLagThreshold,
		progress:     map[string]progress{},
		now:          time.Now,
	}
}

// Register adds a consumer. Consumers run in registration order within a
// pass, but that order is WHEN, not a guarantee about what each has seen:
// every consumer reads to the head as it is when its turn comes, so one
// registered later can be ahead of one registered earlier (a commit lands
// in between). Never decide from another consumer's output on the strength
// of the order; a projection reads only its own tables.
func (e *Engine) Register(c Consumer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.consumers = append(e.consumers, c)
}

// Unregister drops the consumer with name (no-op if absent). The durable
// checkpoint is kept, so re-registering later resumes where it left off.
func (e *Engine) Unregister(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, c := range e.consumers {
		if c.Name() == name {
			e.consumers = append(e.consumers[:i], e.consumers[i+1:]...)
			break
		}
	}
	e.progressMu.Lock()
	delete(e.progress, name)
	e.progressMu.Unlock()
	e.clearFailure(name)
}

// Status returns every registered consumer's state and lag
// (health/telemetry contract sections 4.4 and 4.5), sorted by name. It is
// read from what the passes last recorded, so it never touches the store: the
// lag in seconds is measured now, against the oldest event each consumer has
// not yet applied. A consumer that has not run a pass yet is Behind with
// unknown lag.
func (e *Engine) Status() []Status {
	e.mu.RLock()
	consumers := append([]Consumer(nil), e.consumers...)
	e.mu.RUnlock()

	now := e.now()
	e.progressMu.Lock()
	defer e.progressMu.Unlock()
	out := make([]Status, 0, len(consumers))
	for _, c := range consumers {
		s := Status{Name: c.Name(), ReadModel: IsReadModel(c), State: Behind}
		if p, ok := e.progress[c.Name()]; ok {
			checkpoint, lag := p.checkpoint, 0.0
			if !p.pendingSince.IsZero() {
				lag = max(0, now.Sub(p.pendingSince).Seconds())
			}
			s.Checkpoint, s.LagSeconds = &checkpoint, &lag
			if p.head != nil {
				behind := max(0, *p.head-p.checkpoint)
				s.LagPositions = &behind
			}
			switch {
			case p.blocked:
				s.State = Blocked
			case lag <= e.LagThreshold.Seconds():
				s.State = Current
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (e *Engine) record(name string, p progress) {
	e.progressMu.Lock()
	before, had := e.progress[name]
	e.progress[name] = p
	e.progressMu.Unlock()
	if !had || before.checkpoint != p.checkpoint || before.blocked != p.blocked || headOf(before) != headOf(p) {
		e.tellWatchers()
	}
}

func headOf(p progress) int64 {
	if p.head == nil {
		return -1
	}
	return *p.head
}

// WatchProgress returns a channel told when any consumer's progress changes (its checkpoint, the log's head it
// last saw, or whether it is blocked), and a function that stops it. Notices coalesce: a watcher already holding
// one gets no second, so it reads the state once more for any number of changes (v0.37.0; the dashboard's live
// panels follow it instead of reading every 2 seconds, venture-overview hub QUESTIONS CZ item 4).
func (e *Engine) WatchProgress() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	e.watchMu.Lock()
	if e.watchers == nil {
		e.watchers = map[chan struct{}]struct{}{}
	}
	e.watchers[ch] = struct{}{}
	e.watchMu.Unlock()
	return ch, func() {
		e.watchMu.Lock()
		delete(e.watchers, ch)
		e.watchMu.Unlock()
	}
}

func (e *Engine) tellWatchers() {
	e.watchMu.Lock()
	defer e.watchMu.Unlock()
	for ch := range e.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (e *Engine) recorded(name string) (progress, bool) {
	e.progressMu.Lock()
	defer e.progressMu.Unlock()
	p, ok := e.progress[name]
	return p, ok
}

// createdAt is when ev was committed. A timestamp that does not parse counts
// from now, so its lag still grows while it waits.
func (e *Engine) createdAt(ev events.Event) time.Time {
	// the store writes "2006-01-02 15:04:05.000Z"; imported events may carry
	// RFC 3339
	for _, layout := range []string{"2006-01-02 15:04:05Z07:00", time.RFC3339Nano} {
		if t, err := time.Parse(layout, ev.Created); err == nil {
			return t
		}
	}
	return e.now()
}

// Names returns the registered consumer names, sorted (a snapshot).
func (e *Engine) Names() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.consumers))
	for _, c := range e.consumers {
		out = append(out, c.Name())
	}
	sort.Strings(out)
	return out
}

// Checkpoint returns the named consumer's durable position from THIS
// engine's checkpoint store — the one it actually advances. On a secondary
// that is the local checkpoints store, not the replicated source, whose
// checkpoint table holds the master's progress (see
// NewEngineWithCheckpoints). 0 for a consumer that has never run.
func (e *Engine) Checkpoint(ctx context.Context, name string) (int64, error) {
	e.mu.RLock()
	store := e.checkpoints
	for _, c := range e.consumers {
		if c.Name() == name {
			store = e.checkpointsFor(c)
			break
		}
	}
	e.mu.RUnlock()
	return e.position(ctx, store, name)
}

// Head is the newest committed position of the engine's source: where a
// consumer that has never run and must not replay history starts (see
// extcaller). A source that cannot report it (no HeadSource) is an error.
func (e *Engine) Head(ctx context.Context) (int64, error) {
	hs, ok := e.source.(HeadSource)
	if !ok {
		return 0, errors.New("consumers: the engine's source does not report its head (no HeadSource)")
	}
	return hs.MaxPosition(ctx)
}

// position reads name's position from store, or from the engine's own
// store when store has none yet (ErrNoCheckpoint).
func (e *Engine) position(ctx context.Context, store CheckpointStore, name string) (int64, error) {
	pos, err := store.Checkpoint(ctx, name)
	if errors.Is(err, ErrNoCheckpoint) && store != e.checkpoints {
		return e.checkpoints.Checkpoint(ctx, name)
	}
	return pos, err
}

// checkpointsFor is the store c's position lives in: its own (see
// OwnCheckpoints) or the engine's.
func (e *Engine) checkpointsFor(c Consumer) CheckpointStore {
	if o, ok := c.(OwnCheckpoints); ok {
		if s := o.Checkpoints(); s != nil {
			return s
		}
	}
	return e.checkpoints
}

// Start runs the catch-up loop in the background until ctx is done:
// immediately on every committed event (in-process nudge) and on a slow
// ticker fallback (covers restarts and missed nudges). Run is the blocking
// form, for a caller that needs to wait for the loop to exit.
func (e *Engine) Start(ctx context.Context) {
	e.subscribe()
	go e.loop(ctx)
}

// Run is Start, blocking until the loop has exited. Cancelling ctx is a
// stop request, not an abort: the delivery in flight finishes and is
// checkpointed, no further event is started, and Run returns — the shape a
// shutdown hook waits on.
func (e *Engine) Run(ctx context.Context) {
	e.subscribe()
	e.loop(ctx)
}

// Nudge wakes the engine for a pass now rather than at its next tick: for a
// writer in another process (a secondary's LiteFS watcher), where the
// store's own in-process notice never fires.
func (e *Engine) Nudge() {
	select {
	case e.nudge <- struct{}{}:
	default:
	}
}

func (e *Engine) subscribe() {
	e.source.Subscribe(func(events.Event) {
		select {
		case e.nudge <- struct{}{}:
		default:
		}
	})
}

func (e *Engine) loop(stop context.Context) {
	// deliveries run on a context the stop does not cancel, so a stop never
	// cuts an Apply/SaveCheckpoint pair in half; runOnce checks stop
	// between events instead
	work := context.WithoutCancel(stop)
	ticker := time.NewTicker(e.tick)
	defer ticker.Stop()
	for {
		if stop.Err() != nil {
			return
		}
		if err := e.runOnce(work, stop); err != nil {
			e.logger("consumer run error", "error", err)
		}
		select {
		case <-stop.Done():
			return
		case <-e.nudge:
		case <-ticker.C:
		}
	}
}

// RunOnce applies every pending event to every consumer until caught up.
// A failing consumer stops at the failing event and retries next pass; one
// that sets aside (SetsAside, with DeadLetters set) retries it after growing
// gaps, skipped by the passes in between, and keeps it as a dead letter once
// RetryFor has passed or its failure is permanent, then goes on;
// other consumers are unaffected — their turn in this same pass, and every
// future pass, is unaffected by an earlier consumer's failure. The consumer
// set is snapshotted first, so reload-driven swaps apply cleanly to the next
// pass. Returns an aggregated error (via errors.Join) covering every
// consumer that failed this pass, or nil if all succeeded.
func (e *Engine) RunOnce(ctx context.Context) error {
	return e.runOnce(ctx, ctx)
}

// runOnce is RunOnce with the stop signal separated from the work context:
// once stop is done, no further event is started (the one in flight has
// already finished, checkpoint included).
func (e *Engine) runOnce(ctx, stop context.Context) error {
	e.mu.RLock()
	consumers := append([]Consumer(nil), e.consumers...)
	e.mu.RUnlock()
	e.takeRebuilds(ctx, consumers)
	// read once per pass, for each consumer's lag in positions; a failure
	// here is the store being unreachable, which every consumer is about to
	// report as blocked anyway
	var head *int64
	if hs, ok := e.source.(HeadSource); ok {
		if h, err := hs.MaxPosition(ctx); err == nil {
			head = &h
		}
	}
	var errs []error
	for _, c := range consumers {
		if stop.Err() != nil {
			break
		}
		if err := e.runOnceFor(ctx, stop, c, head); err != nil {
			errs = append(errs, fmt.Errorf("consumer %s: %w", c.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// runOnceFor applies every pending event to a single consumer until caught
// up, or until the consumer's own checkpoint/poll/apply fails, recording its
// progress for Status as it goes.
func (e *Engine) runOnceFor(ctx, stop context.Context, c Consumer, head *int64) error {
	name := c.Name()
	if e.waiting(name) {
		// waiting out the gap before its failing event's next try: skipped
		// this pass, still blocked (growing gaps, never a sleep)
		return nil
	}
	before, _ := e.recorded(name)
	// a blocked consumer stays blocked while it retries, until an event applies
	blocked, pendingSince := before.blocked, before.pendingSince
	var pos int64
	fail := func(err error) error {
		if pendingSince.IsZero() {
			pendingSince = e.now()
		}
		e.record(name, progress{checkpoint: pos, head: head, pendingSince: pendingSince, blocked: true})
		return err
	}
	checkpoints := e.checkpointsFor(c)
	pos, err := e.position(ctx, checkpoints, name)
	if err != nil {
		return fail(err)
	}
	_, commits := c.(Committer)
	// A consumer that is neither a committer nor an effect saves its position once per batch rather than once per
	// event: it is idempotent by contract (Consumer.Apply), so a crash replays at most one batch into it, harmlessly.
	// On a store that syncs every commit (events.db: WAL, synchronous FULL) a save per event costs a disk sync per
	// event per consumer; on n2's disk, 46 ms each, a burst of 150 sign-ups left personal data's read models about
	// 40 s behind (hub NEEDS, 2026-11-19). An effect acts on the world, so it keeps a save per event: a replay would act
	// again. Whatever stops the batch early (a failing event, a stop) saves the position reached first.
	perBatch := !commits && !IsEffect(c)
	saved := pos
	flush := func() error {
		if !perBatch || pos == saved {
			return nil
		}
		if err := checkpoints.SaveCheckpoint(ctx, name, pos); err != nil {
			return err
		}
		saved = pos
		return nil
	}
	for {
		batch, err := e.source.Poll(ctx, pos, 100)
		if err != nil {
			return fail(err)
		}
		if len(batch) == 0 {
			break
		}
		for _, ev := range batch {
			// the event about to be applied is the oldest one not yet applied
			pendingSince = e.createdAt(ev)
			e.record(name, progress{checkpoint: pos, head: head, pendingSince: pendingSince, blocked: blocked})
			dctx := ctx
			if setsAside(c) {
				dctx = e.withDelivery(ctx, name)
			}
			if err := deliver(dctx, c, ev); err != nil {
				e.logger("consumer apply error",
					"consumer", name, "position", ev.Position, "error", err)
				if e.wait(c, name, ev.Position, err) {
					// waits behind an earlier reaction still being retried
					if ferr := flush(); ferr != nil {
						return fail(errors.Join(err, ferr))
					}
					return fail(err)
				}
				aside, aerr := e.setAside(ctx, c, name, ev, err)
				if !aside {
					if aerr != nil {
						err = errors.Join(err, aerr)
					}
					// keep what was applied before the failing event, so the retry starts at it
					if ferr := flush(); ferr != nil {
						return fail(errors.Join(err, ferr))
					}
					return fail(err)
				}
				// kept as a dead letter: the position moves past it below, as for an applied event
			} else if setsAside(c) {
				e.clearFailure(name)
			}
			// a committer recorded its position with the event's effects
			if !commits && !perBatch {
				if err := checkpoints.SaveCheckpoint(ctx, name, ev.Position); err != nil {
					return fail(err)
				}
			}
			pos = ev.Position
			blocked = false
			if stop.Err() != nil {
				if err := flush(); err != nil {
					return fail(err)
				}
				return nil
			}
		}
		if err := flush(); err != nil {
			return fail(err)
		}
	}
	e.record(name, progress{checkpoint: pos, head: head})
	return nil
}
