package events

import (
	"path/filepath"
	"strings"
	"testing"
)

// Asking which stream continues another runs inside the append, so it must
// use its index and never read the log.
func TestContinuedByUsesItsIndex(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id, parent, unused int
	var plan string
	if err := s.db.QueryRow("EXPLAIN QUERY PLAN "+continuedBySQL, "a", "b").Scan(&id, &parent, &unused, &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "idx_events_continues") {
		t.Fatalf("the plan is %q", plan)
	}
}
