package consumers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
)

// reactorRun is one of the consumers runReactions drives, with its own position.
type reactorRun struct {
	c           Consumer
	name        string
	checkpoints CheckpointStore
	pos         int64
}

// runReactions drives every consumer that sets aside through the log together:
// each event goes to each of them, in the order they were registered, before
// the next event goes to any. So the reactions bound for one stream run in the
// order of their events, whichever reactor makes them (the venture hub's
// QUESTIONS GO1 (b), 2026-12-22). Each keeps its own position and name: one
// behind the others (new, or upgraded from a release that ran them apart)
// catches up first, and none is handed an event it is already past.
//
// None stops on a failing event. It is written as a retry with the streams it
// holds, and the walk goes on; only later reactions to those streams wait
// (GP1 (b)). A retry that cannot be written stops them all, since going on
// would lose the reaction or its order.
func (e *Engine) runReactions(ctx, stop context.Context, reactors []Consumer, head *int64) error {
	runs := make([]*reactorRun, 0, len(reactors))
	for _, c := range reactors {
		r := &reactorRun{c: c, name: c.Name(), checkpoints: e.checkpointsFor(c)}
		pos, err := e.position(ctx, r.checkpoints, r.name)
		if err != nil {
			return e.stopReactions(reactors, head, fmt.Errorf("consumer %s: %w", r.name, err))
		}
		r.pos = pos
		runs = append(runs, r)
	}
	if err := e.retryReactions(ctx, stop, runs); err != nil {
		return e.stopReactions(reactors, head, err)
	}
	for stop.Err() == nil {
		from := runs[0].pos
		for _, r := range runs {
			from = min(from, r.pos)
		}
		batch, err := e.source.Poll(ctx, from, 100)
		if err != nil {
			return e.stopReactions(reactors, head, err)
		}
		if len(batch) == 0 {
			break
		}
		for _, ev := range batch {
			for _, r := range runs {
				if r.pos >= ev.Position {
					continue
				}
				e.record(r.name, progress{checkpoint: r.pos, head: head, pendingSince: e.createdAt(ev)})
				if err := deliver(e.withDelivery(ctx, r.name), r.c, ev); err != nil {
					if err := e.reactionFailed(ctx, r.name, ev, events.ReactionRetry{}, err); err != nil {
						return e.stopReactions(reactors, head, err)
					}
				}
				// saved per event: a reaction acts, so a replay must be as small as it can be
				if err := r.checkpoints.SaveCheckpoint(ctx, r.name, ev.Position); err != nil {
					return e.stopReactions(reactors, head, fmt.Errorf("consumer %s: %w", r.name, err))
				}
				r.pos = ev.Position
			}
			if stop.Err() != nil {
				return nil
			}
		}
	}
	if stop.Err() == nil {
		for _, r := range runs {
			e.record(r.name, progress{checkpoint: r.pos, head: head})
		}
	}
	return nil
}

// stopReactions records every reactor blocked where it stands, and returns err.
func (e *Engine) stopReactions(reactors []Consumer, head *int64, err error) error {
	for _, c := range reactors {
		p, _ := e.recorded(c.Name())
		if p.pendingSince.IsZero() {
			p.pendingSince = e.now()
		}
		p.head, p.blocked = head, true
		e.record(c.Name(), p)
	}
	return err
}

// retryReactions tries again each retry that is due, in event order. One
// waiting behind another is looked at after it, so it goes in the same pass
// that settles the one ahead: it has no timer of its own (GO3).
func (e *Engine) retryReactions(ctx, stop context.Context, runs []*reactorRun) error {
	retries, err := e.DeadLetters.ReactionRetries(ctx)
	if err != nil {
		return fmt.Errorf("reading the reactions being retried: %w", err)
	}
	for _, retry := range retries {
		if stop.Err() != nil {
			return nil
		}
		if retry.Waiting {
			var w *WaitingError
			for _, s := range retry.Holds {
				if err := e.held(ctx, s, retry.EventPos); err != nil && !errors.As(err, &w) {
					return err
				} else if err != nil {
					break
				}
			}
			if w != nil && !w.Permanent() {
				continue
			}
			// free, or behind a dead letter: the delivery says which
		} else if e.now().Before(retry.Next) {
			continue
		}
		var c Consumer
		for _, r := range runs {
			if r.name == retry.Consumer {
				c = r.c
			}
		}
		batch, err := e.source.Poll(ctx, retry.EventPos-1, 1)
		if err != nil {
			return err
		}
		if len(batch) == 0 || batch[0].Position != retry.EventPos {
			return fmt.Errorf("the event at position %d, being retried for %s, is not in the log", retry.EventPos, retry.Consumer)
		}
		ev := batch[0]
		if c == nil {
			// its reactor no longer runs here: one more failed try, so it is
			// kept in the end and never holds its streams for ever; a reload
			// may bring the reactor back first
			if err := e.reactionFailed(ctx, retry.Consumer, ev, retry, Hold(errors.New(retry.Error), retry.Holds)); err != nil {
				return err
			}
			continue
		}
		if err := deliver(e.withDelivery(ctx, retry.Consumer), c, ev); err != nil {
			if err := e.reactionFailed(ctx, retry.Consumer, ev, retry, err); err != nil {
				return err
			}
			continue
		}
		if err := e.DeadLetters.SettleReactionRetry(ctx, retry.ID); err != nil {
			return fmt.Errorf("settling the retry of position %d for %s: %w", retry.EventPos, retry.Consumer, err)
		}
	}
	return nil
}

// reactionFailed writes what becomes of a failed delivery of ev to the reactor
// named name, whose retry so far is known (zero for a first failure): it waits
// behind an earlier one, or is tried again after a gap, or is kept as a dead
// letter. An error is that it could not be written.
func (e *Engine) reactionFailed(ctx context.Context, name string, ev events.Event, known events.ReactionRetry, cause error) error {
	holds := holdsOf(cause)
	var w *WaitingError
	waits := errors.As(cause, &w)
	if waits && !w.Permanent() {
		// no attempt counted, no retry time started
		if _, err := e.DeadLetters.SaveReactionRetry(ctx, events.ReactionRetry{
			Consumer: name, EventPos: ev.Position, Error: cause.Error(), Waiting: true, Holds: holds}); err != nil {
			return fmt.Errorf("writing that position %d waits, for %s: %w", ev.Position, name, errors.Join(cause, err))
		}
		return nil
	}
	now := e.now()
	first, attempts := known.First, known.Attempts+1
	if first.IsZero() {
		first = now
	}
	permanent := IsPermanent(cause)
	if !permanent && now.Sub(first) < e.retryFor() {
		next := now.Add(retryGap(attempts))
		if _, err := e.DeadLetters.SaveReactionRetry(ctx, events.ReactionRetry{
			Consumer: name, EventPos: ev.Position, Error: cause.Error(),
			Attempts: attempts, First: first, Next: next, Holds: holds}); err != nil {
			return fmt.Errorf("writing the retry of position %d for %s: %w", ev.Position, name, errors.Join(cause, err))
		}
		e.logger("reaction failed, tried again later: only its streams wait", "consumer", name, "position", ev.Position,
			"event", ev.Type, "attempts", attempts, "next", next.UTC().Format(time.RFC3339), "holds", fmt.Sprint(holds), "error", cause)
		return nil
	}
	id, err := e.DeadLetters.KeepReactionRetry(ctx, name, ev, attempts, cause, holds)
	if err != nil {
		return fmt.Errorf("keeping position %d as a dead letter for %s: %w", ev.Position, name, errors.Join(cause, err))
	}
	why := "it kept failing for " + e.retryFor().String()
	switch {
	case waits:
		why = fmt.Sprintf("it waits behind dead letter #%d", w.Letter)
	case permanent:
		why = "its failure is permanent"
	}
	e.logger("event kept as a dead letter, the consumer goes on: replay it once the cause is mended",
		"consumer", name, "position", ev.Position, "event", ev.Type, "why", why,
		"attempts", attempts, "letter", id, "holds", fmt.Sprint(holds), "error", cause)
	return nil
}
