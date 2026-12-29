package gateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"

	"github.com/jamestryand/pocketcqrs/cmdauth"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/gateway"
	"github.com/jamestryand/pocketcqrs/idempotency"
)

func sendCreate(t *testing.T, srv *httptest.Server, id, key, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/cqrs/task/"+id+"/Create", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// A request its command's document does not allow is 400 and records nothing,
// whoever sends it: the check is not a permission.
func TestAnIncompleteOrMisdirectedRequestRecordsNothing(t *testing.T) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	needs := cmdauth.Request{ID: "taskId", Needs: []string{"taskId", "title"}}
	srv := newTestGatewayWithConfig(t, store, gateway.Config{
		AllowAnonymous: true,
		Request: func(aggregate, command, id string, payload []byte) string {
			if aggregate != "task" || command != "Create" {
				t.Errorf("asked about %s %s", aggregate, command)
			}
			return needs.Refusal(id, payload)
		},
	})
	for body, want := range map[string]string{
		`{"taskId":"t1"}`:             `is missing \"title\"`,
		`{"title":"x"}`:               `is missing \"taskId\"`,
		`{"taskId":"t2","title":"x"}`: "is not the id it was sent to",
	} {
		status, got := sendCreate(t, srv, "t1", "", body)
		if status != http.StatusBadRequest || !strings.Contains(got, want) {
			t.Errorf("%s: %d %s", body, status, got)
		}
	}
	for _, id := range []string{"t1", "t2"} {
		if evs, err := store.LoadStream(t.Context(), "task", id); err != nil || len(evs) != 0 {
			t.Fatalf("a refused request left %d events on %s (%v)", len(evs), id, err)
		}
	}
	if status, got := sendCreate(t, srv, "t1", "", `{"taskId":"t1","title":"x"}`); status != http.StatusOK {
		t.Fatalf("a whole request: %d %s", status, got)
	}
}

// Who may send it is answered first (a stranger learns nothing about a
// command), and an answer already given is given again: what was accepted
// before a command came to need more stays accepted.
func TestARequestIsCheckedAfterPermissionAndAReplay(t *testing.T) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	idem, err := idempotency.Open(filepath.Join(t.TempDir(), "idem.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idem.Close() })
	may, refusal := true, ""
	srv := newTestGatewayWithConfig(t, store, gateway.Config{
		AllowAnonymous: true, Idempotency: idem,
		Authorize: func(*core.RequestEvent, string, string, string, []byte) (bool, error) { return may, nil },
		Request:   func(string, string, string, []byte) string { return refusal },
	})
	const body = `{"title":"x"}`
	if status, got := sendCreate(t, srv, "t1", "k1", body); status != http.StatusOK {
		t.Fatalf("%d %s", status, got)
	}
	refusal = "the command is missing something"
	if status, got := sendCreate(t, srv, "t1", "k1", body); status != http.StatusOK {
		t.Fatalf("the same request again under its key: %d %s", status, got)
	}
	if status, _ := sendCreate(t, srv, "t2", "k2", body); status != http.StatusBadRequest {
		t.Fatalf("a new request: %d", status)
	}
	may = false
	if status, _ := sendCreate(t, srv, "t2", "k2", body); status != http.StatusForbidden {
		t.Fatalf("a caller who may not send it: %d", status)
	}
}

// What an outside caller's answer tells of has happened already, and nobody is
// there to be refused: it is decided as it comes.
func TestTheAnswerOfACallOutIsNotCheckedOverHTTP(t *testing.T) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv, app := newTestGatewayWithConfigAndApp(t, store, gateway.Config{
		ExternalCallerCollection: "service_accounts",
		Request:                  func(string, string, string, []byte) string { return "the command is missing something" },
	})
	_, caller := newAuthRecord(t, app, "service_accounts", "orders-sync")
	_, person := newAuthRecord(t, app, "users", "alice")
	for want, token := range map[int]string{http.StatusOK: caller, http.StatusBadRequest: person} {
		if status, body := postCreateWithHeaders(t, srv, "t1", map[string]string{"Authorization": "Bearer " + token}); status != want {
			t.Errorf("got %d, want %d: %s", status, want, body)
		}
	}
}
