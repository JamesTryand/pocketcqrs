package reactors

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

// The venture hub's QUESTIONS GO1 (b), 2026-12-22: reactions bound for one
// stream run in the order of their events, whichever reactor makes them. The
// shape is commerce's: one reactor grants an entitlement when a purchase is
// paid, another revokes it when the purchase is refunded, and a revoke of an
// entitlement not there yet is refused, for good.

// entitlements is the target: Grant creates one, Revoke refuses one that does
// not exist. A stream in down fails for a reason that is not a refusal.
type entitlements struct {
	live map[string]bool
	down map[string]bool
	log  []string
}

func newEntitlements() *entitlements {
	return &entitlements{live: map[string]bool{}, down: map[string]bool{}}
}

func (d *entitlements) HandleWithMeta(_ context.Context, _, id string, cmd decider.Command, _ map[string]any) ([]events.Event, error) {
	if d.down[id] {
		return nil, errors.New("the store is down")
	}
	if cmd.Name == "Revoke" && !d.live[id] {
		d.log = append(d.log, "refused Revoke "+id)
		return nil, &decider.RejectionError{Err: errors.New("entitlement does not exist")}
	}
	d.live[id] = cmd.Name == "Grant"
	d.log = append(d.log, cmd.Name+" "+id)
	return nil, nil
}

func command(name, id string) []Reaction {
	return []Reaction{{Aggregate: "entitlement", ID: id, Command: decider.Command{Name: name, Payload: json.RawMessage(`{}`)}}}
}

func orderEngine(store *events.Store, d Dispatcher, reactors ...Reactor) *consumers.Engine {
	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	for _, r := range reactors {
		engine.Register(through(r, d))
	}
	return engine
}

// unreadable is entitlements whose applied check fails for the streams listed.
type unreadable struct {
	*entitlements
	blind map[string]bool
}

func (d *unreadable) CommandApplied(_ context.Context, _, id, _ string, _ int64) (bool, error) {
	if d.blind[id] {
		return false, errors.New("the log cannot be read")
	}
	return false, nil
}

// Every way a reaction can fail names its stream: one whose applied check
// fails holds it too, for its own reactor's later reactions as for others'.
func TestAFailedAppliedCheckHoldsTheStream(t *testing.T) {
	store := holdsStore(t, 2)
	d := &unreadable{newEntitlements(), map[string]bool{"e1": true}}
	engine := orderEngine(store, d, fixed{name: "both", at: map[int64][]Reaction{1: command("Grant", "e1")}})
	_ = engine.RunOnce(context.Background())
	d.blind = nil // it can be read again before the grant's next try
	engine.Register(through(fixed{name: "revoke", at: map[int64][]Reaction{2: command("Revoke", "e1")}}, d))
	_ = engine.RunOnce(context.Background())
	wantNoOvertaking(t, d.entitlements)
}

func wantNoOvertaking(t *testing.T, d *entitlements) {
	t.Helper()
	for _, l := range d.log {
		if strings.HasPrefix(l, "refused") {
			t.Fatalf("the revoke overtook its grant and was dropped: %v", d.log)
		}
	}
}

// Both events arrive in one pass, and the revoking reactor is registered first.
func TestAReactionWaitsItsTurnWhenBothEventsArriveInOnePass(t *testing.T) {
	store := holdsStore(t, 2)
	d := newEntitlements()
	engine := orderEngine(store, d,
		fixed{name: "revoke", at: map[int64][]Reaction{2: command("Revoke", "e1")}},
		fixed{name: "grant", at: map[int64][]Reaction{1: command("Grant", "e1")}})
	if err := engine.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantNoOvertaking(t, d)
	if got := strings.Join(d.log, ","); got != "Grant e1,Revoke e1" {
		t.Fatalf("granted, then revoked: %v", got)
	}
}

// The granting reactor is still retrying an earlier event, another buyer's,
// when the refund arrives.
func TestAReactionDoesNotOvertakeAReactorStillRetryingAnEarlierEvent(t *testing.T) {
	store := holdsStore(t, 3)
	d := newEntitlements()
	d.down["e0"] = true
	engine := orderEngine(store, d,
		fixed{name: "grant", at: map[int64][]Reaction{1: command("Grant", "e0"), 2: command("Grant", "e1")}},
		fixed{name: "revoke", at: map[int64][]Reaction{3: command("Revoke", "e1")}})
	_ = engine.RunOnce(context.Background()) // e0's grant fails and is retried
	wantNoOvertaking(t, d)
}

// The grant itself is being retried when the process restarts.
func TestAReactionKeepsItsPlaceAcrossARestart(t *testing.T) {
	store := holdsStore(t, 2)
	d := newEntitlements()
	d.down["e1"] = true
	grant := fixed{name: "grant", at: map[int64][]Reaction{1: command("Grant", "e1")}}
	_ = orderEngine(store, d, grant).RunOnce(context.Background()) // fails and is retried
	delete(d.down, "e1")
	engine := orderEngine(store, d, fixed{name: "revoke", at: map[int64][]Reaction{2: command("Revoke", "e1")}}, grant)
	_ = engine.RunOnce(context.Background())
	wantNoOvertaking(t, d)
}
