package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"

	"github.com/jamestryand/pocketcqrs/authverify"
	"github.com/jamestryand/pocketcqrs/catalog"
)

// BuildCatalog collects the catalog from the live state (shared by the
// stock binary's own `catalog` CLI command and this package's JSON
// endpoint).
//
// GoProjections is read directly from State rather than derived here: which
// Go projections are live is the constructing binary's own decision (the
// stock CLI's --tutorial flag included), made once at boot, not something
// this package should reach back into caller-specific logic to compute.
func (s *State) BuildCatalog(ctx context.Context) (*catalog.Catalog, error) {
	return catalog.Build(ctx, catalog.Inputs{
		App:           s.App,
		Store:         s.Store,
		Registry:      s.Registry,
		Engine:        s.Engine,
		Runtime:       s.FnRuntime,
		HTTP:          s.HTTPFns,
		GoProjections: s.GoProjections,
		JSProjs:       s.JSProjs,
		JSDeciders:    s.JSDeciders,
		JSReactors:    s.JSReactors,
	})
}

// RegisterCatalogRoute binds the catalog endpoint:
//
//	GET /api/cqrs/catalog
//
// gated by authverify.RequireCapabilityCached (capOpsCatalogRead),
// not a bare superuser check — a "roles" record with that capability can
// reach it, and it is remote-verify-aware on a --cqrsVerifyAuth secondary.
// For an ordinary single-node superuser (s.Verifier == nil, the common
// case), RequireCapabilityCached(nil, ...) behaves identically to a plain
// superuser check — proven by authverify's own
// TestRequireCapabilityCachedLocal. Shape C′ (cached, TTL-bounded, opt-in
// grace), not Shape C: capability-verify-shape-decision.md, 2026-09-28 —
// catalog is one of the five read-only ops routes whose whole purpose is
// staying usable during a master outage, the opposite of a bare
// RequireCapability's per-request master round trip.
func RegisterCatalogRoute(e *core.ServeEvent, s *State) {
	e.Router.GET("/api/cqrs/catalog", func(re *core.RequestEvent) error {
		cat, err := s.BuildCatalog(re.Request.Context())
		if err != nil {
			return apis.NewBadRequestError(err.Error(), err)
		}
		return re.JSON(http.StatusOK, cat)
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsCatalogRead))
	// v0.37.0 (venture-overview hub QUESTIONS CZ item 4): the same catalog as server-sent events, `event: catalog`
	// first and then again whenever the engine's progress changes (a consumer's checkpoint moving with each append it
	// applies, or blocking), never on a timer; an unchanged catalog is not sent again
	e.Router.GET("/api/cqrs/catalog/live", func(re *core.RequestEvent) error {
		return s.serveCatalogLive(re)
	}).Bind(authverify.RequireCapabilityCached(s.Verifier, capOpsCatalogRead))
}

func (s *State) serveCatalogLive(re *core.RequestEvent) error {
	if s.Engine == nil {
		return apis.NewBadRequestError("no engine on this node", nil)
	}
	notices, stop := s.Engine.WatchProgress()
	defer stop()
	flusher, ok := re.Response.(http.Flusher)
	if !ok {
		return re.JSON(http.StatusInternalServerError, map[string]string{"error": "streaming is not supported"})
	}
	ctx := re.Request.Context()
	build := func() ([]byte, error) {
		cat, err := s.BuildCatalog(ctx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(cat)
	}
	first, err := build()
	if err != nil {
		return apis.NewBadRequestError(err.Error(), err)
	}
	// the stream lasts as long as it is watched, not as long as the server gives an answer to be written
	_ = http.NewResponseController(re.Response).SetWriteDeadline(time.Time{})
	h := re.Response.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	re.Response.WriteHeader(http.StatusOK)
	last := first
	if _, err := fmt.Fprintf(re.Response, "event: catalog\ndata: %s\n\n", first); err != nil {
		return nil
	}
	flusher.Flush()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-notices:
			data, err := build()
			if err != nil || bytes.Equal(data, last) {
				continue
			}
			last = data
			if _, err := fmt.Fprintf(re.Response, "event: catalog\ndata: %s\n\n", data); err != nil {
				return nil
			}
			flusher.Flush()
		}
	}
}
