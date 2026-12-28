package queryroute_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/jamestryand/pocketcqrs/queryroute"
)

// sse reads one live stream's events.
type sse struct {
	t      *testing.T
	events chan [2]string // event name, data
	cancel context.CancelFunc
	status int
}

func openLive(t *testing.T, base, token, path string) *sse {
	t.Helper()
	return openLiveWith(t, base, token, http.MethodGet, path, "")
}

// openLiveWith opens a live route with any method and body (QUERY, v0.36.0).
func openLiveWith(t *testing.T, base, token, method, path, body string) *sse {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequestWithContext(ctx, method, base+path, rd)
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &sse{t: t, events: make(chan [2]string, 16), cancel: cancel, status: resp.StatusCode}
	t.Cleanup(func() { cancel(); resp.Body.Close() })
	go func() {
		defer close(s.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		var name, data string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "":
				if name != "" {
					s.events <- [2]string{name, data}
				}
				name, data = "", ""
			}
		}
	}()
	return s
}

// next waits for the stream's next event. The deadline only bounds a test
// that would otherwise hang; nothing here polls.
func (s *sse) next() (string, string) {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			return "", ""
		}
		return ev[0], ev[1]
	case <-time.After(10 * time.Second):
		s.t.Fatal("no event within 10s")
		return "", ""
	}
}

func viewKeys(t *testing.T, data string, key string) string {
	t.Helper()
	var p struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	var keys []string
	for _, it := range p.Items {
		keys = append(keys, it[key].(string))
	}
	return strings.Join(keys, ",")
}

// The live route sends the read route's own result for the viewer (the same
// access rules), then a new one when the collection changes, after the
// write commits, and only when the viewer's result changed.
func TestLiveRouteSendsTheViewersResultAndChanges(t *testing.T) {
	srv, app, tokens := accessFixture(t, tickets)
	live := openLive(t, srv.URL, tokens["a2"], queryroute.PathPrefix+"tickets/live")
	if live.status != http.StatusOK {
		t.Fatalf("live route: %d", live.status)
	}
	if name, data := live.next(); name != "view" || viewKeys(t, data, "ticketId") != "t2" {
		t.Fatalf("first push is the viewer's own result: %s %s", name, data)
	}

	col, _ := app.FindCollectionByNameOrId("tickets")
	save := func(ticket, agent string) {
		rec := core.NewRecord(col)
		rec.Set("ticketId", ticket)
		rec.Set("agentId", agent)
		rec.Set("teamId", "g2")
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	save("t5", "a3") // someone else's: a2's result is unchanged, nothing is pushed
	save("t6", "a2") // a2's own
	if name, data := live.next(); name != "view" || viewKeys(t, data, "ticketId") != "t2,t6" {
		t.Fatalf("the next push is the changed result, not a repeat: %s %s", name, data)
	}
}

// The server gives an answer only so long to be written (PocketBase: five minutes). A live view goes on for as long as it is watched.
func TestLiveRouteOutlivesTheServersTimeLimit(t *testing.T) {
	srv, _, tokens := accessFixture(t, tickets)
	srv.Config.WriteTimeout = time.Nanosecond // over before anything is sent
	live := openLive(t, srv.URL, tokens["a2"], queryroute.PathPrefix+"tickets/live")
	if name, data := live.next(); name != "view" || viewKeys(t, data, "ticketId") != "t2" {
		t.Fatalf("past the limit: %q %s", name, data)
	}
}

// QUERY (v0.36.0) follows the same view with its terms in the body: the first push, then each change that commits.
func TestLiveRouteByQueryFollowsChanges(t *testing.T) {
	srv, app, tokens := accessFixture(t, tickets)
	live := openLiveWith(t, srv.URL, tokens["a2"], queryroute.MethodQuery, queryroute.PathPrefix+"tickets/live",
		`{"ticketId":"t6"}`)
	if live.status != http.StatusOK {
		t.Fatalf("QUERY live route: %d", live.status)
	}
	if name, data := live.next(); name != "view" || viewKeys(t, data, "ticketId") != "" {
		t.Fatalf("first push: nothing matches yet: %s %s", name, data)
	}
	col, _ := app.FindCollectionByNameOrId("tickets")
	rec := core.NewRecord(col)
	rec.Set("ticketId", "t6")
	rec.Set("agentId", "a2")
	rec.Set("teamId", "g2")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	if name, data := live.next(); name != "view" || viewKeys(t, data, "ticketId") != "t6" {
		t.Fatalf("the change is pushed, through the terms in the body: %s %s", name, data)
	}
}

// A caller the read route refuses is refused here too, before any stream.
func TestLiveRouteRefusesWhoTheReadRouteRefuses(t *testing.T) {
	srv, _, tokens := accessFixture(t, tickets)
	if live := openLive(t, srv.URL, tokens["nobody"], queryroute.PathPrefix+"tickets/live"); live.status != http.StatusForbidden {
		t.Fatalf("want 403, got %d", live.status)
	}
	if live := openLive(t, srv.URL, "", queryroute.PathPrefix+"tickets/live"); live.status == http.StatusOK {
		t.Fatalf("an anonymous caller must not get a stream")
	}
}

// Erasure changes no row (the ciphertext stays), so the record hooks don't
// fire; the reveal cache marking the subject erased pushes the redacted
// result instead.
func TestLiveRoutePushesTheRedactedResultOnErasure(t *testing.T) {
	f := setup(t, nil, nil)
	live := openLive(t, f.srv.URL, f.tokens["alice"], queryroute.PathPrefix+"customers/live")
	if live.status != http.StatusOK {
		t.Fatalf("live route: %d", live.status)
	}
	if _, data := live.next(); !strings.Contains(data, "alice@example.com") {
		t.Fatalf("first push reveals alice's own email: %s", data)
	}
	_ = f.kms.DestroyKey(context.Background(), "c1")
	f.cache.MarkErased("c1")
	if _, data := live.next(); strings.Contains(data, "alice@example.com") || !strings.Contains(data, `"$redacted":true`) {
		t.Fatalf("after erasure the push is redacted: %s", data)
	}
}

// The stream ends when the viewer's token expires, with an `expired` event.
func TestLiveRouteEndsWhenTheTokenExpires(t *testing.T) {
	srv, app, _ := accessFixture(t, tickets)
	people, _ := app.FindCollectionByNameOrId("people")
	rec := core.NewRecord(people)
	rec.SetEmail("brief@people.test")
	rec.SetPassword("1234567890")
	rec.Set("role", "supervisor")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "Bearer ", "bearer "} { // PocketBase takes each
		token, err := rec.NewStaticAuthToken(2 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		live := openLive(t, srv.URL, prefix+token, queryroute.PathPrefix+"tickets/live")
		if name, _ := live.next(); name != "view" {
			t.Fatalf("first event: %s", name)
		}
		if name, _ := live.next(); name != "expired" {
			t.Fatalf("want expired, got %q", name)
		}
		if name, _ := live.next(); name != "" {
			t.Fatalf("the stream must end after expired, got %q", name)
		}
	}
}
