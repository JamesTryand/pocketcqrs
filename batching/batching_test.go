package batching

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/commandqueue"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// taskState/taskDecider is a minimal decider with a real domain rule
// (create-once, complete-once) so tests can exercise genuine rejections
// and genuine same-stream successions, not just "always succeeds".
type taskState struct{ Exists, Completed bool }

func taskDecider() *decider.Decider[taskState] {
	return &decider.Decider[taskState]{
		InitialState: func() taskState { return taskState{} },
		Decide: func(cmd decider.Command, s taskState) ([]events.NewEvent, error) {
			switch cmd.Name {
			case "Create":
				if s.Exists {
					return nil, fmt.Errorf("task already exists")
				}
				return []events.NewEvent{{Type: "TaskCreated", Data: json.RawMessage(`{}`)}}, nil
			case "Note": // as good the second time
				return []events.NewEvent{{Type: "TaskNoted", Data: json.RawMessage(`{}`)}}, nil
			case "Complete":
				if !s.Exists {
					return nil, fmt.Errorf("task does not exist")
				}
				if s.Completed {
					return nil, nil
				}
				return []events.NewEvent{{Type: "TaskCompleted", Data: json.RawMessage(`{}`)}}, nil
			}
			return nil, fmt.Errorf("unknown command %q", cmd.Name)
		},
		Evolve: func(s taskState, ev events.Event) (taskState, error) {
			switch ev.Type {
			case "TaskCreated":
				s.Exists = true
			case "TaskCompleted":
				s.Completed = true
			}
			return s, nil
		},
	}
}

// Once a command is in the queue the writer may decide it at once, on its
// ticker or on another command's nudge. If its caller were not waiting yet, the
// answer would go to nobody: applied, and told as a 504.
func TestACommandIsNotQueuedBeforeItsCallerWaits(t *testing.T) {
	_, queue, _, w := setup(t)
	w.waitersMu.Lock() // nobody can start to wait
	queued := make(chan error, 1)
	go func() {
		_, _, err := w.Enqueue(context.Background(), "task", "t1", "Create", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z"})
		queued <- err
	}()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if pending, err := queue.PendingCommands(context.Background(), 1); err != nil || len(pending) != 0 {
			t.Errorf("%d queued, %v", len(pending), err)
			break
		}
	}
	w.waitersMu.Unlock()
	if err := <-queued; err != nil {
		t.Fatal(err)
	}
}

// A commit can be saved and still report an error. The next pass finds the
// command applied, and whoever still waits for it is answered.
func TestACommandFoundAppliedAnswersWhoeverWaits(t *testing.T) {
	store, _, _, w := setup(t)
	ctx := context.Background()
	id, wait, err := w.Enqueue(ctx, "task", "t1", "Create", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitBatch(ctx, []events.DecidedCommand{{Aggregate: "task", AggregateID: "t1", CommandID: id,
		NewEvents: []events.NewEvent{{Type: "TaskCreated", Data: json.RawMessage("{}")}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-wait:
		if got.Err != nil || len(got.Events) != 1 || got.Events[0].Type != "TaskCreated" || got.Events[0].Sequence != 1 {
			t.Errorf("%+v", got)
		}
	default:
		t.Error("applied, and its caller is still waiting")
	}
	if logged, _ := store.LoadStream(ctx, "task", "t1"); len(logged) != 1 {
		t.Errorf("%d events", len(logged))
	}
}

// Whoever gives up is told nothing more, so the log says what became of it.
func TestAnAnswerNobodyWaitsForIsLogged(t *testing.T) {
	_, _, _, w := setup(t)
	var said []string
	w.logger = func(msg string, args ...any) { said = append(said, fmt.Sprint(append([]any{msg}, args...)...)) }
	ctx := context.Background()
	for _, stream := range []string{"stream-applied", "stream-answered"} {
		id, _, err := w.Enqueue(ctx, "task", stream, "Create", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z"})
		if err != nil {
			t.Fatal(err)
		}
		if stream == "stream-applied" {
			w.GiveUp(id)
		}
	}
	if len(w.waiters) != 1 {
		t.Errorf("%d waiting, want the one that has not given up", len(w.waiters))
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(said) != 1 || !strings.Contains(said[0], "nobody") || !strings.Contains(said[0], "Create") || strings.Contains(said[0], "stream-") {
		t.Errorf("%q", said)
	}
}

// A caller told 504 sends the command again under the same Idempotency-Key. The
// first may still be in the queue, where neither the saved answers nor the log
// show it: it is applied once, and the second is given its answer.
func TestACommandSentAgainUnderItsKeyIsAppliedOnce(t *testing.T) {
	for _, between := range []bool{false, true} { // decided in one pass, or the first before the second is sent
		store, _, _, w := setup(t)
		ctx := context.Background()
		send := func(key string) <-chan Outcome {
			t.Helper()
			_, wait, err := w.Enqueue(ctx, "task", "t1", "Note", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z", events.IdempotencyIDField: key})
			if err != nil {
				t.Fatal(err)
			}
			return wait
		}
		first := send("k1")
		if between {
			if _, err := w.RunOnce(ctx); err != nil {
				t.Fatal(err)
			}
		}
		again, other := send("k1"), send("k2")
		for range 2 {
			if _, err := w.RunOnce(ctx); err != nil {
				t.Fatal(err)
			}
		}
		logged, err := store.LoadStream(ctx, "task", "t1")
		if err != nil || len(logged) != 2 {
			t.Fatalf("between %v: %d events, %v; want one for each key", between, len(logged), err)
		}
		if a, b, c := <-first, <-again, <-other; len(a.Events) != 1 || len(b.Events) != 1 || a.Events[0].ID != b.Events[0].ID || len(c.Events) != 1 || c.Events[0].ID == a.Events[0].ID {
			t.Errorf("between %v: %+v, %+v, %+v", between, a, b, c)
		}
	}
}

// One that applied nothing left nothing to give: the second is decided.
func TestACommandSentAgainAfterARefusalIsDecided(t *testing.T) {
	_, _, _, w := setup(t)
	ctx := context.Background()
	var waits []<-chan Outcome
	for _, c := range []struct{ name, key string }{{"Complete", "k1"}, {"Create", "k2"}, {"Complete", "k1"}} {
		_, wait, err := w.Enqueue(ctx, "task", "t1", c.name, nil, map[string]any{"now": "2026-01-01T00:00:00.000Z", events.IdempotencyIDField: c.key})
		if err != nil {
			t.Fatal(err)
		}
		waits = append(waits, wait)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if a, c := <-waits[0], <-waits[2]; !decider.IsRejection(a.Err) || c.Err != nil || len(c.Events) != 1 {
		t.Errorf("%+v, then %+v", a, c)
	}
}

// markingFails is a writer whose queue cannot be marked until the returned
// function is called.
func markingFails(t *testing.T) (*events.Store, *Writer, func()) {
	t.Helper()
	store, _, registry, _ := setup(t)
	path := filepath.Join(t.TempDir(), "queue.db")
	queue, err := commandqueue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { queue.Close() })
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	do := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	do("CREATE TRIGGER no_marking BEFORE UPDATE ON command_queue BEGIN SELECT RAISE(ABORT, 'no marking'); END")
	return store, NewWriter(store, queue, registry, nil), func() { do("DROP TRIGGER no_marking") }
}

// A refusal is told only once it is settled: were the command still in the
// queue, it could be applied after its caller was told no.
func TestARefusalToldIsSettled(t *testing.T) {
	store, w, mend := markingFails(t)
	ctx := context.Background()
	_, wait, err := w.Enqueue(ctx, "task", "t1", "Complete", nil, metaNow())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-wait:
		t.Errorf("told %+v with the command still in the queue", got)
	default:
	}
	mend()
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-wait; !decider.IsRejection(got.Err) {
		t.Errorf("%+v", got)
	}
	if _, _, err := w.Enqueue(ctx, "task", "t1", "Create", nil, metaNow()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if logged, _ := store.LoadStream(ctx, "task", "t1"); len(logged) != 1 {
		t.Errorf("%d events, want only the one created", len(logged))
	}
}

// One answered and not yet marked is not said to be unanswered, on any pass.
func TestAnAnsweredCommandIsNotSaidToBeUnanswered(t *testing.T) {
	_, w, mend := markingFails(t)
	var said []string
	w.logger = func(msg string, _ ...any) {
		if strings.Contains(msg, "nobody") {
			said = append(said, msg)
		}
	}
	ctx := context.Background()
	_, wait, err := w.Enqueue(ctx, "task", "answered", "Create", nil, metaNow())
	if err != nil {
		t.Fatal(err)
	}
	alone, _, err := w.Enqueue(ctx, "task", "alone", "Create", nil, metaNow())
	if err != nil {
		t.Fatal(err)
	}
	w.GiveUp(alone)
	for pass := range 4 {
		if pass == 3 {
			mend()
		}
		if _, err := w.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := <-wait; got.Err != nil || len(said) != 1 {
		t.Errorf("%+v; said %d times: %q", got, len(said), said)
	}
	if len(w.told) != 0 {
		t.Errorf("%d kept after they were marked", len(w.told))
	}
}

// An answer that comes as its caller gives up is still theirs.
func TestAnAnswerOnItsWayIsNotGivenUp(t *testing.T) {
	_, _, _, w := setup(t)
	ctx := context.Background()
	id, wait, err := w.Enqueue(ctx, "task", "t1", "Create", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if w.GiveUp(id) {
		t.Error("given up with the answer there")
	}
	if got := <-wait; got.Err != nil || len(got.Events) != 1 {
		t.Errorf("%+v", got)
	}
}

// A command that could not be queued leaves nobody waiting.
func TestACommandThatIsNotQueuedLeavesNobodyWaiting(t *testing.T) {
	_, queue, _, w := setup(t)
	queue.Close()
	if _, _, err := w.Enqueue(context.Background(), "task", "t1", "Create", nil, map[string]any{"now": "2026-01-01T00:00:00.000Z"}); err == nil {
		t.Fatal("queued in a closed queue")
	}
	if len(w.waiters) != 0 {
		t.Errorf("%d still waiting", len(w.waiters))
	}
}

func setup(t *testing.T) (*events.Store, *commandqueue.Store, *decider.Registry, *Writer) {
	t.Helper()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	queue, err := commandqueue.Open(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { queue.Close() })

	registry := decider.NewRegistry(store)
	decider.Register(registry, "task", taskDecider())

	w := NewWriter(store, queue, registry, nil)
	return store, queue, registry, w
}

func metaNow() map[string]any {
	return map[string]any{"now": time.Now().UTC().Format("2006-01-02 15:04:05.000Z")}
}

func TestRunOnceDecidesAndCommitsSingleCommand(t *testing.T) {
	_, _, _, w := setup(t)
	ctx := context.Background()

	_, wait, err := w.Enqueue(ctx, "task", "t1", "Create", json.RawMessage(`{}`), metaNow())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case outcome := <-wait:
		if outcome.Err != nil {
			t.Fatal(outcome.Err)
		}
		if len(outcome.Events) != 1 || outcome.Events[0].Type != "TaskCreated" {
			t.Fatalf("unexpected outcome: %+v", outcome)
		}
	default:
		t.Fatal("expected the waiter to be signaled after RunOnce")
	}
}

func TestRunOnceHandlesSameStreamSuccessionInOneWindow(t *testing.T) {
	_, _, _, w := setup(t)
	ctx := context.Background()

	_, waitCreate, err := w.Enqueue(ctx, "task", "t1", "Create", json.RawMessage(`{}`), metaNow())
	if err != nil {
		t.Fatal(err)
	}
	_, waitComplete, err := w.Enqueue(ctx, "task", "t1", "Complete", json.RawMessage(`{}`), metaNow())
	if err != nil {
		t.Fatal(err)
	}

	processed, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 2 {
		t.Fatalf("expected 2 processed, got %d", processed)
	}

	create := <-waitCreate
	complete := <-waitComplete
	if create.Err != nil || complete.Err != nil {
		t.Fatalf("unexpected errors: create=%v complete=%v", create.Err, complete.Err)
	}
	if create.Events[0].Sequence != 1 {
		t.Fatalf("expected Create at sequence 1, got %d", create.Events[0].Sequence)
	}
	if complete.Events[0].Sequence != 2 {
		t.Fatalf("expected Complete at sequence 2 (decided against Create's not-yet-committed effect), got %d",
			complete.Events[0].Sequence)
	}
}

func TestRunOnceDomainRejectionSignalsErrorAndMarksDone(t *testing.T) {
	_, queue, _, w := setup(t)
	ctx := context.Background()

	// Complete before Create -- a domain rejection, no side effect
	id, wait, err := w.Enqueue(ctx, "task", "t1", "Complete", json.RawMessage(`{}`), metaNow())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	outcome := <-wait
	if outcome.Err == nil {
		t.Fatal("expected a domain rejection error")
	}

	pending, err := queue.PendingCommands(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		if p.ID == id {
			t.Fatal("expected the rejected command to be marked done, not left pending forever")
		}
	}
}

func TestEnqueueRequiresNowInMeta(t *testing.T) {
	_, _, _, w := setup(t)
	_, _, err := w.Enqueue(context.Background(), "task", "t1", "Create", json.RawMessage(`{}`), map[string]any{})
	if err == nil {
		t.Fatal("expected Enqueue to refuse meta without \"now\"")
	}
}

// TestDeterminismSameQueuedMetaReplayedProducesIdenticalNow is the
// determinism guarantee the whole crash-safety argument depends on: a
// command decided again using the SAME meta that was actually persisted at
// enqueue time (not a freshly-generated one) must produce the same "now",
// proving Enqueue's captured meta -- not DecideWithMeta's own fallback --
// is what a replay would see.
func TestDeterminismSameQueuedMetaReplayedProducesIdenticalNow(t *testing.T) {
	store, queue, registry, w := setup(t)
	ctx := context.Background()

	capturedMeta := metaNow()
	_, wait, err := w.Enqueue(ctx, "task", "t1", "Create", json.RawMessage(`{}`), capturedMeta)
	if err != nil {
		t.Fatal(err)
	}

	// read the row back exactly as a restarted process would -- this
	// proves what was actually PERSISTED, not just the in-memory map
	pendingBefore, err := queue.PendingCommands(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingBefore) != 1 {
		t.Fatalf("expected 1 pending command, got %d", len(pendingBefore))
	}
	persistedMetaJSON := pendingBefore[0].Meta

	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	original := <-wait
	if original.Err != nil {
		t.Fatal(original.Err)
	}
	var origMeta map[string]any
	if err := json.Unmarshal(original.Events[0].Metadata, &origMeta); err != nil {
		t.Fatal(err)
	}

	// simulate a replay on a DIFFERENT stream (so it can't collide with
	// the already-committed one) using ONLY the persisted meta bytes --
	// exactly what a resumed process reads back after a crash, with
	// nothing held over in memory
	var replayMeta map[string]any
	if err := json.Unmarshal(persistedMetaJSON, &replayMeta); err != nil {
		t.Fatal(err)
	}
	replayEvents, _, err := registry.DecideWithMeta(ctx, store, "task", "t1-replay",
		decider.Command{Name: "Create"}, replayMeta)
	if err != nil {
		t.Fatal(err)
	}
	var replayedMeta map[string]any
	if err := json.Unmarshal(replayEvents[0].Metadata, &replayedMeta); err != nil {
		t.Fatal(err)
	}

	if origMeta["now"] != replayedMeta["now"] {
		t.Fatalf("replay produced a different \"now\": original=%v replay=%v -- Enqueue's captured meta is not being honored",
			origMeta["now"], replayedMeta["now"])
	}
}

// TestRunOnceMatchesSequentialHandleWithMeta cross-checks the batched path
// against plain sequential HandleWithMeta calls over the same commands
// (including a same-stream succession within the batch window) -- the
// batching mechanism must be transparent, producing the same shape of
// outcome a caller would have gotten before batching existed.
func TestRunOnceMatchesSequentialHandleWithMeta(t *testing.T) {
	refStore, err := events.Open(filepath.Join(t.TempDir(), "ref.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer refStore.Close()
	refRegistry := decider.NewRegistry(refStore)
	decider.Register(refRegistry, "task", taskDecider())

	type step struct{ aggregateID, command string }
	steps := []step{
		{"t1", "Create"},
		{"t2", "Create"},
		{"t1", "Complete"}, // second command for t1 in the same window
		{"t3", "Create"},
	}

	ctx := context.Background()
	refEvents := make([][]events.Event, len(steps))
	for i, st := range steps {
		ev, err := refRegistry.HandleWithMeta(ctx, "task", st.aggregateID, decider.Command{Name: st.command}, nil)
		if err != nil {
			t.Fatal(err)
		}
		refEvents[i] = ev
	}

	_, _, _, w := setup(t)
	waits := make([]<-chan Outcome, len(steps))
	for i, st := range steps {
		_, wait, err := w.Enqueue(ctx, "task", st.aggregateID, st.command, json.RawMessage(`{}`), metaNow())
		if err != nil {
			t.Fatal(err)
		}
		waits[i] = wait
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	for i, wait := range waits {
		outcome := <-wait
		if outcome.Err != nil {
			t.Fatalf("step %d: unexpected error %v", i, outcome.Err)
		}
		if len(outcome.Events) != len(refEvents[i]) {
			t.Fatalf("step %d: expected %d events, got %d", i, len(refEvents[i]), len(outcome.Events))
		}
		for j := range outcome.Events {
			got, want := outcome.Events[j], refEvents[i][j]
			if got.Type != want.Type || got.Sequence != want.Sequence || got.AggregateID != want.AggregateID {
				t.Fatalf("step %d event %d: got {%s %s seq=%d}, want {%s %s seq=%d}",
					i, j, got.AggregateID, got.Type, got.Sequence, want.AggregateID, want.Type, want.Sequence)
			}
		}
	}
}

func TestRunOnceEmptyQueueIsNoop(t *testing.T) {
	_, _, _, w := setup(t)
	processed, err := w.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 0 {
		t.Fatalf("expected 0 processed on an empty queue, got %d", processed)
	}
}

func TestRunOnceResumesAlreadyAppliedCommandWithoutRedeciding(t *testing.T) {
	store, queue, registry, w := setup(t)
	ctx := context.Background()

	// simulate the post-commit-pre-mark crash window directly: commit a
	// command's events via CommitBatch (stamping commandId) as RunOnce
	// itself would, but WITHOUT going through Enqueue/MarkDone -- leaving
	// a queue row that looks "pending" even though its events are already
	// durable, exactly what a crash between commit and mark-done leaves
	// behind.
	head, err := store.MaxPosition(ctx)
	if err != nil {
		t.Fatal(err)
	}
	qc, err := queue.EnqueueCommand(ctx, "task", "t1", "Create", json.RawMessage(`{}`),
		mustJSON(t, metaNow()), head)
	if err != nil {
		t.Fatal(err)
	}
	newEvents, expectedSeq, err := registry.DecideWithMeta(ctx, store, "task", "t1",
		decider.Command{Name: "Create"}, mustUnmarshal(t, qc.Meta))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitBatch(ctx, []events.DecidedCommand{
		{CommandID: qc.ID, Aggregate: "task", AggregateID: "t1", ExpectedSequence: expectedSeq, NewEvents: newEvents},
	}); err != nil {
		t.Fatal(err)
	}
	// deliberately do NOT call queue.MarkDone -- qc.ID is still "pending"

	processed, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 {
		t.Fatalf("expected the resumed command to be processed (cleaned up), got %d", processed)
	}

	// it must NOT have been redecided -- only 1 TaskCreated exists, not 2
	stream, err := store.LoadStream(ctx, "task", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stream) != 1 {
		t.Fatalf("expected exactly 1 event (no double-apply on resume), got %d", len(stream))
	}

	pending, err := queue.PendingCommands(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected the resumed command to be marked done, got %d still pending", len(pending))
	}
}

func TestEnqueueMaxDepthZeroNeverSheds(t *testing.T) {
	_, _, _, w := setup(t)
	ctx := context.Background()
	// default MaxDepth is 0 -- nothing enqueued here is ever drained
	// (Start/RunOnce never runs), so a nonzero MaxDepth would shed by the
	// third Enqueue if it applied. It must not.
	for i := 0; i < 5; i++ {
		if _, _, err := w.Enqueue(ctx, "task", "t1", "Create", json.RawMessage(`{}`), metaNow()); err != nil {
			t.Fatalf("enqueue %d: unexpected error with MaxDepth disabled: %v", i, err)
		}
	}
}

func TestEnqueueShedsWithErrQueueFullAtMaxDepth(t *testing.T) {
	_, queue, _, w := setup(t)
	w.MaxDepth = 1
	ctx := context.Background()

	if _, _, err := w.Enqueue(ctx, "task", "t1", "Create", json.RawMessage(`{}`), metaNow()); err != nil {
		t.Fatalf("first enqueue at depth 0 should succeed, got %v", err)
	}

	_, _, err := w.Enqueue(ctx, "task", "t2", "Create", json.RawMessage(`{}`), metaNow())
	if err == nil {
		t.Fatal("expected the second enqueue to be shed once depth reached MaxDepth")
	}
	var qf *ErrQueueFull
	if !errors.As(err, &qf) {
		t.Fatalf("expected *ErrQueueFull, got %T: %v", err, err)
	}
	if qf.Depth != 1 {
		t.Fatalf("expected reported depth 1, got %d", qf.Depth)
	}

	pending, err := queue.PendingCommands(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("expected the shed command to never be recorded, got %d pending", len(pending))
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustUnmarshal(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestRunFinishesTheInFlightBatchOnStop: cancelling Run's context stops the
// writer from starting another batch, but the batch already deciding or
// committing completes -- a stop request is not an abort, so a command a
// caller is waiting on is not rolled back at the last moment.
func TestRunFinishesTheInFlightBatchOnStop(t *testing.T) {
	store, _, _, w := setup(t)

	ctx, cancel := context.WithCancel(context.Background())
	// the stop arrives exactly while the batch is committing
	store.CommitBatchFault = func() error {
		cancel()
		return nil
	}

	_, wait, err := w.Enqueue(context.Background(), "task", "t1", "Create", json.RawMessage(`{}`), metaNow())
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
	select {
	case outcome := <-wait:
		if outcome.Err != nil || len(outcome.Events) != 1 {
			t.Fatalf("the in-flight batch must commit despite the stop: %+v", outcome)
		}
	default:
		t.Fatal("the in-flight command was never signaled")
	}
}
