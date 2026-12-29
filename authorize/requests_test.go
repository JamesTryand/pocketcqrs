package authorize

import (
	"testing"

	"github.com/jamestryand/pocketcqrs/cmdauth"
)

// The document's rule holds however the caller spells the command, as its
// permission does, and a command no document names is not checked.
func TestRequestsAreCheckedWhateverTheSpelling(t *testing.T) {
	live := &cmdauth.Live{}
	live.SetRequests(map[Key]cmdauth.Request{{Aggregate: "ticket", Command: "OpenTicket"}: {ID: "ticketId", Needs: []string{"ticketId"}}})
	check := Requests(live, map[Key]cmdauth.Request{{Aggregate: "team", Command: "AddMember"}: {Needs: []string{"memberId"}}})
	for _, c := range []struct {
		aggregate, command, body string
		refused                  bool
	}{
		{"ticket", "OpenTicket", "{}", true},
		{"ticket", "openticket", "{}", true},
		{"ticket", "OpenTicket", `{"ticketId":"t1"}`, false},
		{"team", "AddMember", "{}", true},
		{"team", "addMember", "{}", true},
		{"ticket", "Unheard", "{}", false},
	} {
		if got := check(c.aggregate, c.command, "t1", []byte(c.body)); (got != "") != c.refused {
			t.Errorf("%s %s %s: %q", c.aggregate, c.command, c.body, got)
		}
	}
	// a reload changes it with the code that decides
	live.SetRequests(nil)
	if got := check("ticket", "OpenTicket", "t1", []byte("{}")); got != "" {
		t.Errorf("after the reload: %q", got)
	}
}
