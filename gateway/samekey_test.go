package gateway_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/gateway"
	"github.com/jamestryand/pocketcqrs/idempotency"
)

// Two requests under one key at the same moment are answered one after the
// other: the second finds what the first left. Each is held where it is about to be decided
// until the other is there too, or 300 ms have shown that it is not coming.
func TestTwoRequestsUnderOneKeyAtTheSameMoment(t *testing.T) {
	for _, c := range []struct {
		name, first, second string
		statuses            [2]int
	}{
		{"another request is refused, and applies nothing", "t1", "t2", [2]int{http.StatusOK, http.StatusUnprocessableEntity}},
		{"the same request reads the first one's answer", "t1", "t1", [2]int{http.StatusOK, http.StatusOK}},
	} {
		t.Run(c.name, func(t *testing.T) {
			idem, err := idempotency.Open(filepath.Join(t.TempDir(), "idempotency.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { idem.Close() })
			store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			deciding := make(chan struct{}, 2)
			both := make(chan struct{})
			srv := newTestGatewayWithConfig(t, store, gateway.Config{AllowAnonymous: true, Idempotency: idem,
				Request: func(_, _, _ string, _ []byte) string {
					deciding <- struct{}{}
					if len(deciding) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-time.After(300 * time.Millisecond):
					}
					return ""
				}})
			type answer struct {
				status int
				body   string
			}
			key := map[string]string{"Idempotency-Key": "one-key"}
			answers := make(chan answer, 2)
			for _, id := range []string{c.first, c.second} {
				go func() {
					status, body := postCreateWithHeaders(t, srv, id, key)
					answers <- answer{status, body}
				}()
			}
			a, b := <-answers, <-answers
			if a.status > b.status {
				a, b = b, a
			}
			if a.status != c.statuses[0] || b.status != c.statuses[1] {
				t.Fatalf("answered %d and %d, want %v: %s %s", a.status, b.status, c.statuses, a.body, b.body)
			}
			if c.first == c.second && a.body != b.body {
				t.Fatalf("two answers: %s %s", a.body, b.body)
			}
			if head, err := store.MaxPosition(t.Context()); err != nil || head != 1 {
				t.Fatalf("%d events stored, want 1 (%v)", head, err)
			}
		})
	}
}

// A key whose first request was refused is free for the next: only what was
// applied is held against it, as before.
func TestAKeyIsFreeAfterARefusal(t *testing.T) {
	idem, err := idempotency.Open(filepath.Join(t.TempDir(), "idempotency.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idem.Close() })
	srv := newTestGateway(t, idem)
	postCreate(t, srv, "") // t1 is there
	if status, body := postCreate(t, srv, "k"); status != http.StatusBadRequest {
		t.Fatalf("got %d %s", status, body)
	}
	if status, body := postCreateWithHeaders(t, srv, "t9", map[string]string{"Idempotency-Key": "k"}); status != http.StatusOK {
		t.Fatalf("got %d %s", status, body)
	}
}
