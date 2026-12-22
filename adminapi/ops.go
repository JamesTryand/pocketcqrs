package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	"github.com/jamestryand/pocketcqrs/authverify"
	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
)

// the capability model's read-only observability scope: the ops/dashboard routes a
// "roles" capability grant admits WITHOUT a full superuser token, wired up
// alongside the RequireSuperuser gate every mutating route below keeps.
// One capability string per route deliberately, not one shared "ops.read"
// -- the accepted decision's whole point is a permission TABLE, not a
// single fixed tier renamed; a future role can be granted a subset (e.g.
// catalog visibility only, per the rest-api-webhook-facade cross-reference)
// with no schema change.
const (
	capOpsEventsRead      = "ops.events.read"
	capOpsStreamsRead     = "ops.streams.read"
	capOpsDeadlettersRead = "ops.deadletters.read"
	capOpsModeRead        = "ops.mode.read"
	capOpsCatalogRead     = "ops.catalog.read"
)

// opsStoreErr maps a store-write failure on an ops route. On a
// --cqrsRole=secondary the store is read-only and every write fails with
// events.ErrReadOnly — answered as a clean 503 naming the actual problem,
// the same mapping gateway.go gives commands, instead of the generic 400
// that used to leak the raw "events: store is read-only" string.
func opsStoreErr(re *core.RequestEvent, err error) error {
	if errors.Is(err, events.ErrReadOnly) {
		return re.JSON(http.StatusServiceUnavailable, map[string]string{
			"error": "this node is a read-only replica; admin writes must go to the master",
		})
	}
	return apis.NewBadRequestError(err.Error(), err)
}

// RegisterOpsRoutes binds the superuser-only operational API:
//
//	GET  /api/cqrs/events?after=&before=&limit=&aggregate=&aggregateId=&type=
//	GET  /api/cqrs/streams?aggregate=
//	GET  /api/cqrs/deadletters?all=
//	POST /api/cqrs/deadletters/{id}/retry
//	POST /api/cqrs/deadletters/{id}/dismiss
//	POST /api/cqrs/deadletters/retry            (every pending dead letter)
//	GET  /api/cqrs/admin/mode
//	POST /api/cqrs/admin/mode   body: {"mode":"running"|"maintenance"}
//
// The events feed is the platform's public log interface: dashboards and
// out-of-process read-model consumers tail the log through it instead of
// touching events.db (preserving the single-process model). All reads see
// events at their latest schema version (store-level upcasting).
func RegisterOpsRoutes(e *core.ServeEvent, s *State) {
	// the log feed, in position order; limit defaults to 100, capped at 1000
	e.Router.GET("/api/cqrs/events", func(re *core.RequestEvent) error {
		qv := re.Request.URL.Query()
		after, _ := strconv.ParseInt(qv.Get("after"), 10, 64)
		before, _ := strconv.ParseInt(qv.Get("before"), 10, 64)
		limit, _ := strconv.Atoi(qv.Get("limit"))
		if limit <= 0 {
			limit = 100
		}
		if limit > 1000 {
			limit = 1000
		}
		evs, err := s.Store.QueryEvents(re.Request.Context(), events.EventQuery{
			After:       after,
			Before:      before,
			Limit:       limit,
			Aggregate:   qv.Get("aggregate"),
			AggregateID: qv.Get("aggregateId"),
			Type:        qv.Get("type"),
		})
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		return re.JSON(http.StatusOK, map[string]any{"events": evs})
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsEventsRead))

	// one row per stream, optionally restricted to one aggregate
	e.Router.GET("/api/cqrs/streams", func(re *core.RequestEvent) error {
		streams, err := s.Store.ListStreamInfos(re.Request.Context(),
			re.Request.URL.Query().Get("aggregate"))
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		return re.JSON(http.StatusOK, map[string]any{"streams": streams})
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsStreamsRead))

	// failed function deliveries; pending only unless ?all=1
	e.Router.GET("/api/cqrs/deadletters", func(re *core.RequestEvent) error {
		includeResolved := re.Request.URL.Query().Get("all") == "1"
		letters, err := s.Store.DeadLetters(re.Request.Context(), includeResolved)
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		return re.JSON(http.StatusOK, map[string]any{"deadLetters": letters})
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsDeadlettersRead))

	// re-deliver one dead letter through the CURRENT function code.
	//
	// The route is more specific than the gateway's
	// POST /api/cqrs/{aggregate}/{id}/{command}, so http.ServeMux (which
	// PocketBase's router wraps) matches this one first.
	e.Router.POST("/api/cqrs/deadletters/{id}/retry", func(re *core.RequestEvent) error {
		id, err := strconv.ParseInt(re.Request.PathValue("id"), 10, 64)
		if err != nil {
			return apis.NewBadRequestError("invalid dead letter id", err)
		}
		letters, err := s.pendingDeadLetters(re.Request.Context(), id)
		if err != nil {
			return err
		}
		results, err := s.RetryDeadLetters(re.Request.Context(), letters)
		if err != nil {
			return opsStoreErr(re, err)
		}
		return re.JSON(http.StatusOK, results[0])
	}).Bind(authverify.RequireSuperuser(s.Verifier))

	// re-deliver every pending dead letter, oldest first
	e.Router.POST("/api/cqrs/deadletters/retry", func(re *core.RequestEvent) error {
		letters, err := s.Store.DeadLetters(re.Request.Context(), false)
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		results, err := s.RetryDeadLetters(re.Request.Context(), letters)
		if err != nil {
			return opsStoreErr(re, err)
		}
		return re.JSON(http.StatusOK, map[string]any{"results": results})
	}).Bind(authverify.RequireSuperuser(s.Verifier))

	// resolve a dead letter without re-delivering it
	e.Router.POST("/api/cqrs/deadletters/{id}/dismiss", func(re *core.RequestEvent) error {
		id, err := strconv.ParseInt(re.Request.PathValue("id"), 10, 64)
		if err != nil {
			return apis.NewBadRequestError("invalid dead letter id", err)
		}
		if err := s.Store.ResolveDeadLetter(re.Request.Context(), id); err != nil {
			if errors.Is(err, events.ErrReadOnly) {
				return opsStoreErr(re, err)
			}
			return apis.NewNotFoundError(fmt.Sprintf("no dead letter with id %d", id), err)
		}
		return re.JSON(http.StatusOK, DeadLetterResult{ID: id, Resolved: true})
	}).Bind(authverify.RequireSuperuser(s.Verifier))

	// the system mode barrier (running|maintenance); POST wraps SetMode,
	// so an invalid value is a 400 and the current mode never changes
	e.Router.GET("/api/cqrs/admin/mode", func(re *core.RequestEvent) error {
		mode, err := s.Store.Mode(re.Request.Context())
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		return re.JSON(http.StatusOK, map[string]string{"mode": mode})
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsModeRead))

	e.Router.POST("/api/cqrs/admin/mode", func(re *core.RequestEvent) error {
		payload, err := io.ReadAll(re.Request.Body)
		if err != nil {
			return apis.NewBadRequestError("failed reading request body", err)
		}
		var body struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return apis.NewBadRequestError("invalid JSON body: "+err.Error(), err)
		}
		if err := s.Store.SetMode(re.Request.Context(), body.Mode); err != nil {
			return opsStoreErr(re, err)
		}
		return re.JSON(http.StatusOK, map[string]string{"mode": body.Mode})
	}).Bind(authverify.RequireSuperuser(s.Verifier))
}

// DeadLetterResult reports the outcome of one retry or dismissal.
//
// A retry that fails again is NOT an HTTP error: a poison event staying
// poison is the ordinary case, and the caller needs to tell it apart from
// "the endpoint is broken". So every adjudicated delivery answers 200 with
// Resolved=false and the failure text; 4xx is reserved for a malformed or
// unknown id.
type DeadLetterResult struct {
	ID       int64  `json:"id"`
	Consumer string `json:"consumer,omitempty"`
	Resolved bool   `json:"resolved"`
	Attempts int64  `json:"attempts,omitempty"`
	Error    string `json:"error,omitempty"`
	// NotReplayed: nothing here can replay this letter (no consumer of that
	// name runs here, or it keeps no letters to replay); it is left as it
	// was, its own cause kept (v0.41.0).
	NotReplayed bool `json:"notReplayed,omitempty"`
}

// FilterLetters narrows a dead-letter listing down to the entries matching
// id. Exported: the stock CLI's `deadletter retry <id>` command shares it,
// so the CLI and the HTTP API can never adjudicate an id differently.
func FilterLetters(letters []events.DeadLetter, id int64) []events.DeadLetter {
	var out []events.DeadLetter
	for _, dl := range letters {
		if dl.ID == id {
			out = append(out, dl)
		}
	}
	return out
}

// pendingDeadLetters returns the single pending dead letter with the given
// id, or a 404 when there is none.
func (s *State) pendingDeadLetters(ctx context.Context, id int64) ([]events.DeadLetter, error) {
	letters, err := s.Store.DeadLetters(ctx, false)
	if err != nil {
		return nil, apis.NewBadRequestError(err.Error(), err)
	}
	letters = FilterLetters(letters, id)
	if len(letters) == 0 {
		return nil, apis.NewNotFoundError(fmt.Sprintf("no pending dead letter with id %d", id), nil)
	}
	return letters, nil
}

// RetryDeadLetters re-delivers each letter through the current code,
// resolving the ones that now succeed and recording an attempt on the ones
// that do not — the same adjudication as `pocketcqrs deadletter retry`,
// shared so the CLI and the HTTP API can never drift apart. An effect
// function's letter ("fn:<name>") goes through the function runtime; any
// other (a Go or JS reactor's, v0.41.0) through the engine's consumer of that
// name (consumers.Engine.Redeliver), in the order given: replay the oldest
// first.
//
// It holds reloadMu because a hot reload swaps FnRuntime wholesale: a
// retry must run entirely against one runtime, not half of each.
func (s *State) RetryDeadLetters(ctx context.Context, letters []events.DeadLetter) ([]DeadLetterResult, error) {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	for _, dl := range letters {
		if strings.HasPrefix(dl.Consumer, "fn:") && s.FnRuntime == nil {
			return nil, errors.New("function runtime not initialized")
		}
	}

	// in the order their events came: a reactor's letter waits behind an
	// earlier one to the same stream (hub QUESTIONS GM4 (b)), so the earlier
	// is replayed first and the later then goes
	letters = append([]events.DeadLetter(nil), letters...)
	sort.SliceStable(letters, func(i, j int) bool {
		if letters[i].EventPos != letters[j].EventPos {
			return letters[i].EventPos < letters[j].EventPos
		}
		return letters[i].ID < letters[j].ID
	})
	results := make([]DeadLetterResult, 0, len(letters))
	for _, dl := range letters {
		res := DeadLetterResult{ID: dl.ID, Consumer: dl.Consumer, Attempts: dl.Attempts}
		if err := s.redeliver(ctx, dl); err != nil {
			res.Error = err.Error()
			if errors.Is(err, consumers.ErrNoConsumer) || errors.Is(err, consumers.ErrNotSetAside) {
				// nothing here can replay it (its consumer is gone or runs
				// elsewhere, or keeps no letters to replay): left as it was,
				// its own cause kept
				res.NotReplayed = true
			} else {
				res.Attempts = dl.Attempts + 1
				if serr := s.Store.FailDeadLetterRetry(ctx, dl.ID, err); serr != nil {
					return nil, serr
				}
			}
		} else {
			res.Resolved = true
			if serr := s.Store.ResolveDeadLetter(ctx, dl.ID); serr != nil {
				return nil, serr
			}
		}
		results = append(results, res)
	}
	return results, nil
}

// redeliver hands one dead letter to what failed on it: the function runtime
// for an effect function's, the engine for a reactor's.
func (s *State) redeliver(ctx context.Context, dl events.DeadLetter) error {
	if name, ok := strings.CutPrefix(dl.Consumer, "fn:"); ok {
		// the runtime knows the function by its bare name
		return s.FnRuntime.RetryEventFunction(name, dl.Event)
	}
	if s.Engine == nil {
		return fmt.Errorf("%w: %s (no engine runs here)", consumers.ErrNoConsumer, dl.Consumer)
	}
	return s.Engine.Redeliver(ctx, dl.Consumer, dl.Event)
}
