package functions

import (
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/cmdauth"
)

const requestLine = "//@request OpenTicket {\"id\":\"ticketId\",\"needs\":[\"ticketId\"]}"

func requestDecider(line string) string {
	return strings.Replace(authorizeDecider, "//@authorize OpenTicket {\"RequiredRole\":[\"operator\"]}", line, 1)
}

func TestRequestDirectiveLoads(t *testing.T) {
	dir := t.TempDir()
	writeFn(t, dir, "ticket.js", requestDecider(requestLine))
	loaded, err := LoadDir(NewGojaRuntime(nil), nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	got := CommandRequests(map[string]*DeciderSpec{"ticket": loaded.Deciders[0]})
	r, ok := got[cmdauth.Key{Aggregate: "ticket", Command: "OpenTicket"}]
	if len(got) != 1 || !ok || r.ID != "ticketId" || len(r.Needs) != 1 {
		t.Fatalf("got %#v", got)
	}
}

// Malformed is refused, never dropped, as //@authorize is.
func TestRequestDirectiveRefusals(t *testing.T) {
	for want, line := range map[string]string{
		"wants: request":     "//@request OpenTicket",
		"unknown field":      `//@request OpenTicket {"need":["ticketId"]}`,
		"asks for nothing":   `//@request OpenTicket {}`,
		"not in //@commands": `//@request ReopenTicket {"needs":["ticketId"]}`,
		"declared twice":     requestLine + "\n" + requestLine,
	} {
		dir := t.TempDir()
		writeFn(t, dir, "ticket.js", requestDecider(line))
		if _, err := LoadDir(NewGojaRuntime(nil), nil, dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error containing %q, got %v", line, want, err)
		}
	}
}
