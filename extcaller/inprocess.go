package extcaller

import (
	"context"
	"errors"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/internal/gatewayclient"
)

// InProcess is the Gateway of a caller that runs inside the deployment it
// calls out for: its follow-ups go straight to the deployment's own deciders,
// with no HTTP and no token. Only the node that appends may use it.
//
// It treats an answer as reactors.Dispatch treats a reaction: one already
// applied is not applied again; one the decider refuses (a late answer to a
// question no longer asked, say) is logged and done, not dead-lettered, since
// the owner has decided; one that could not be decided is sent again.
// logger may be nil.
func InProcess(registry *decider.Registry, logger func(msg string, args ...any)) Gateway {
	if logger == nil {
		logger = func(string, ...any) {}
	}
	return inProcess{registry, logger}
}

type inProcess struct {
	registry *decider.Registry
	log      func(msg string, args ...any)
}

func (g inProcess) Dispatch(ctx context.Context, cmd Command) error {
	id := gatewayclient.IdempotencyKey(cmd.IdempotencyKeyParts)
	done, err := g.registry.CommandApplied(ctx, cmd.Aggregate, cmd.ID, id, 0)
	if err != nil {
		return &RetryableError{Err: err}
	}
	if done {
		return nil
	}
	actor := "extcall"
	if len(cmd.IdempotencyKeyParts) > 0 {
		actor = cmd.IdempotencyKeyParts[0] // the consumer's name
	}
	meta := map[string]any{"actor": actor, "causationId": cmd.CausationID, "correlationId": cmd.CorrelationID, "commandId": id}
	if cmd.Provenance != "" {
		meta["provenance"] = cmd.Provenance
	}
	_, err = g.registry.HandleWithMeta(ctx, cmd.Aggregate, cmd.ID, decider.Command{Name: cmd.Name, Payload: cmd.Payload}, meta)
	switch {
	case err == nil:
		return nil
	case decider.IsRejection(err):
		g.log("answer refused by its owner", "by", actor, "cause", cmd.CausationID,
			"target", cmd.Aggregate+"/"+cmd.ID, "command", cmd.Name, "error", err)
		return nil
	case errors.Is(err, decider.ErrUnknownAggregate):
		return err // no other try can change it
	}
	return &RetryableError{Err: err} // a write clash, or nothing was decided
}
