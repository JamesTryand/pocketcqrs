// Package extcaller implements the external-service-caller: a
// consumers.Consumer that matches committed events against configured
// rules, makes a call to the outside for each (one web request through a
// bounded outbound.Client, or anything a Go function does), and dispatches
// the answer as a follow-up command through a pocketcqrs gateway, or, inside
// the deployment's own process, straight to its deciders (InProcess) — never appends a raw event, so the target deployment's decider
// keeps authority to accept or reject the result.
//
// This is a plain consumers.Consumer, not a reactors.Reactor: Reactor.React
// is a pure, synchronous, no-I/O function, and this component's whole job is
// an I/O call reactors.Reactor has no way to make.
//
// Apply only records the work, in an outbox (package outbox): the
// checkpoint advances at once, and one slow or failing integration never
// holds up the log. The outbox Worker (Consumer.Worker) does the work when
// it is due: build the request, call out, turn the response into follow-up
// commands (kept in the entry, so a later retry doesn't call out again),
// and dispatch them. A failed call, or a follow-up the gateway answers with
// a conflict (re-decided on the next try, as batching re-decides), timeout
// or maintenance, is due again after the backoff: a due time, never a pause.
// A permanent failure, or the attempts spent, dead-letters. A dead letter is
// a manual operator action from then on — see the README's "Dead letters"
// section for exactly what's available (list/dismiss reuse the pocketcqrs
// CLI against this component's local store; retry does not, since that CLI
// command re-delivers through the JS function runtime, a different tier).
//
// Where a rule starts. A rule calls out only for events after its start,
// recorded in the outbox file the first time New sees the rule: the log's
// head for a consumer that has never run (so a new caller never replays
// history into outside calls: an old charge taken again, an old refund made
// again), the consumer's own checkpoint for one that has (so an upgrade
// still makes every call it had not made yet, and a rule added beside
// running ones starts where they are). A rule that means to act on history
// says Backfill, on a consumer of its own that has never run. The start
// never moves once recorded.
//
// Saved before it is sent. Once the call is answered, or given up, the
// entry's new state (called, its follow-ups) is saved in the outbox before
// any follow-up is dispatched, so a kill in between never makes the call
// again or tells the owner both that it was done and that it was not. A kill
// between the outside call and that save does make the call again: a rule
// whose call must not happen twice sends the outside system an idempotency
// key derived from the event's id.
//
// When it cannot be done. A rule with GiveUp turns a call that will not be
// made (the tries spent, the host not allowed, the request unbuildable) into
// commands for its owner, so the owner's decider records that it was not
// done instead of waiting on a dead letter. The dead letter is written as
// well, for the operator. A rule's HandleResponse returning a RetryableError
// (a 5xx, say) has the call made again after the backoff; a 5xx may mean the
// call was done, so such a rule sends an idempotency key derived from the
// event's id.
//
// A call that is not one web request. A rule sets Call instead of
// BuildRequest and HandleResponse: a function from the event to its follow-up
// commands, for a program to run, a protocol other than HTTP, or several
// requests that make one call. It differs from the web form in this:
//   - every error is worth another try, except one marked with Permanent,
//     which gives up at once;
//   - a call cut off because the program is stopping is not a try;
//   - with a GiveUp, the owner is told and no dead letter is written;
//   - its follow-ups are dispatched until they arrive or are refused: a
//     deployment that cannot take them now never loses an answer.
package extcaller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/outbound"
	"github.com/jamestryand/pocketcqrs/outbox"

	"github.com/jamestryand/pocketcqrs/internal/gatewayclient"
)

// Command is one follow-up command to dispatch to a pocketcqrs gateway —
// the shape Gateway.Dispatch receives. Deliberately its own type, not
// gatewayclient.Command: gatewayclient stays under internal/, unreachable
// from outside this module, so an external consumer implementing Gateway
// needs a Command it can actually construct.
type Command struct {
	Aggregate string
	ID        string
	Name      string
	Payload   json.RawMessage

	// IdempotencyKeyParts, hashed together, derive the dispatch's
	// idempotency key deterministically — see gatewayclient.Command's own
	// doc comment for the full reasoning; the contract is identical here.
	IdempotencyKeyParts []string

	// CausationID and CorrelationID identify this follow-up's place in a
	// reaction chain, mirroring reactors.Dispatch's own metadata (see
	// pocketcqrs's reactors.go) — the gateway only honors them for a caller
	// its ExternalCallerCollection recognizes. Consumer.Apply always sets
	// both.
	CausationID   string
	CorrelationID string
	// Provenance is the causing event's own, "" when it has none (see
	// reactors.Dispatch). InProcess carries it on; the HTTP gateway does not.
	Provenance string
}

// RetryableError marks a failure worth trying again. From a Gateway: a
// conflict (the gateway re-decides against the stream as it then is),
// maintenance, a timeout or the deployment unreachable; any other dispatch
// error (a domain rejection) dead-letters, and a Gateway of your own wraps its
// own the same way. From a Rule's HandleResponse: the outside system could not
// do it now (a 5xx, a 429), so the call is made again after the backoff.
type RetryableError struct{ Err error }

func (e *RetryableError) Error() string { return e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

// PermanentError marks a Rule.Call's failure that no other try can change.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent marks err so that the call is given up at once.
func Permanent(err error) error { return &PermanentError{Err: err} }

// Gateway dispatches one follow-up command to a pocketcqrs deployment.
// Satisfied by the value NewGatewayClient returns (which wraps the real
// HTTP client this repo keeps under internal/gatewayclient); an external
// module consuming this package supplies its own implementation instead,
// which is why this is an interface rather than a concrete type: the real
// client lives under internal/, which an external module cannot import.
type Gateway interface {
	Dispatch(ctx context.Context, cmd Command) error
}

// FollowUp is one command a Rule's HandleResponse wants dispatched. The
// consumer derives its own deterministic Idempotency-Key from the source
// event and this follow-up's position in the slice HandleResponse returned,
// so rule authors never invent one themselves — the same reasoning
// reactors.reactionCommandID documents: it must be DERIVED, not authored, or
// a redelivery of the same source event stops looking like a redelivery.
type FollowUp struct {
	Aggregate string
	ID        string
	Name      string
	Payload   json.RawMessage
}

// Rule maps one event type to a call to the outside, and that call's answer to
// zero or more follow-up commands: BuildRequest and HandleResponse for one web
// request, or Call for anything else.
//
// Deliberately plain Go functions, not a declarative mapping DSL (URL
// templates, field-path response extraction, etc.): no real third-party
// integration exists yet to design such a thing against, and a config format invented against zero real callers is
// the wrong kind of abstraction to build speculatively. A Rule is assembled
// in Go by whoever wires up main.go for a given deployment.
type Rule struct {
	// EventType is matched against events.Event.Type exactly.
	EventType string
	// BuildRequest turns the causing event into the outbound call to make.
	BuildRequest func(ev events.Event) (outbound.Request, error)
	// HandleResponse turns a successful outbound.Response into zero or more
	// follow-up commands. A RetryableError has the call made again after the
	// backoff (until the attempts are spent, then GiveUp); any other error is
	// a permanent failure for this event (dead-lettered).
	HandleResponse func(ev events.Event, resp *outbound.Response) ([]FollowUp, error)
	// Call, instead of BuildRequest and HandleResponse, makes the call itself
	// and gives its answer's follow-ups (see the package comment). It must stop
	// when ctx ends, and sets its own time limit: nothing here bounds it, and
	// one consumer makes one call at a time.
	Call func(ctx context.Context, ev events.Event) ([]FollowUp, error)
	// GiveUp, optional, turns a call that will not be made into commands for
	// the rule's owner (dispatched like any follow-up, after the dead letter
	// is written). Nil: only the dead letter. It is not asked when the call
	// was answered and the answer handled, nor when a follow-up was refused.
	GiveUp func(ev events.Event, why GiveUpReason) ([]FollowUp, error)
	// Backfill has a rule first seen by a consumer that has never run start
	// at the log's beginning, so it calls out for every past event it
	// matches. New refuses it on a consumer that has already run (the engine
	// never goes back below a checkpoint), and on a rule that has a start
	// already (it never moves): give such a rule its own Name.
	// Without it, a rule starts after the events already in the log (see
	// the package comment, "Where a rule starts").
	Backfill bool
}

// GiveUpReason says why a call will not be made.
type GiveUpReason struct {
	// Phase is where it stopped: "building the request", "calling out" or
	// "handling the response".
	Phase string
	// Cause is the last error.
	Cause error
	// Attempts is how many calls were tried (0 when none was made).
	Attempts int
	// Unknown is true when a call reached, or may have reached, the outside
	// system (a timeout, a broken connection, a 5xx answer): whether it was
	// done is not known. False when no call left this process.
	Unknown bool
}

// RetryPolicy bounds how many times the worker tries one event's call (and,
// separately, its follow-ups' dispatch) before dead-lettering. Deliberately
// just a fixed attempt count and a fixed backoff, not a per-target policy —
// see Rule's doc comment for why a fuller shape isn't built yet.
type RetryPolicy struct {
	// MaxAttempts is the number of tries before giving up. Must be at least
	// 1; 1 means no retry.
	MaxAttempts int
	// Backoff is how long after a failed try the next one is due.
	Backoff time.Duration
}

// Config configures one Consumer.
type Config struct {
	// Name identifies this consumer instance: its durable checkpoint key is
	// "extcall:<Name>" and its dead letters are recorded under the same
	// string, matching the "<tier>:<name>" naming convention the other
	// consumer tiers use (e.g. "fn:<name>", "reactor:<name>").
	Name string
	// Rules are matched by event type; at most one Rule may claim a given
	// EventType.
	Rules []Rule
	// Outbound makes the web requests; not needed when every rule has a Call.
	// Must already be configured with
	// this deployment's global host allow-list — extcaller does not modify
	// or bypass it.
	Outbound *outbound.Client
	// Gateway dispatches follow-up commands. Build one with
	// NewGatewayClient against a real pocketcqrs deployment, or supply your
	// own implementation.
	Gateway Gateway
	// DeadLetters records permanent per-event failures. Point this at a
	// locally-writable *events.Store this component owns outright — never
	// the upstream deployment's own events.db (see internal/localstore).
	DeadLetters *events.Store
	// Outbox holds the work Apply records until the worker has done it: its
	// own SQLite file, this component's own. Each rule's start is kept there.
	Outbox *outbox.Store
	// Engine is the engine this consumer is registered with. Where its log
	// ends (Engine.Head) and where this consumer is (Engine.Checkpoint, from
	// the store the engine saves to) decide where a rule first seen starts.
	// Required: build the consumer with it, then Register the consumer on
	// it. (Before v0.38.0 a store was passed, and any store was taken: one
	// the engine did not save to read 0, looked never run, and skipped a
	// backlog.)
	Engine *consumers.Engine
	// Now is the clock (time.Now when nil).
	Now func() time.Time
	// Retry bounds the outbound call attempts. Zero value means exactly one
	// attempt (no retry).
	Retry RetryPolicy
	// Logger receives operational log lines; nil is a valid no-op.
	Logger func(msg string, args ...any)
}

// Consumer is a consumers.Consumer implementing the external-service-caller.
type Consumer struct {
	cfg    Config
	rules  map[string]Rule
	starts map[string]int64
}

// New builds a Consumer from cfg.
func New(cfg Config) (*Consumer, error) {
	if cfg.Name == "" {
		return nil, fmt.Errorf("extcaller: Config.Name must not be empty")
	}
	if cfg.Gateway == nil {
		return nil, fmt.Errorf("extcaller: Config.Gateway must not be nil")
	}
	if cfg.DeadLetters == nil {
		return nil, fmt.Errorf("extcaller: Config.DeadLetters must not be nil")
	}
	if cfg.Outbox == nil {
		return nil, fmt.Errorf("extcaller: Config.Outbox must not be nil")
	}
	if cfg.Engine == nil {
		return nil, fmt.Errorf("extcaller: Config.Engine must be set (the engine this consumer is registered with: where the log ends and where this consumer is, so a new rule never replays history)")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Retry.MaxAttempts <= 0 {
		cfg.Retry.MaxAttempts = 1
	}
	if cfg.Logger == nil {
		cfg.Logger = func(string, ...any) {}
	}

	rules := make(map[string]Rule, len(cfg.Rules))
	for _, r := range cfg.Rules {
		if r.EventType == "" {
			return nil, fmt.Errorf("extcaller: a Rule has an empty EventType")
		}
		if _, dup := rules[r.EventType]; dup {
			return nil, fmt.Errorf("extcaller: more than one Rule claims event type %q", r.EventType)
		}
		web := r.BuildRequest != nil && r.HandleResponse != nil
		if r.Call != nil && (r.BuildRequest != nil || r.HandleResponse != nil) || r.Call == nil && !web {
			return nil, fmt.Errorf("extcaller: Rule for %q must set BuildRequest and HandleResponse, or Call alone", r.EventType)
		}
		if web && cfg.Outbound == nil {
			return nil, fmt.Errorf("extcaller: Config.Outbound must not be nil: the rule for %q makes a web request", r.EventType)
		}
		rules[r.EventType] = r
	}

	c := &Consumer{cfg: cfg, rules: rules}
	if err := c.recordStarts(context.Background()); err != nil {
		return nil, err
	}
	return c, nil
}

// recordStarts reads each rule's start, recording it the first time a rule is
// seen (see the package comment, "Where a rule starts").
func (c *Consumer) recordStarts(ctx context.Context) error {
	known, err := c.cfg.Outbox.Starts(ctx, c.Name())
	if err != nil {
		return err
	}
	c.starts = make(map[string]int64, len(c.rules))
	fresh := map[string]int64{}
	var from *int64
	for evType, r := range c.rules {
		if pos, ok := known[evType]; ok {
			if r.Backfill && pos > 0 { // a start never moves, so what came before it would never be called
				return fmt.Errorf("extcaller %s: the rule for %q says Backfill, but it already starts after position %d, and a start never moves: "+
					"give the rule a consumer (Config.Name) of its own", c.cfg.Name, evType, pos)
			}
			c.starts[evType] = pos
			continue
		}
		if r.Backfill {
			ran, err := c.hasRun(ctx)
			if err != nil {
				return fmt.Errorf("extcaller %s: where the rule for %q starts: %w", c.cfg.Name, evType, err)
			}
			if ran { // the engine never goes back below a checkpoint: start 0 would call nothing
				return fmt.Errorf("extcaller %s: the rule for %q says Backfill, but this consumer has already run: "+
					"give the rule a consumer (Config.Name) of its own", c.cfg.Name, evType)
			}
			fresh[evType] = 0
			continue
		}
		if from == nil {
			pos, err := c.firstStart(ctx)
			if err != nil {
				return fmt.Errorf("extcaller %s: where the rule for %q starts: %w", c.cfg.Name, evType, err)
			}
			from = &pos
		}
		fresh[evType] = *from
	}
	if len(fresh) == 0 {
		return nil
	}
	if err := c.cfg.Outbox.RecordStarts(ctx, c.Name(), fresh); err != nil {
		return err
	}
	if known, err = c.cfg.Outbox.Starts(ctx, c.Name()); err != nil { // what stands, if another got there first
		return err
	}
	for evType := range fresh {
		c.starts[evType] = known[evType]
		c.cfg.Logger("rule starts", "consumer", c.Name(), "event", evType, "after", known[evType])
	}
	return nil
}

// firstStart is where a rule first seen starts: this consumer's checkpoint if
// it has run, else the log's head.
func (c *Consumer) firstStart(ctx context.Context) (int64, error) {
	pos, err := c.checkpoint(ctx)
	if err != nil {
		return 0, err
	}
	if pos > 0 {
		return pos, nil
	}
	return c.cfg.Engine.Head(ctx)
}

// hasRun reports whether this consumer has a checkpoint past the start.
func (c *Consumer) hasRun(ctx context.Context) (bool, error) {
	pos, err := c.checkpoint(ctx)
	return pos > 0, err
}

func (c *Consumer) checkpoint(ctx context.Context) (int64, error) {
	pos, err := c.cfg.Engine.Checkpoint(ctx, c.Name())
	if errors.Is(err, consumers.ErrNoCheckpoint) {
		return 0, nil
	}
	return pos, err
}

// Name implements consumers.Consumer: the durable checkpoint key.
func (c *Consumer) Name() string { return "extcall:" + c.cfg.Name }

// IsEffect implements consumers.Effect: the external caller calls out, so
// it makes no call for an imported event, which already happened elsewhere.
func (c *Consumer) IsEffect() bool { return true }

// Apply implements consumers.Consumer: it records the event's work in the
// outbox, once per event (a redelivery is the same entry), for the worker.
// It fails only when the work can't be recorded, so the checkpoint never
// passes work nobody will do.
func (c *Consumer) Apply(ctx context.Context, ev events.Event) error {
	if _, ok := c.rules[ev.Type]; !ok {
		return nil
	}
	if ev.Position <= c.starts[ev.Type] {
		return nil // before the rule's start: history, not a call to make
	}
	payload, err := json.Marshal(work{Event: ev})
	if err != nil {
		return err
	}
	return c.cfg.Outbox.Enqueue(ctx, c.Name()+"|"+ev.ID, c.Name(), payload, c.cfg.Now())
}

// work is an outbox entry's state: the event, and once the call has been
// made, its follow-ups and how far their dispatch has got.
type work struct {
	Event     events.Event `json:"event"`
	Called    bool         `json:"called,omitempty"`
	FollowUps []FollowUp   `json:"followUps,omitempty"`
	// Next is the first follow-up not yet dispatched.
	Next int `json:"next,omitempty"`
	// Tries counts this phase's tries (the call, then the dispatch).
	Tries int `json:"tries,omitempty"`
	// GaveUp: FollowUps are the rule's GiveUp commands, not its answer's.
	GaveUp bool `json:"gaveUp,omitempty"`
}

// Worker is the outbox worker that does this consumer's work; run it
// (Worker.Run) beside the engine.
func (c *Consumer) Worker() *outbox.Worker {
	return &outbox.Worker{Store: c.cfg.Outbox, Handlers: map[string]outbox.Handler{c.Name(): c.Handle},
		Now: c.cfg.Now, Logger: c.cfg.Logger}
}

// Handle does one entry's work (an outbox.Handler).
func (c *Consumer) Handle(ctx context.Context, e outbox.Entry) outbox.Outcome {
	var w work
	if err := json.Unmarshal(e.Payload, &w); err != nil {
		c.cfg.Logger("outbox entry unreadable, dropped", "consumer", c.Name(), "id", e.ID, "error", err)
		return outbox.Outcome{Done: true}
	}
	ev := w.Event
	rule, ok := c.rules[ev.Type]
	if !ok {
		c.deadLetter(ctx, ev, fmt.Errorf("no rule for %s any more", ev.Type))
		return outbox.Outcome{Done: true}
	}
	again := func() outbox.Outcome {
		payload, _ := json.Marshal(w)
		return outbox.Outcome{RetryAt: c.cfg.Now().Add(c.cfg.Retry.Backoff), Payload: payload}
	}
	// giveUp dead-letters the event, then, when the rule has a GiveUp, goes on
	// to dispatch its commands as the entry's follow-ups.
	giveUp := func(why GiveUpReason) (outbox.Outcome, bool) {
		if rule.Call == nil || rule.GiveUp == nil {
			c.deadLetter(ctx, ev, fmt.Errorf("%s after %d attempt(s): %w", why.Phase, why.Attempts, why.Cause))
		} else {
			c.cfg.Logger("call given up", "consumer", c.Name(), "event", ev.ID, "attempts", why.Attempts, "error", why.Cause)
		}
		if rule.GiveUp == nil {
			return outbox.Outcome{Done: true}, false
		}
		follow, err := rule.GiveUp(ev, why)
		if err != nil {
			c.cfg.Logger("give-up not built", "consumer", c.Name(), "event", ev.ID, "error", err)
			if rule.Call != nil {
				c.deadLetter(ctx, ev, fmt.Errorf("give-up not built: %w (the call: %w)", err, why.Cause))
			}
			return outbox.Outcome{Done: true}, false
		}
		w.Called, w.GaveUp, w.FollowUps, w.Next, w.Tries = true, true, follow, 0, 0
		return outbox.Outcome{}, true
	}
	retry := func(cause error, phase string) outbox.Outcome {
		w.Tries++
		if rule.Call == nil && w.Tries >= c.cfg.Retry.MaxAttempts {
			c.deadLetter(ctx, ev, fmt.Errorf("%s after %d attempt(s): %w", phase, w.Tries, cause))
			return outbox.Outcome{Done: true}
		}
		out := again()
		out.Err = cause
		return out
	}

	if !w.Called {
		callFailed := func(cause error, phase string, unknown bool) (outbox.Outcome, bool) {
			w.Tries++
			if w.Tries < c.cfg.Retry.MaxAttempts {
				out := again()
				out.Err = cause
				return out, false
			}
			return giveUp(GiveUpReason{Phase: phase, Cause: cause, Attempts: w.Tries, Unknown: unknown})
		}
		if rule.Call != nil {
			follow, err := rule.Call(ctx, ev)
			var never *PermanentError
			switch {
			case err == nil:
				w.FollowUps, w.Called, w.Tries = follow, true, 0
			case ctx.Err() != nil:
				return again() // the program is stopping: not a try
			case errors.As(err, &never):
				if out, goOn := giveUp(GiveUpReason{Phase: "calling out", Cause: err, Attempts: w.Tries + 1}); !goOn {
					return out
				}
			default:
				if out, goOn := callFailed(err, "calling out", true); !goOn {
					return out
				}
			}
		} else if req, err := rule.BuildRequest(ev); err != nil {
			if out, goOn := giveUp(GiveUpReason{Phase: "building the request", Cause: err}); !goOn {
				return out
			}
		} else if resp, err := c.cfg.Outbound.Do(ctx, req); err != nil {
			if errors.Is(err, outbound.ErrHostNotAllowed) {
				if out, goOn := giveUp(GiveUpReason{Phase: "calling out", Cause: err}); !goOn {
					return out
				}
			} else if out, goOn := callFailed(err, "calling out", true); !goOn {
				return out
			}
		} else if follow, err := rule.HandleResponse(ev, resp); err != nil {
			var later *RetryableError
			if !errors.As(err, &later) {
				c.deadLetter(ctx, ev, fmt.Errorf("handling response: %w", err))
				return outbox.Outcome{Done: true}
			}
			if out, goOn := callFailed(err, "handling the response", true); !goOn {
				return out
			}
		} else {
			w.FollowUps, w.Called, w.Tries = follow, true, 0
		}
		// saved before any follow-up goes: a kill from here on never calls out again
		payload, err := json.Marshal(w)
		if err == nil {
			err = c.cfg.Outbox.Reschedule(ctx, e.ID, payload, e.Attempts, e.Due, "")
		}
		if err != nil {
			c.cfg.Logger("outbox entry not saved before its follow-ups; tried again", "consumer", c.Name(), "id", e.ID, "error", err)
			return outbox.Outcome{RetryAt: c.cfg.Now().Add(c.cfg.Retry.Backoff), Payload: payload, Err: err}
		}
	}

	for i := w.Next; i < len(w.FollowUps); i++ {
		f := w.FollowUps[i]
		cmd := Command{
			Aggregate:           f.Aggregate,
			ID:                  f.ID,
			Name:                f.Name,
			Payload:             f.Payload,
			IdempotencyKeyParts: c.keyParts(ev, w.GaveUp, i),
			CausationID:         ev.ID,
			CorrelationID:       correlationID(ev),
			Provenance:          metaText(ev, "provenance"),
		}
		if err := c.cfg.Gateway.Dispatch(ctx, cmd); err != nil {
			where := fmt.Sprintf("dispatching follow-up %d/%d (%s %s/%s)", i+1, len(w.FollowUps), f.Name, f.Aggregate, f.ID)
			var again *RetryableError
			if errors.As(err, &again) {
				w.Next = i // the ones before it are dispatched; their keys make a resend harmless anyway
				return retry(err, where)
			}
			// A rejection dead-letters the SOURCE event rather than this
			// follow-up alone: partial application (an earlier follow-up in
			// this same slice already succeeded) is a real possibility the
			// operator needs visibility into, not something to paper over.
			c.deadLetter(ctx, ev, fmt.Errorf("%s: %w", where, err))
			return outbox.Outcome{Done: true}
		}
		c.cfg.Logger("follow-up dispatched",
			"consumer", c.Name(), "event", ev.ID, "command", f.Name, "target", f.Aggregate+"/"+f.ID)
	}
	return outbox.Outcome{Done: true}
}

// keyParts derive a follow-up's idempotency key: the consumer, the event and
// the follow-up's place, with a give-up's marked so it never shares a key with
// an answer's follow-up.
func (c *Consumer) keyParts(ev events.Event, gaveUp bool, i int) []string {
	if gaveUp {
		return []string{c.Name(), ev.ID, "give-up", strconv.Itoa(i)}
	}
	return []string{c.Name(), ev.ID, strconv.Itoa(i)}
}

// correlationID inherits the causing event's own correlationId metadata,
// defaulting to the event's own id if absent when it is itself the root of
// the chain. Mirrors pocketcqrs's reactors.go correlationID rule exactly;
// reimplemented here because that helper is unexported, and this is a
// separate Go module regardless.
func correlationID(ev events.Event) string {
	if corr := metaText(ev, "correlationId"); corr != "" {
		return corr
	}
	return ev.ID
}

// metaText is a text in the event's metadata, "" when there is none.
func metaText(ev events.Event, key string) string {
	var meta map[string]any
	_ = json.Unmarshal(ev.Metadata, &meta) // unreadable metadata says nothing
	s, _ := meta[key].(string)
	return s
}

// gatewayClientAdapter adapts *gatewayclient.Client to Gateway, translating
// between this package's public Command and gatewayclient's own (internal,
// unreachable from outside this module) Command/Result types.
type gatewayClientAdapter struct{ c *gatewayclient.Client }

// Dispatch implements Gateway.
func (a gatewayClientAdapter) Dispatch(ctx context.Context, cmd Command) error {
	_, err := a.c.Dispatch(ctx, gatewayclient.Command{
		Aggregate:           cmd.Aggregate,
		ID:                  cmd.ID,
		Name:                cmd.Name,
		Payload:             cmd.Payload,
		IdempotencyKeyParts: cmd.IdempotencyKeyParts,
		CausationID:         cmd.CausationID,
		CorrelationID:       cmd.CorrelationID,
	})
	if err == nil {
		return nil
	}
	var status *gatewayclient.ErrStatus
	if !errors.As(err, &status) {
		return &RetryableError{Err: err} // the deployment unreachable
	}
	switch status.Status {
	case http.StatusConflict, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return &RetryableError{Err: err}
	}
	return err
}

// NewGatewayClient builds a Gateway that dispatches over HTTP to one real
// pocketcqrs deployment's command gateway. baseURL is the deployment's root
// (e.g. "http://localhost:8090"); token is sent as "Authorization: Bearer
// <token>" on every request — minting it (a superuser token or a dedicated
// service-account record) is an operator decision, out of scope here.
func NewGatewayClient(baseURL, token string, timeout time.Duration) Gateway {
	return gatewayClientAdapter{c: gatewayclient.New(baseURL, token, timeout)}
}

// deadLetter records a permanent per-event failure.
func (c *Consumer) deadLetter(ctx context.Context, ev events.Event, cause error) {
	c.cfg.Logger("event delivery failed, dead-lettered",
		"consumer", c.Name(), "event", ev.ID, "position", ev.Position, "error", cause)
	if err := c.cfg.DeadLetters.AddDeadLetter(ctx, c.Name(), ev, cause); err != nil {
		c.cfg.Logger("failed to write dead letter", "consumer", c.Name(), "error", err)
	}
}
