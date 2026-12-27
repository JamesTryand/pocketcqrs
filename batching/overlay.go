package batching

import (
	"context"
	"encoding/json"

	"github.com/jamestryand/pocketcqrs/events"
)

// overlay makes not-yet-committed events from earlier commands in the same
// batch window visible to a later command's decide call, transparently:
// deciders never see it, they just call LoadStream through it like any
// other events.Store. Without this, two commands for the same aggregate
// stream landing in one window would both decide against the same durable
// snapshot and both believe they produce the next sequence number.
//
// Purely an in-memory, per-window cache -- never a source of truth. On a
// crash before the window commits, it's rebuilt from nothing on the next
// pass by replaying the same still-pending queue rows in the same order,
// which is what makes the pre-commit crash case safe by construction (see
// events.CommitBatch's doc comment for the corresponding post-commit case).
type overlay struct {
	store   *events.Store
	pending map[string][]events.Event
}

func newOverlay(store *events.Store) *overlay {
	return &overlay{store: store, pending: map[string][]events.Event{}}
}

func streamKey(aggregate, id string) string { return aggregate + "\x00" + id }

// LoadStream satisfies decider.StreamLoader: the durable stream plus
// whatever this window has already decided for it, in order.
func (o *overlay) LoadStream(ctx context.Context, aggregate, id string) ([]events.Event, error) {
	durable, err := o.store.LoadStream(ctx, aggregate, id)
	if err != nil {
		return nil, err
	}
	pending := o.pending[streamKey(aggregate, id)]
	if len(pending) == 0 {
		return durable, nil
	}
	out := make([]events.Event, 0, len(durable)+len(pending))
	// a state brought forward in this window goes before everything else
	for _, ev := range pending {
		if events.IsCarriedState(ev) {
			out = append(out, ev)
		}
	}
	out = append(out, durable...)
	for _, ev := range pending {
		if !events.IsCarriedState(ev) {
			out = append(out, ev)
		}
	}
	return out, nil
}

// ContinuedBy satisfies decider.Continuer over the same view.
func (o *overlay) ContinuedBy(ctx context.Context, aggregate, id string) (string, error) {
	for _, evs := range o.pending {
		for _, ev := range evs {
			if ev.Aggregate == aggregate && events.MetadataString(ev.Metadata, events.ContinuesField) == id {
				return ev.AggregateID, nil
			}
		}
	}
	return o.store.ContinuedBy(ctx, aggregate, id)
}

// record stages a just-decided command's events as pending for the rest of
// this window, so a later command for the same stream sees them via
// LoadStream, and the state it brings forward for the stream that takes it.
func (o *overlay) record(dc events.DecidedCommand) error {
	aggregate, id, newEvents, baseSequence := dc.Aggregate, dc.AggregateID, dc.NewEvents, dc.ExpectedSequence
	if len(newEvents) == 0 {
		return nil
	}
	if dc.Carry != nil {
		data, err := json.Marshal(dc.Carry.State)
		if err != nil {
			return err
		}
		key := streamKey(aggregate, dc.Carry.To)
		o.pending[key] = append(o.pending[key], events.Event{Aggregate: aggregate, AggregateID: dc.Carry.To,
			Type: events.CarriedStateType, Data: data, Version: 1})
	}
	staged := make([]events.Event, len(newEvents))
	for i, ne := range newEvents {
		staged[i] = events.Event{
			Aggregate:   aggregate,
			AggregateID: id,
			Sequence:    baseSequence + int64(i) + 1,
			Type:        ne.Type,
			Data:        ne.Data,
			Metadata:    ne.Metadata,
			Version:     ne.Version,
		}
	}
	key := streamKey(aggregate, id)
	o.pending[key] = append(o.pending[key], staged...)
	return nil
}
