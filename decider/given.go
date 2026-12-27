package decider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jamestryand/pocketcqrs/events"
)

// given is streams held in memory.
type given map[string][]events.Event

func (g given) LoadStream(_ context.Context, _, id string) ([]events.Event, error) { return g[id], nil }

func (g given) ContinuedBy(_ context.Context, _, id string) (string, error) {
	for other, evs := range g {
		for _, ev := range evs {
			if events.MetadataString(ev.Metadata, events.ContinuesField) == id {
				return other, nil
			}
		}
	}
	return "", nil
}

// Given is a scenario's own history as the log would hold it: evs in the
// order they happened, each on the stream its AggregateID names, numbered
// here. An event that closes its stream leaves its state on the stream it
// names, as its command would have. An event that continues another says so
// in its metadata (events.ContinuesField).
func Given(ctx context.Context, r *Registry, aggregate string, evs []events.Event) (StreamLoader, error) {
	r.mu.RLock()
	d := r.deciders[aggregate]
	r.mu.RUnlock()
	g := given{}
	for _, ev := range evs {
		id := ev.AggregateID
		if _, closes := d.carries[ev.Type]; closes {
			rep, err := LoadReplay(ctx, g, aggregate, id, d.stateVersion)
			if err != nil {
				return nil, err
			}
			closing := []events.NewEvent{{Type: ev.Type, Data: ev.Data, Metadata: ev.Metadata, Version: ev.Version}}
			carry, err := r.carry(ctx, g, d, aggregate, id, rep, closing)
			if err != nil {
				return nil, fmt.Errorf("the given %s could not have happened: %w", ev.Type, err)
			}
			data, err := json.Marshal(carry.State)
			if err != nil {
				return nil, err
			}
			g[carry.To] = append([]events.Event{{Aggregate: aggregate, AggregateID: carry.To,
				Type: events.CarriedStateType, Data: data, Version: 1}}, g[carry.To]...)
			ev.Metadata = closing[0].Metadata
		}
		ev.Sequence = 1
		if n := len(g[id]); n > 0 {
			ev.Sequence = g[id][n-1].Sequence + 1
		}
		g[id] = append(g[id], ev)
	}
	return g, nil
}
