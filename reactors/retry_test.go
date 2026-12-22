package reactors

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jamestryand/pocketcqrs/aggregates"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// A reaction that fails for any reason but a refusal is retried, not dropped
// (hub QUESTIONS GG1 (1)): the target stream failed to load or fold, the
// decide reached no verdict, or the append failed. Nothing was decided, so
// dropping it would lose the reaction (a payment neither delivered nor held).
func TestDispatchRetriesAFailureThatIsNotARefusal(t *testing.T) {
	ctx := context.Background()
	trigger := events.Event{ID: "e1", Metadata: []byte(`{}`)}
	reactions := []Reaction{
		{Aggregate: "task", ID: "t1", Command: decider.Command{Name: "CreateTask"}},
		{Aggregate: "task", ID: "t2", Command: decider.Command{Name: "CreateTask"}},
	}
	for name, failure := range map[string]error{
		"a stream that failed to load":     &decider.LoadError{Err: errors.New("disk I/O error")},
		"a stream that failed to fold":     fmt.Errorf("decider: evolve task/t1: %w", errors.New("unknown event")),
		"a decide that reached no verdict": decider.Fault(errors.New("execution timeout")),
		"an append that failed":            errors.New("database is locked"),
	} {
		t.Run(name, func(t *testing.T) {
			var logged, warned []string
			d := &fakeDispatcher{err: failure}
			err := Dispatch(ctx, d, "r", trigger, reactions,
				func(m string, _ ...any) { logged = append(logged, m) },
				func(m string, _ ...any) { warned = append(warned, m) })
			if err == nil {
				t.Fatal("the reaction was dropped: a failure that is not a refusal must be retried")
			}
			if d.calls != 1 {
				t.Errorf("the batch should stop at the failure and be retried whole, got %d calls", d.calls)
			}
			if len(warned) != 1 || len(logged) != 0 {
				t.Errorf("a retried failure warns once: warned %v, logged %v", warned, logged)
			}
		})
	}
}

// flaky fails its first call as a stream that failed to load, then hands each
// command to the real registry.
type flaky struct {
	failed bool
	next   Dispatcher
}

func (f *flaky) HandleWithMeta(ctx context.Context, aggregate, id string, cmd decider.Command, meta map[string]any) ([]events.Event, error) {
	if !f.failed {
		f.failed = true
		return nil, &decider.LoadError{Err: errors.New("disk I/O error")}
	}
	return f.next.HandleWithMeta(ctx, aggregate, id, cmd, meta)
}

// Retried, the reaction is applied once the failure clears: nothing is lost,
// and the real registry's refusal of a repeat stays a refusal, not a retry.
func TestARetriedReactionIsAppliedOnceTheFailureClears(t *testing.T) {
	store, r := setup(t)
	ctx := context.Background()
	placeAndConfirmOrder(t, r, "o1")
	stream, err := store.LoadStream(ctx, aggregates.OrderAggregate, "o1")
	if err != nil {
		t.Fatal(err)
	}
	confirmed := stream[2]
	f := Fulfillment()
	d := &flaky{next: r}
	apply := func() error { return Dispatch(ctx, d, f.Name(), confirmed, f.React(confirmed), nil, nil) }
	if err := apply(); err == nil {
		t.Fatal("the first pass failed to load the target, and must be retried")
	}
	if tasks, _ := store.LoadStream(ctx, aggregates.TaskAggregate, "fulfill-o1"); len(tasks) != 0 {
		t.Fatalf("nothing is applied on a failed pass, got %d events", len(tasks))
	}
	if err := apply(); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if tasks, _ := store.LoadStream(ctx, aggregates.TaskAggregate, "fulfill-o1"); len(tasks) != 1 {
		t.Fatalf("the retried reaction applied %d events, want 1", len(tasks))
	}
	// a real refusal (the task exists) is the registry's verdict: logged, not retried
	if _, err := r.HandleWithMeta(ctx, aggregates.TaskAggregate, "fulfill-o1",
		decider.Command{Name: aggregates.CmdCreateTask, Payload: []byte(`{"title":"again"}`)}, nil); !decider.IsRejection(err) {
		t.Fatalf("a repeat CreateTask must be the registry's verdict, got %v", err)
	}
}
