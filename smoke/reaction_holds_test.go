//go:build smoke

package smoke

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// v0.42.0, on a real server (the venture hub's QUESTIONS GO1 (b) and GP1 (b)):
// a grant that fails is retried; the refund's revoke, made by another reactor
// loaded before it, waits; another buyer's grant goes on meanwhile; mended,
// the grant and then the revoke apply. Nothing becomes a dead letter.
func TestARevokeNeverOvertakesItsGrantOnARealServer(t *testing.T) {
	entitlement := func(poisoned string) string {
		return `//@trigger decider entitlement
//@handles Granted Revoked Poisoned
function initialState() { return { live: false }; }
function decide(command, state) {
  if (command.name === 'Poison') { return [{ type: 'Poisoned', data: {} }]; }
  if (command.name === 'Revoke' && !state.live) { throw 'entitlement does not exist'; }
  return [{ type: command.name === 'Grant' ? 'Granted' : 'Revoked', data: {} }];
}
function evolve(state, event) {
  if (event.type === 'Poisoned') { ` + poisoned + ` }
  return { live: event.type === 'Granted' };
}
`
	}
	reactor := func(event, command string) string {
		return "//@trigger reactor " + event + "\n//@dispatches entitlement/" + command +
			"\nfunction reactTo(event) { return [{ aggregate: 'entitlement', id: event.aggregateId, command: '" + command + "', payload: {} }]; }\n"
	}
	h := startBackendFlags(t, map[string]string{
		"entitlement.js": entitlement("throw new Error('cannot fold Poisoned');"),
		"purchase.js": `//@trigger decider purchase
//@handles Paid Refunded
function initialState() { return {}; }
function decide(command, state) { return [{ type: command.name === 'Pay' ? 'Paid' : 'Refunded', data: {} }]; }
function evolve(state, event) { return state; }
`,
		"arevoke.js": reactor("Refunded", "Revoke"),
		"grant.js":   reactor("Paid", "Grant"),
	}, "--cqrsReactionRetryFor", "10m")
	stream := func(id string) string {
		var feed struct {
			Events []struct {
				Type string `json:"type"`
			} `json:"events"`
		}
		h.apiOK(http.MethodGet, "/api/cqrs/events?aggregate=entitlement&aggregateId="+id, nil, &feed)
		var got []string
		for _, e := range feed.Events {
			got = append(got, e.Type)
		}
		return strings.Join(got, ",")
	}

	h.command("entitlement", "b1", "Poison", map[string]string{})
	h.command("purchase", "b1", "Pay", map[string]string{})
	h.command("purchase", "b1", "Refund", map[string]string{})
	h.command("purchase", "b2", "Pay", map[string]string{})
	eventually(t, "another buyer's grant applied while the first is retried", func() bool { return stream("b2") == "Granted" })
	if got := stream("b1"); got != "Poisoned" {
		t.Fatalf("b1's grant fails, its revoke waits: %s", got)
	}

	h.setMode("maintenance")
	h.apiOK(http.MethodPut, "/api/cqrs/admin/functions/entitlement.js", jsonBody(map[string]string{"source": entitlement("return { live: false };")}), nil)
	h.reload()
	h.setMode("running")
	eventually(t, "mended, the grant then the revoke", func() bool { return stream("b1") == "Poisoned,Granted,Revoked" })
	var letters struct {
		DeadLetters []json.RawMessage `json:"deadLetters"`
	}
	h.apiOK(http.MethodGet, "/api/cqrs/deadletters", nil, &letters)
	if len(letters.DeadLetters) != 0 {
		t.Fatalf("nothing for a person to do: %s", letters.DeadLetters)
	}
}

// v0.41.0, on a real server (the venture hub's QUESTIONS GM1 and GM4 (b)): a
// reaction that keeps failing is kept as a dead letter after
// --cqrsReactionRetryFor, holding its target stream; a later reaction to the
// same stream is kept behind it, naming it; a reaction to another stream goes
// on; replaying the later one first is refused; once the cause is mended,
// replaying all of them applies them in their order. This is also what shows
// the host's wiring: without Engine.DeadLetters, the first reaction would be
// retried for ever and nothing would be kept.
func TestAFailingReactionHoldsItsStreamOnARealServer(t *testing.T) {
	const grantV1 = `//@trigger decider grant
//@handles Granted Poisoned
function initialState() { return {}; }
function decide(command, state) {
  if (command.name === 'Poison') { return [{ type: 'Poisoned', data: {} }]; }
  return [{ type: 'Granted', data: { purchaseId: command.payload.purchaseId } }];
}
function evolve(state, event) {
  if (event.type === 'Poisoned') { throw new Error('cannot fold Poisoned'); }
  return state;
}
`
	const grantV2 = `//@trigger decider grant
//@handles Granted Poisoned
function initialState() { return {}; }
function decide(command, state) {
  if (command.name === 'Poison') { return [{ type: 'Poisoned', data: {} }]; }
  return [{ type: 'Granted', data: { purchaseId: command.payload.purchaseId } }];
}
function evolve(state, event) { return state; }
`
	h := startBackendFlags(t, map[string]string{
		"grant.js": grantV1,
		"purchase.js": `//@trigger decider purchase
//@handles PurchaseRecorded
function initialState() { return {}; }
function decide(command, state) {
  return [{ type: 'PurchaseRecorded', data: { grantId: command.payload.grantId, purchaseId: command.payload.purchaseId } }];
}
function evolve(state, event) { return state; }
`,
		"offer.js": `//@trigger reactor PurchaseRecorded
//@dispatches grant/Grant
function reactTo(event) {
  return [{ aggregate: 'grant', id: event.data.grantId, command: 'Grant', payload: { purchaseId: event.data.purchaseId } }];
}
`,
	}, "--cqrsReactionRetryFor", "2s")

	type letter struct {
		ID       int64  `json:"id"`
		Consumer string `json:"consumer"`
		EventPos int64  `json:"eventPos"`
		Error    string `json:"error"`
		Attempts int64  `json:"attempts"`
		Holds    []struct {
			Aggregate string `json:"aggregate"`
			ID        string `json:"id"`
		} `json:"holds"`
	}
	pending := func() []letter {
		var out struct {
			DeadLetters []letter `json:"deadLetters"`
		}
		h.apiOK(http.MethodGet, "/api/cqrs/deadletters", nil, &out)
		return out.DeadLetters
	}
	stream := func(id string) []string {
		var feed struct {
			Events []struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			} `json:"events"`
		}
		h.apiOK(http.MethodGet, "/api/cqrs/events?aggregate=grant&aggregateId="+id, nil, &feed)
		var got []string
		for _, e := range feed.Events {
			var d struct {
				PurchaseID string `json:"purchaseId"`
			}
			_ = json.Unmarshal(e.Data, &d)
			got = append(got, strings.TrimSpace(e.Type+" "+d.PurchaseID))
		}
		return got
	}

	// g1's history can no longer be folded by this code: every reaction to it fails, and is not a refusal
	h.command("grant", "g1", "Poison", map[string]string{})
	h.command("purchase", "p1", "Record", map[string]string{"grantId": "g1", "purchaseId": "p1"})
	eventually(t, "the failing reaction kept as a dead letter after its retry time", func() bool { return len(pending()) == 1 })
	first := pending()[0]
	if first.Consumer != "fn-reactor:offer" || len(first.Holds) != 1 || first.Holds[0].Aggregate != "grant" || first.Holds[0].ID != "g1" {
		t.Fatalf("the letter holds grant/g1: %+v", first)
	}

	h.command("purchase", "p2", "Record", map[string]string{"grantId": "g1", "purchaseId": "p2"})
	h.command("purchase", "p3", "Record", map[string]string{"grantId": "g2", "purchaseId": "p3"})
	eventually(t, "the later reaction to g1 kept behind the first, and g2's applied", func() bool {
		return len(pending()) == 2 && strings.Join(stream("g2"), ",") == "Granted p3"
	})
	behind := pending()[1]
	if behind.EventPos <= first.EventPos || !strings.Contains(behind.Error, fmt.Sprintf("#%d", first.ID)) {
		t.Fatalf("the later reaction names the letter it waits behind: %+v", behind)
	}

	// replayed out of order, it is refused, naming the one to replay first
	var res struct {
		Resolved bool   `json:"resolved"`
		Error    string `json:"error"`
	}
	h.apiOK(http.MethodPost, fmt.Sprintf("/api/cqrs/deadletters/%d/retry", behind.ID), nil, &res)
	if res.Resolved || !strings.Contains(res.Error, fmt.Sprintf("#%d", first.ID)) {
		t.Fatalf("a replay before the letter ahead: %+v", res)
	}

	// mended: the decider can fold g1 again; replaying all applies both, in order
	h.setMode("maintenance")
	h.apiOK(http.MethodPut, "/api/cqrs/admin/functions/grant.js", jsonBody(map[string]string{"source": grantV2}), nil)
	h.reload()
	h.setMode("running")
	var all struct {
		Results []struct {
			ID       int64  `json:"id"`
			Resolved bool   `json:"resolved"`
			Error    string `json:"error"`
		} `json:"results"`
	}
	h.apiOK(http.MethodPost, "/api/cqrs/deadletters/retry", nil, &all)
	if len(all.Results) != 2 || all.Results[0].ID != first.ID || !all.Results[0].Resolved || !all.Results[1].Resolved {
		t.Fatalf("both replayed, the earlier first: %+v", all.Results)
	}
	if got := strings.Join(stream("g1"), ","); got != "Poisoned,Granted p1,Granted p2" {
		t.Fatalf("g1's reactions in their order: %s", got)
	}
	if n := len(pending()); n != 0 {
		t.Fatalf("nothing pending: %d", n)
	}
}
