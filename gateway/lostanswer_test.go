package gateway_test

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jamestryand/pocketcqrs/idempotency"
)

// loseSaves makes every save of an answer fail from now on, as a backend
// that dies between the append and the save does, or a caller gone before
// the save: the command is applied and its answer is never recorded. The
// lookup still works, so the request is decided.
func loseSaves(t *testing.T, idemPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+idemPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER lose_save BEFORE INSERT ON idempotency_keys
		BEGIN SELECT RAISE(ABORT, 'the answer was lost'); END`); err != nil {
		t.Fatal(err)
	}
}

// keepSaves undoes loseSaves: answers are saved again, as after a restart.
func keepSaves(t *testing.T, idemPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+idemPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DROP TRIGGER lose_save`); err != nil {
		t.Fatal(err)
	}
}

// savedAnswers counts the answers the idempotency store holds.
func savedAnswers(t *testing.T, idemPath string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+idemPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM idempotency_keys`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// G7 at the set point: the command applied, its answer not saved. A retry
// under the same key is answered from the log, the first 200 verbatim, and
// nothing is decided again (before v0.38.0 it was decided again, and Grant
// refused its own repeat as already-exists). The log carries a hash, never
// the caller's key.
func TestContractAnswersFromTheLogWhenTheAnswerWasLost(t *testing.T) {
	p := newProbe(t, true)
	loseSaves(t, p.idemPath)
	const key = "caller-key-7"
	first := p.post("entitlement/e1/Grant", `{}`, "Idempotency-Key", key)
	accepted(t, first)
	again := p.post("entitlement/e1/Grant", `{}`, "Idempotency-Key", key)
	accepted(t, again)
	if !bytes.Equal(first.body, again.body) {
		t.Fatalf("G7: the retry must be the first 200 verbatim:\n first %s\n again %s", first.body, again.body)
	}
	if n := streamLen(t, p, "e1"); n != 1 {
		t.Fatalf("G7: the retry must not decide again, the stream has %d events", n)
	}
	s, err := p.store.LoadStream(context.Background(), "entitlement", "e1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(s[0].Metadata), key) {
		t.Fatalf("the log must not carry the caller's key: %s", s[0].Metadata)
	}
	// the same key on a different request is not this one: decided as itself
	// (its saved record, which would have said 422, was lost too)
	other := p.post("entitlement/e1/Renew", `{"x":1}`, "Idempotency-Key", key)
	accepted(t, other)
	if bytes.Equal(other.body, first.body) || streamLen(t, p, "e1") != 2 {
		t.Fatalf("a different request under the same key must be decided, not replayed: %s", other.body)
	}
	// once answers can be saved again, the answer read from the log is saved,
	// so the next retry is answered from the saved answer (the v0.38.0
	// retrospective, change 6: the test showed the log read, never the save)
	keepSaves(t, p.idemPath)
	if n := savedAnswers(t, p.idemPath); n != 0 {
		t.Fatalf("no answer was saved while saves failed, yet %d are", n)
	}
	fromLog := p.post("entitlement/e1/Grant", `{}`, "Idempotency-Key", key)
	accepted(t, fromLog)
	if n := savedAnswers(t, p.idemPath); n != 1 {
		t.Fatalf("the answer read from the log must be saved: %d saved", n)
	}
	fromSaved := p.post("entitlement/e1/Grant", `{}`, "Idempotency-Key", key)
	accepted(t, fromSaved)
	if !bytes.Equal(fromLog.body, first.body) || !bytes.Equal(fromSaved.body, first.body) || streamLen(t, p, "e1") != 2 {
		t.Fatalf("each retry must be the first 200 verbatim, deciding nothing:\n first %s\n log   %s\n saved %s",
			first.body, fromLog.body, fromSaved.body)
	}
}

// The same through the batching writer, whose commit stamps its own
// commandId: the key's hash still reaches the event.
func TestBatchingAnswersFromTheLogWhenTheAnswerWasLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idempotency.db")
	idem, err := idempotency.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idem.Close() })
	loseSaves(t, path)
	srv, writer := newTestGatewayWithBatching(t, 5*time.Second, idem)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer.Start(ctx)

	status1, body1 := postCreate(t, srv, "key-1")
	if status1 != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", status1, body1)
	}
	status2, body2 := postCreate(t, srv, "key-1")
	if status2 != http.StatusOK || body1 != body2 {
		t.Fatalf("the retry must be the first 200 verbatim, got %d:\n first:  %s\n second: %s", status2, body1, body2)
	}
}
