package gatewayclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDispatch_IdempotencyKeyIsDeterministic(t *testing.T) {
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", 2*time.Second)
	cmd := Command{
		Aggregate: "task", ID: "t1", Name: "CreateTask",
		Payload:             json.RawMessage(`{}`),
		IdempotencyKeyParts: []string{"extcall:x", "ev-1", "0"},
	}

	if _, err := c.Dispatch(context.Background(), cmd); err != nil {
		t.Fatalf("first Dispatch: %v", err)
	}
	if _, err := c.Dispatch(context.Background(), cmd); err != nil {
		t.Fatalf("second Dispatch: %v", err)
	}

	if len(keys) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(keys))
	}
	if keys[0] == "" {
		t.Fatal("expected a non-empty Idempotency-Key")
	}
	if keys[0] != keys[1] {
		t.Errorf("expected the same IdempotencyKeyParts to produce the same key, got %q and %q", keys[0], keys[1])
	}
}

func TestDispatch_DifferentPartsProduceDifferentKeys(t *testing.T) {
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", 2*time.Second)
	base := Command{Aggregate: "task", ID: "t1", Name: "CreateTask", Payload: json.RawMessage(`{}`)}

	a := base
	a.IdempotencyKeyParts = []string{"extcall:x", "ev-1", "0"}
	b := base
	b.IdempotencyKeyParts = []string{"extcall:x", "ev-2", "0"}

	if _, err := c.Dispatch(context.Background(), a); err != nil {
		t.Fatalf("Dispatch a: %v", err)
	}
	if _, err := c.Dispatch(context.Background(), b); err != nil {
		t.Fatalf("Dispatch b: %v", err)
	}
	if keys[0] == keys[1] {
		t.Errorf("expected different IdempotencyKeyParts to produce different keys, both were %q", keys[0])
	}
}

func TestDispatch_SetsCausationAndCorrelationHeadersOnlyWhenNonEmpty(t *testing.T) {
	var causation, correlation string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		causation = r.Header.Get("Causation-Id")
		correlation = r.Header.Get("Correlation-Id")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok", 2*time.Second)

	if _, err := c.Dispatch(context.Background(), Command{
		Aggregate: "task", ID: "t1", Name: "CreateTask", Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("Dispatch without ids: %v", err)
	}
	if causation != "" || correlation != "" {
		t.Fatalf("expected no headers when ids are empty, got Causation-Id=%q Correlation-Id=%q", causation, correlation)
	}

	if _, err := c.Dispatch(context.Background(), Command{
		Aggregate: "task", ID: "t1", Name: "CreateTask", Payload: json.RawMessage(`{}`),
		CausationID: "ev-1", CorrelationID: "root-1",
	}); err != nil {
		t.Fatalf("Dispatch with ids: %v", err)
	}
	if causation != "ev-1" || correlation != "root-1" {
		t.Fatalf("expected Causation-Id=ev-1 Correlation-Id=root-1, got Causation-Id=%q Correlation-Id=%q", causation, correlation)
	}
}

func TestDispatch_NonOKStatusReturnsErrStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"concurrency conflict"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", 2*time.Second)
	_, err := c.Dispatch(context.Background(), Command{
		Aggregate: "task", ID: "t1", Name: "CreateTask", Payload: json.RawMessage(`{}`),
	})
	if err == nil {
		t.Fatal("expected an error for a 409 response")
	}
	var statusErr *ErrStatus
	if !isErrStatus(err, &statusErr) {
		t.Fatalf("expected *ErrStatus, got %T: %v", err, err)
	}
	if statusErr.Status != http.StatusConflict {
		t.Errorf("expected status 409, got %d", statusErr.Status)
	}
}

func isErrStatus(err error, target **ErrStatus) bool {
	if e, ok := err.(*ErrStatus); ok {
		*target = e
		return true
	}
	return false
}

// An id may hold a / or a ?: the command still goes to that stream, not another.
func TestDispatch_AnIDIsSentWhole(t *testing.T) {
	var id string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/cqrs/{aggregate}/{id}/{command}", func(w http.ResponseWriter, r *http.Request) {
		id = r.PathValue("id")
		w.Write([]byte(`{"events":[]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	const want = "a/b?c%2Fd"
	if _, err := New(srv.URL, "tok", 2*time.Second).Dispatch(t.Context(), Command{Aggregate: "task", ID: want, Name: "Create"}); err != nil || id != want {
		t.Fatalf("reached %q (%v)", id, err)
	}
}
