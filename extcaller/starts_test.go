package extcaller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/outbound"
	"github.com/jamestryand/pocketcqrs/outbox"
)

// outboxStore is the caller's outbox, kept across a restart.
type outboxStore struct{ s *outbox.Store }

// emptyLog is a log with nothing in it and a consumer that has never run.
type emptyLog struct{}

func (emptyLog) MaxPosition(context.Context) (int64, error)        { return 0, nil }
func (emptyLog) Checkpoint(context.Context, string) (int64, error) { return 0, nil }
func (emptyLog) SaveCheckpoint(context.Context, string, int64) error {
	return nil
}
func (emptyLog) Poll(context.Context, int64, int) ([]events.Event, error) { return nil, nil }
func (emptyLog) Subscribe(func(events.Event))                             {}

// emptyEngine is an engine over emptyLog, the engine a consumer under test
// is built with when the log does not matter.
func emptyEngine() *consumers.Engine {
	return consumers.NewEngineWithCheckpoints(emptyLog{}, emptyLog{}, nil)
}

// a real log, with n events of type evType already in it
func logWith(t *testing.T, evType string, n int) *events.Store {
	t.Helper()
	s, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for range n {
		appendOne(t, s, evType)
	}
	return s
}

var appendN int

func appendOne(t *testing.T, s *events.Store, evType string) {
	t.Helper()
	appendN++
	id := "o-" + strings.Repeat("x", appendN)
	if _, err := s.Append(context.Background(), "order", id, 0, []events.NewEvent{{Type: evType, Data: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
}

// callerOn builds the consumer on log (its head and checkpoints), with one
// rule calling host, and runs it through a real engine pass.
func callerOn(t *testing.T, log *events.Store, b *outboxStore, backfill bool) (*Consumer, *consumers.Engine) {
	t.Helper()
	rule := Rule{EventType: "order.Confirmed", Backfill: backfill,
		BuildRequest: func(ev events.Event) (outbound.Request, error) {
			return outbound.Request{Method: "GET", URL: "http://example.invalid/x"}, nil
		},
		HandleResponse: func(events.Event, *outbound.Response) ([]FollowUp, error) { return nil, nil }}
	e := consumers.NewEngine(log, nil)
	c, err := New(Config{Name: "t", Rules: []Rule{rule}, Outbound: newTestOutbound(t, "example.invalid"),
		Gateway: NewGatewayClient("http://unused.invalid", "tok", time.Second), DeadLetters: newTestDeadLetters(t),
		Outbox: b.s, Engine: e})
	if err != nil {
		t.Fatal(err)
	}
	e.Register(c)
	return c, e
}

func pendingPositions(t *testing.T, b *outboxStore) []int64 {
	t.Helper()
	ps, err := b.s.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, p := range ps {
		var w work
		if err := json.Unmarshal(p.Payload, &w); err != nil {
			t.Fatal(err)
		}
		out = append(out, w.Event.Position)
	}
	return out
}

func pass(t *testing.T, e *consumers.Engine) {
	t.Helper()
	if err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A new caller on a log with history makes no call for it (an old charge is
// not taken again); an event after its start is called.
func TestANewCallerDoesNotReplayHistory(t *testing.T) {
	log := logWith(t, "order.Confirmed", 3)
	b := &outboxStore{newTestOutbox(t)}
	_, e := callerOn(t, log, b, false)
	pass(t, e)
	if got := pendingPositions(t, b); len(got) != 0 {
		t.Fatalf("history called out: %v", got)
	}
	appendOne(t, log, "order.Confirmed")
	pass(t, e)
	if got := pendingPositions(t, b); len(got) != 1 || got[0] != 4 {
		t.Fatalf("after the start: %v, want [4]", got)
	}
}

// A caller that has run before and is behind at an upgrade (no start recorded
// yet) still makes every call it had not made.
func TestAnUpgradedCallerBehindMakesEveryCall(t *testing.T) {
	log := logWith(t, "order.Confirmed", 3)
	if err := log.SaveCheckpoint(context.Background(), "extcall:t", 1); err != nil {
		t.Fatal(err)
	}
	b := &outboxStore{newTestOutbox(t)}
	_, e := callerOn(t, log, b, false)
	pass(t, e)
	if got := pendingPositions(t, b); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("got %v, want [2 3]", got)
	}
}

// A restart before the first pass leaves the start where it was recorded.
func TestARestartDoesNotMoveTheStart(t *testing.T) {
	log := logWith(t, "order.Confirmed", 2)
	b := &outboxStore{newTestOutbox(t)}
	callerOn(t, log, b, false) // records the start at 2, never runs
	appendOne(t, log, "order.Confirmed")
	_, e := callerOn(t, log, b, false)
	pass(t, e)
	if got := pendingPositions(t, b); len(got) != 1 || got[0] != 3 {
		t.Fatalf("got %v, want [3]", got)
	}
}

// A rule that says Backfill acts on history.
func TestABackfillRuleActsOnHistory(t *testing.T) {
	log := logWith(t, "order.Confirmed", 2)
	b := &outboxStore{newTestOutbox(t)}
	_, e := callerOn(t, log, b, true)
	pass(t, e)
	if got := pendingPositions(t, b); len(got) != 2 {
		t.Fatalf("got %v, want both", got)
	}
}

// Without the engine, or with one whose log cannot say where it ends, the
// caller refuses to start, never replaying from 0.
func TestNoHeadIsRefused(t *testing.T) {
	cfg := func(e *consumers.Engine) Config {
		return Config{Name: "t", Rules: []Rule{twoFollowUps("example.invalid")}, Outbound: newTestOutbound(t, "example.invalid"),
			Gateway: NewGatewayClient("http://unused.invalid", "tok", time.Second), DeadLetters: newTestDeadLetters(t),
			Outbox: newTestOutbox(t), Engine: e}
	}
	if _, err := New(cfg(nil)); err == nil || !strings.Contains(err.Error(), "Config.Engine") {
		t.Fatalf("no engine: got %v", err)
	}
	if _, err := New(cfg(consumers.NewEngineWithCheckpoints(headless{}, emptyLog{}, nil))); err == nil || !strings.Contains(err.Error(), "head") {
		t.Fatalf("an engine whose log has no head: got %v", err)
	}
}

// headless is a log that cannot say where it ends.
type headless struct{}

func (headless) Poll(context.Context, int64, int) ([]events.Event, error) { return nil, nil }
func (headless) Subscribe(func(events.Event))                             {}

// gateway records the commands it is given.
type gateway struct {
	mu   sync.Mutex
	cmds []Command
}

func (g *gateway) Dispatch(_ context.Context, c Command) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cmds = append(g.cmds, c)
	return nil
}

func giveUpRule(host string, answer func(*outbound.Response) error, seen *GiveUpReason) Rule {
	return Rule{EventType: "order.Confirmed",
		BuildRequest: func(events.Event) (outbound.Request, error) {
			return outbound.Request{Method: "POST", URL: "http://" + host + "/charge"}, nil
		},
		HandleResponse: func(_ events.Event, resp *outbound.Response) ([]FollowUp, error) {
			if err := answer(resp); err != nil {
				return nil, err
			}
			return []FollowUp{{Aggregate: "order", ID: "order-1", Name: "RecordCharged", Payload: json.RawMessage(`{}`)}}, nil
		},
		GiveUp: func(_ events.Event, why GiveUpReason) ([]FollowUp, error) {
			*seen = why
			return []FollowUp{{Aggregate: "order", ID: "order-1", Name: "RecordChargeNotMade", Payload: json.RawMessage(`{}`)}}, nil
		}}
}

func fiveHundredIsLater(resp *outbound.Response) error {
	if resp.Status >= 500 {
		return &RetryableError{Err: errors.New("answered " + http.StatusText(resp.Status))}
	}
	return nil
}

// A 5xx the rule calls retryable is called again after the backoff; once
// the attempts are spent the owner is told, as a command, with the outcome
// unknown, and the dead letter is written too.
func TestSpentTriesGiveUpToTheOwner(t *testing.T) {
	third := &counted{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		third.hit(r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	host := srv.Listener.Addr().String()
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	gw, dead, why := &gateway{}, newTestDeadLetters(t), GiveUpReason{}
	c, err := New(Config{Name: "t", Rules: []Rule{giveUpRule(host, fiveHundredIsLater, &why)},
		Outbound: newTestOutbound(t, hostOnly(t, host)), Gateway: gw, DeadLetters: dead, Outbox: newTestOutbox(t),
		Engine: emptyEngine(), Retry: RetryPolicy{MaxAttempts: 2, Backoff: time.Minute},
		Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyAndRun(t, c, testEvent("order.Confirmed")); err != nil {
		t.Fatal(err)
	}
	if third.n("/charge") != 1 || len(gw.cmds) != 0 {
		t.Fatalf("first try: calls %d, commands %d", third.n("/charge"), len(gw.cmds))
	}
	now = now.Add(time.Minute)
	if _, err := c.Worker().RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if third.n("/charge") != 2 {
		t.Fatalf("calls %d, want 2", third.n("/charge"))
	}
	if len(gw.cmds) != 1 || gw.cmds[0].Name != "RecordChargeNotMade" {
		t.Fatalf("commands %+v, want the give-up", gw.cmds)
	}
	if !why.Unknown || why.Attempts != 2 || why.Phase != "handling the response" {
		t.Fatalf("why %+v", why)
	}
	if k := strings.Join(gw.cmds[0].IdempotencyKeyParts, "|"); !strings.Contains(k, "give-up") {
		t.Fatalf("give-up key %q shares an answer's key", k)
	}
	if letters, _ := dead.DeadLetters(context.Background(), false); len(letters) != 1 {
		t.Fatalf("dead letters %d, want 1", len(letters))
	}
}

// A 5xx once, then an answer: the follow-up is the answer's, once.
func TestARetryableAnswerIsCalledAgain(t *testing.T) {
	third := &counted{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if third.hit(r.URL.Path) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	host := srv.Listener.Addr().String()
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	gw, why := &gateway{}, GiveUpReason{}
	c, err := New(Config{Name: "t", Rules: []Rule{giveUpRule(host, fiveHundredIsLater, &why)},
		Outbound: newTestOutbound(t, hostOnly(t, host)), Gateway: gw, DeadLetters: newTestDeadLetters(t),
		Outbox: newTestOutbox(t), Engine: emptyEngine(),
		Retry: RetryPolicy{MaxAttempts: 3, Backoff: time.Minute}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyAndRun(t, c, testEvent("order.Confirmed")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err := c.Worker().RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if third.n("/charge") != 2 || len(gw.cmds) != 1 || gw.cmds[0].Name != "RecordCharged" {
		t.Fatalf("calls %d, commands %+v", third.n("/charge"), gw.cmds)
	}
}

// A host the deployment does not allow: no call left, so the owner is told it
// was not made (not unknown).
func TestANotAllowedHostGivesUpAsNotMade(t *testing.T) {
	gw, why := &gateway{}, GiveUpReason{}
	c, err := New(Config{Name: "t", Rules: []Rule{giveUpRule("elsewhere.invalid", fiveHundredIsLater, &why)},
		Outbound: newTestOutbound(t, "example.invalid"), Gateway: gw, DeadLetters: newTestDeadLetters(t),
		Outbox: newTestOutbox(t), Engine: emptyEngine()})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyAndRun(t, c, testEvent("order.Confirmed")); err != nil {
		t.Fatal(err)
	}
	if len(gw.cmds) != 1 || why.Unknown || why.Attempts != 0 {
		t.Fatalf("commands %+v, why %+v", gw.cmds, why)
	}
}

// A Backfill rule on a consumer that has already run is refused: the engine
// never goes back below its checkpoint, so it would call nothing.
func TestBackfillOnAConsumerThatRanIsRefused(t *testing.T) {
	log := logWith(t, "order.Confirmed", 2)
	if err := log.SaveCheckpoint(context.Background(), "extcall:t", 2); err != nil {
		t.Fatal(err)
	}
	rule := twoFollowUps("example.invalid")
	rule.Backfill = true
	_, err := New(Config{Name: "t", Rules: []Rule{rule}, Outbound: newTestOutbound(t, "example.invalid"),
		Gateway: NewGatewayClient("http://unused.invalid", "tok", time.Second), DeadLetters: newTestDeadLetters(t),
		Outbox: newTestOutbox(t), Engine: consumers.NewEngine(log, nil)})
	if err == nil || !strings.Contains(err.Error(), "already run") {
		t.Fatalf("got %v", err)
	}
}

// savedGateway checks, at each dispatch, what the outbox holds for the entry.
type savedGateway struct {
	box  *outbox.Store
	seen []work
}

func (g *savedGateway) Dispatch(ctx context.Context, _ Command) error {
	ps, err := g.box.Pending(ctx)
	if err != nil || len(ps) != 1 {
		return fmt.Errorf("pending %d: %v", len(ps), err)
	}
	var w work
	if err := json.Unmarshal(ps[0].Payload, &w); err != nil {
		return err
	}
	g.seen = append(g.seen, w)
	return nil
}

// The answer's follow-ups, and a give-up's, are saved before the first is
// dispatched: a kill then never calls out again.
func TestSavedBeforeFollowUpsGo(t *testing.T) {
	for _, give := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if give {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}))
		host := srv.Listener.Addr().String()
		box := newTestOutbox(t)
		gw, why := &savedGateway{box: box}, GiveUpReason{}
		c, err := New(Config{Name: "t", Rules: []Rule{giveUpRule(host, fiveHundredIsLater, &why)},
			Outbound: newTestOutbound(t, hostOnly(t, host)), Gateway: gw, DeadLetters: newTestDeadLetters(t),
			Outbox: box, Engine: emptyEngine()})
		if err != nil {
			t.Fatal(err)
		}
		if err := applyAndRun(t, c, testEvent("order.Confirmed")); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if len(gw.seen) != 1 || !gw.seen[0].Called || gw.seen[0].GaveUp != give || len(gw.seen[0].FollowUps) != 1 {
			t.Fatalf("give-up %v: saved %+v", give, gw.seen)
		}
	}
}

// A Backfill put on a rule that has a start already is refused, not passed
// over: the start never moves, so nothing before it would ever be called.
func TestBackfillOnARuleWithAStartIsRefused(t *testing.T) {
	log := logWith(t, "order.Confirmed", 2)
	b := &outboxStore{newTestOutbox(t)}
	callerOn(t, log, b, false) // records the start at 2
	rule := twoFollowUps("example.invalid")
	rule.EventType, rule.Backfill = "order.Confirmed", true
	_, err := New(Config{Name: "t", Rules: []Rule{rule}, Outbound: newTestOutbound(t, "example.invalid"),
		Gateway: NewGatewayClient("http://unused.invalid", "tok", time.Second), DeadLetters: newTestDeadLetters(t),
		Outbox: b.s, Engine: consumers.NewEngine(log, nil)})
	if err == nil || !strings.Contains(err.Error(), "already starts after position 2") {
		t.Fatalf("got %v", err)
	}
}
