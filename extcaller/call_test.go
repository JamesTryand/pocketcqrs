package extcaller

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// ask is a stream that waits for an answer: it refuses one it no longer
// waits for.
func ask() *decider.Decider[string] {
	return &decider.Decider[string]{
		InitialState: func() string { return "" },
		Evolve:       func(_ string, ev events.Event) (string, error) { return ev.Type, nil },
		Decide: func(cmd decider.Command, state string) ([]events.NewEvent, error) {
			if cmd.Name != "Ask" && state != "Asked" {
				return nil, errors.New("not waiting for an answer")
			}
			return []events.NewEvent{{Type: map[string]string{"Ask": "Asked", "Answer": "Answered", "GiveUp": "GivenUp"}[cmd.Name], Data: cmd.Payload}}, nil
		},
	}
}

// inside is a program that calls out for itself.
type inside struct {
	*Consumer
	t        *testing.T
	registry *decider.Registry
	store    *events.Store
	clock    time.Time
	calls    int
	err      error
}

func newInside(t *testing.T, change func(*Rule)) *inside {
	t.Helper()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	in := &inside{t: t, store: store, registry: decider.NewRegistry(store), clock: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}
	decider.Register(in.registry, "ask", ask())
	tell := func(ev events.Event, command, text string) []FollowUp {
		b, _ := json.Marshal(map[string]string{"text": text})
		return []FollowUp{{Aggregate: ev.Aggregate, ID: ev.AggregateID, Name: command, Payload: b}}
	}
	rule := Rule{EventType: "Asked", Backfill: true,
		Call: func(_ context.Context, ev events.Event) ([]FollowUp, error) {
			in.calls++
			return tell(ev, "Answer", "yes"), in.err
		},
		GiveUp: func(ev events.Event, why GiveUpReason) ([]FollowUp, error) {
			return tell(ev, "GiveUp", why.Cause.Error()), nil
		}}
	if change != nil {
		change(&rule)
	}
	in.Consumer, err = New(Config{Name: "asking", Rules: []Rule{rule}, Gateway: InProcess(in.registry, nil), DeadLetters: store,
		Outbox: newTestOutbox(t), Engine: emptyEngine(), Retry: RetryPolicy{MaxAttempts: 3, Backoff: time.Minute},
		Now: func() time.Time { return in.clock }})
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (in *inside) asked() events.Event {
	in.t.Helper()
	made, err := in.registry.HandleWithMeta(context.Background(), "ask", "a", decider.Command{Name: "Ask", Payload: json.RawMessage(`{}`)},
		map[string]any{"correlationId": "chain", "provenance": "federated:peer1"})
	if err != nil {
		in.t.Fatal(err)
	}
	if err := in.Apply(context.Background(), made[0]); err != nil {
		in.t.Fatal(err)
	}
	return made[0]
}

func (in *inside) work(ctx context.Context) {
	in.t.Helper()
	if _, err := in.Worker().RunOnce(ctx); err != nil && ctx.Err() == nil {
		in.t.Fatal(err)
	}
	in.clock = in.clock.Add(time.Minute)
}

func (in *inside) want(calls, letters int, types ...string) events.Event {
	in.t.Helper()
	evs, err := in.store.LoadStream(context.Background(), "ask", "a")
	if err != nil {
		in.t.Fatal(err)
	}
	var got []string
	for _, ev := range evs {
		got = append(got, ev.Type)
	}
	dead, err := in.store.DeadLetters(context.Background(), true)
	if err != nil {
		in.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, types) || in.calls != calls || len(dead) != letters {
		in.t.Fatalf("recorded %v after %d calls with %d dead letters, want %v, %d, %d", got, in.calls, len(dead), types, calls, letters)
	}
	return evs[len(evs)-1]
}

func TestACallsAnswerGoesToItsOwner(t *testing.T) {
	in := newInside(t, nil)
	ev := in.asked()
	in.work(context.Background())
	in.work(context.Background())
	last := in.want(1, 0, "Asked", "Answered")
	var meta map[string]any
	_ = json.Unmarshal(last.Metadata, &meta)
	for k, v := range map[string]string{"actor": "extcall:asking", "causationId": ev.ID, "correlationId": "chain", "provenance": "federated:peer1"} {
		if meta[k] != v {
			t.Errorf("%s is %v, want %s", k, meta[k], v)
		}
	}
}

func TestACallThatFailsIsTriedThenGivenUp(t *testing.T) {
	in := newInside(t, nil)
	in.err = errors.New("no answer")
	in.asked()
	in.work(context.Background())
	in.work(context.Background())
	in.want(2, 0, "Asked")
	in.work(context.Background())
	if last := in.want(3, 0, "Asked", "GivenUp"); string(last.Data) != `{"text":"no answer"}` {
		t.Error(string(last.Data))
	}
}

func TestAPermanentFailureIsGivenUpAtOnce(t *testing.T) {
	in := newInside(t, nil)
	in.err = Permanent(errors.New("there is no such thing"))
	in.asked()
	in.work(context.Background())
	in.want(1, 0, "Asked", "GivenUp")
}

func TestWithNobodyToTellACallGivenUpIsADeadLetter(t *testing.T) {
	in := newInside(t, func(r *Rule) { r.GiveUp = nil })
	in.err = Permanent(errors.New("there is no such thing"))
	in.asked()
	in.work(context.Background())
	in.want(1, 1, "Asked")
}

func TestAProgramStoppingIsNotATry(t *testing.T) {
	in := newInside(t, nil)
	in.asked()
	entry := func() work {
		var w work
		due, err := in.cfg.Outbox.Pending(context.Background())
		if err != nil || len(due) != 1 {
			t.Fatal(due, err)
		}
		if err := json.Unmarshal(due[0].Payload, &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	stopping, stop := context.WithCancel(context.Background())
	stop()
	in.err = context.Canceled
	due, _ := in.cfg.Outbox.Pending(context.Background())
	out := in.Handle(stopping, due[0])
	var w work
	if err := json.Unmarshal(out.Payload, &w); err != nil || out.Done || w.Tries != 0 {
		t.Fatalf("%+v %+v %v", out, w, err)
	}
	if entry().Called {
		t.Fatal("saved as called")
	}
}

// An owner that no longer waits refuses the answer, and that is the end of it.
func TestALateAnswerIsRefusedAndDone(t *testing.T) {
	in := newInside(t, nil)
	in.asked()
	if _, err := in.registry.Handle(context.Background(), "ask", "a", decider.Command{Name: "Answer", Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	in.work(context.Background())
	in.want(1, 0, "Asked", "Answered")
	if left, err := in.cfg.Outbox.Pending(context.Background()); err != nil || len(left) != 0 {
		t.Fatal("still to be sent:", left, err)
	}
}

// unable cannot take a command until it is told it can.
type unable struct {
	Gateway
	now bool
}

func (u *unable) Dispatch(ctx context.Context, cmd Command) error {
	if u.now {
		return &RetryableError{Err: errors.New("not now")}
	}
	return u.Gateway.Dispatch(ctx, cmd)
}

// An answer is kept, however long its owner cannot take it, and is sent once.
func TestAnAnswerWaitsForItsOwner(t *testing.T) {
	in := newInside(t, nil)
	u := &unable{Gateway: in.cfg.Gateway, now: true}
	in.cfg.Gateway = u
	in.asked()
	for range 5 { // more than the call's tries
		in.work(context.Background())
	}
	in.want(1, 0, "Asked")
	u.now = false
	in.work(context.Background())
	in.want(1, 0, "Asked", "Answered")
}

// The program stopped between the answer being taken and that being noted.
func TestAnAnswerAlreadyTakenIsNotTakenAgain(t *testing.T) {
	in := newInside(t, nil)
	cmd := Command{Aggregate: "ask", ID: "a", Name: "Ask", Payload: json.RawMessage(`{}`), IdempotencyKeyParts: []string{"extcall:asking", "ev", "0"}}
	for range 2 {
		if err := in.cfg.Gateway.Dispatch(context.Background(), cmd); err != nil {
			t.Fatal(err)
		}
	}
	in.want(0, 0, "Asked")
}

func TestARuleIsAWebRequestOrACall(t *testing.T) {
	call := func(context.Context, events.Event) ([]FollowUp, error) { return nil, nil }
	web := twoFollowUps("example.invalid")
	both := web
	both.Call = call
	for name, r := range map[string]Rule{"neither": {EventType: "x"}, "both": both, "a web request without Outbound": web} {
		if _, err := New(Config{Name: "t", Rules: []Rule{r}, Gateway: InProcess(nil, nil), DeadLetters: newTestDeadLetters(t),
			Outbox: newTestOutbox(t), Engine: emptyEngine()}); err == nil {
			t.Error(name, "was taken")
		}
	}
}
