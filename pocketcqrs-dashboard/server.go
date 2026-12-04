package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// authCookieName carries the PocketBase superuser token. HttpOnly (the
// browser never talks to pocketcqrs directly — all API calls are
// server-to-server), SameSite=Lax (top-level navigations keep the session).
const authCookieName = "pcqrs_auth"

// defaultPageSize is the feed batch the browsing pages ask for. Small
// enough to render as cards, large enough that paging is rare.
const defaultPageSize = 50

// pages are the page templates; each is parsed together with layout.html.
// Fragment templates live inside their page's file (a polled table body is
// rendered by the same {{define}} whether it arrives with the page or on its
// own), so they need no separate entry here.
var pages = []string{
	"login", "overview", "placeholder",
	"aggregates", "streams", "stream", "events", "consumers", "system", "functions", "scaffold",
}

// livePoll is the hx-trigger of every self-refreshing panel, held in one place so a page and the fragment that
// replaces it cannot disagree. Since v0.37.0 (venture-overview hub QUESTIONS CZ item 4) it is an event, not an
// interval: the page follows GET /live/catalog, which relays the backend's catalog live route, and each push fires
// `changed` on the body, so a panel reads again only when the engine has moved. Before, every panel read every 2
// seconds whatever happened (polling: cqrs-patterns rule 11). What follows was the reasoning for that interval:
//
// Both live panels are catalog-backed, and the catalog re-derives its log
// statistics on each call, so this is deliberately one dial rather than a
// per-panel guess — measured at ~4ms per fragment (dashboard + backend round
// trip, 20 requests) on the DASH.4 smoke instance, which two seconds carries
// comfortably. htmx 4 has no "stop polling" status code (2.x's 286 is
// gone from the 4.0.0-beta6 build): polling stops because the swapped-in
// element carries no hx-trigger, which is why every polled fragment renders
// its own trigger attributes.
const livePoll = "changed from:body"

type server struct {
	backend    *BackendClient
	backendURL string

	tmpl map[string]*template.Template
}

func newServer(backendURL string) *server {
	tmpl := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		tmpl[p] = template.Must(template.New("").ParseFS(templateFS,
			"templates/layout.html", "templates/"+p+".html"))
	}
	return &server{
		backend:    NewBackendClient(backendURL),
		backendURL: strings.TrimSuffix(backendURL, "/"),
		tmpl:       tmpl,
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()

	assets, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		log.Fatalf("assets: %v", err)
	}
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent) // no icon yet; silence the 404
	})

	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("POST /logout", s.logout)

	mux.HandleFunc("GET /{$}", s.requireAuth(s.overview))
	mux.HandleFunc("GET /aggregates", s.requireAuth(s.aggregates))
	mux.HandleFunc("GET /aggregates/{name}", s.requireAuth(s.aggregateStreams))
	mux.HandleFunc("GET /aggregates/{name}/{id}", s.requireAuth(s.stream))
	mux.HandleFunc("GET /events", s.requireAuth(s.events))
	mux.HandleFunc("GET /consumers", s.requireAuth(s.consumers))
	mux.HandleFunc("GET /system", s.requireAuth(s.system))
	mux.HandleFunc("GET /functions", s.requireAuth(s.functions))
	mux.HandleFunc("GET /functions/{name}", s.requireAuth(s.functions))
	mux.HandleFunc("GET /scaffold", s.requireAuth(s.scaffold))
	mux.HandleFunc("POST /scaffold", s.requireAuth(s.scaffoldGenerate))
	mux.HandleFunc("POST /functions/act", s.requireAuth(s.functionAction))
	mux.HandleFunc("POST /functions/{name}/delete", s.requireAuth(s.deleteFunction))

	// actions
	mux.HandleFunc("POST /system/mode", s.requireAuth(s.setMode))
	mux.HandleFunc("POST /system/reload", s.requireAuth(s.reload))
	mux.HandleFunc("POST /consumers/deadletters/retry", s.requireAuth(s.deadLetterRetryAll))
	mux.HandleFunc("POST /consumers/deadletters/{id}/retry", s.requireAuth(s.deadLetterRetry))
	mux.HandleFunc("POST /consumers/deadletters/{id}/dismiss", s.requireAuth(s.deadLetterDismiss))
	mux.HandleFunc("POST /consumers/{name}/rebuild", s.requireAuth(s.projectionRebuild))

	// htmx fragments: the same {{define}}s the pages render, on their own
	mux.HandleFunc("GET /live/catalog", s.requireAuth(s.catalogLive))
	mux.HandleFunc("GET /fragments/overview", s.requireAuth(s.overviewFragment))
	mux.HandleFunc("GET /fragments/checkpoints", s.requireAuth(s.checkpointsFragment))
	mux.HandleFunc("GET /fragments/deadletters", s.requireAuth(s.deadLettersFragment))
	return mux
}

// isHTMX reports whether the request came from htmx rather than a plain
// browser navigation. htmx 4 sends HX-Request on every request it makes.
func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// ---- template data ----

type navItem struct {
	Label   string
	Href    string
	Icon    string // Web Awesome system-library icon (bundled, offline-safe)
	Current bool
}

func navItems(active string) []navItem {
	items := []navItem{
		{Label: "Overview", Href: "/", Icon: "gauge"},
		{Label: "Aggregates", Href: "/aggregates", Icon: "circle"},
		{Label: "Events", Href: "/events", Icon: "clock"},
		{Label: "Consumers", Href: "/consumers", Icon: "eye"},
		{Label: "Functions", Href: "/functions", Icon: "copy"},
		{Label: "System", Href: "/system", Icon: "gear"},
	}
	for i := range items {
		items[i].Current = items[i].Href == active
	}
	return items
}

// base returns the template data every page needs (title, backend link,
// side nav); handlers add their page-specific keys on top. Nested routes
// pass their section's href as active — nav items match by exact href.
func (s *server) base(title, active string) map[string]any {
	return map[string]any{
		"Title":      title,
		"BackendURL": s.backendURL,
		"Nav":        navItems(active),
	}
}

func (s *server) render(w http.ResponseWriter, page, root string, data any) {
	if err := s.tmpl[page].ExecuteTemplate(w, root, data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

// ---- auth ----

func setAuthCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearAuthCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

type authedHandler func(http.ResponseWriter, *http.Request, string)

// catalogLive relays the backend's catalog live route to the page as `event: changed` (its live panels then read
// their fragment again), for as long as the page keeps it open. Nothing here reads on a timer. A sign-in the backend
// no longer accepts answers 204, which tells the browser's EventSource to stop rather than reconnect.
func (s *server) catalogLive(w http.ResponseWriter, r *http.Request, token string) {
	stream, err := s.backend.CatalogLive(r.Context(), token)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "the backend's catalog stream is unavailable", http.StatusBadGateway)
		return
	}
	defer stream.Close()
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	sc := bufio.NewScanner(stream)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		if sc.Text() != "event: catalog" {
			continue
		}
		if _, err := fmt.Fprint(w, "event: changed\ndata: {}\n\n"); err != nil {
			return
		}
		flusher.Flush()
	}
}

func (s *server) requireAuth(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(authCookieName)
		if err != nil || c.Value == "" {
			s.redirectToLogin(w, r)
			return
		}
		h(w, r, c.Value)
	}
}

// redirectToLogin sends the visitor back to the sign-in page.
//
// A plain navigation gets the usual 303. An htmx request must NOT: its fetch
// would follow the redirect transparently and swap the whole sign-in page
// into whatever element issued the request — for a polled table body, every
// two seconds, forever. htmx reads any hx-* RESPONSE header, so HX-Redirect
// navigates the actual browser instead (verified against the vendored
// 4.0.0-beta6 build, which derives those header names dynamically).
func (s *server) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *server) loginForm(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(authCookieName); err == nil && c.Value != "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.renderLogin(w, http.StatusOK, "")
}

func (s *server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	token, err := s.backend.AuthWithPassword(r.Context(),
		r.PostFormValue("identity"), r.PostFormValue("password"))
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			s.renderLogin(w, http.StatusUnauthorized,
				"Sign-in failed — check the email and password, and that the account is a PocketBase superuser.")
			return
		}
		s.renderLogin(w, http.StatusBadGateway,
			"The pocketcqrs backend is unreachable at "+s.backendURL+" — is it serving?")
		return
	}
	setAuthCookie(w, token)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	clearAuthCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *server) renderLogin(w http.ResponseWriter, status int, errMsg string) {
	w.WriteHeader(status)
	s.render(w, "login", "login", map[string]any{
		"Title":      "Sign in",
		"BackendURL": s.backendURL,
		"Error":      errMsg,
	})
}

// backendOK handles the two failure modes every authed page shares: an
// expired or revoked token returns to the sign-in screen, anything else
// renders a 502 notice in place of the page. It reports whether the handler
// should carry on; when false, a response has already been written.
func (s *server) backendOK(w http.ResponseWriter, r *http.Request, title, active string, err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, ErrUnauthorized) {
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return false
	}
	w.WriteHeader(http.StatusBadGateway)
	s.renderPlaceholder(w, title, active, "Backend error",
		"Could not reach the pocketcqrs backend: "+err.Error(), "danger")
	return false
}

// ---- feed paging ----

// eventFilter reads the feed filter out of the query string. Unparseable
// numbers fall back to their zero value, which the feed reads as "unbounded".
func eventFilter(r *http.Request) EventFilter {
	qv := r.URL.Query()
	f := EventFilter{
		Aggregate:   qv.Get("aggregate"),
		AggregateID: qv.Get("aggregateId"),
		Type:        qv.Get("type"),
		Limit:       defaultPageSize,
	}
	f.After, _ = strconv.ParseInt(qv.Get("after"), 10, 64)
	f.Before, _ = strconv.ParseInt(qv.Get("before"), 10, 64)
	if n, err := strconv.Atoi(qv.Get("limit")); err == nil && n > 0 {
		f.Limit = min(n, 1000)
	}
	return f
}

// paginate builds the Older/Newer links for a feed page, carrying the
// filters along. Results are ascending, so evs[0] is the oldest on screen.
// An empty link means "hide the control":
//
//   - a page with no bounds is the start of the log, so it has no Older;
//   - a short batch means that direction is exhausted;
//   - paging backwards drops After — it was only ever a floor guard.
func paginate(base string, f EventFilter, evs []Event) (older, newer string) {
	if len(evs) == 0 {
		return "", ""
	}
	full := len(evs) == f.Limit
	link := func(after, before int64) string {
		g := f
		g.After, g.Before = after, before
		return base + "?" + g.Query().Encode()
	}
	toOlder := link(0, evs[0].Position)
	toNewer := link(evs[len(evs)-1].Position, 0)

	switch {
	case f.After == 0 && f.Before == 0: // first page: at the log start
		if full {
			newer = toNewer
		}
	case f.Before > 0: // paged backwards
		if full {
			older = toOlder
		}
		newer = toNewer
	default: // paged forwards
		older = toOlder
		if full {
			newer = toNewer
		}
	}
	return older, newer
}

// ---- pages ----

func (s *server) overview(w http.ResponseWriter, r *http.Request, token string) {
	cat, err := s.backend.Catalog(r.Context(), token)
	if !s.backendOK(w, r, "Overview", "/", err) {
		return
	}

	raw, err := json.Marshal(cat) // encoding/json HTML-escapes by default
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		s.renderPlaceholder(w, "Overview", "/", "Render error", err.Error(), "danger")
		return
	}

	data := s.base("Overview", "/")
	liveOverview(data, cat)
	data["Mermaid"] = cat.Mermaid
	data["CatalogJSON"] = template.JS(raw)
	s.render(w, "overview", "layout", data)
}

// liveOverview fills the keys the self-refreshing overview panel reads. The
// catalog explorer is deliberately NOT part of that panel: re-laying out the
// graph every few seconds would be expensive and would discard whatever node
// the operator had selected.
func liveOverview(data map[string]any, cat *Catalog) {
	data["Poll"] = livePoll
	data["Mode"] = cat.Mode
	data["Totals"] = cat.Totals
	data["Aggregates"] = len(cat.Aggregates)
	data["Consumers"] = len(cat.Consumers)
	data["Generated"] = cat.GeneratedAt
}

// aggregates lists the registered aggregates and their empirical event types.
func (s *server) aggregates(w http.ResponseWriter, r *http.Request, token string) {
	cat, err := s.backend.Catalog(r.Context(), token)
	if !s.backendOK(w, r, "Aggregates", "/aggregates", err) {
		return
	}
	data := s.base("Aggregates", "/aggregates")
	data["Aggregates"] = cat.Aggregates
	s.render(w, "aggregates", "layout", data)
}

// aggregateStreams lists the streams of one aggregate.
func (s *server) aggregateStreams(w http.ResponseWriter, r *http.Request, token string) {
	name := r.PathValue("name")
	streams, err := s.backend.Streams(r.Context(), token, name)
	if !s.backendOK(w, r, name, "/aggregates", err) {
		return
	}
	data := s.base(name+" streams", "/aggregates")
	data["Aggregate"] = name
	data["Streams"] = streams
	s.render(w, "streams", "layout", data)
}

// stream shows one stream's events as a timeline, oldest first.
func (s *server) stream(w http.ResponseWriter, r *http.Request, token string) {
	name, id := r.PathValue("name"), r.PathValue("id")
	f := eventFilter(r)
	f.Aggregate, f.AggregateID = name, id

	evs, err := s.backend.Events(r.Context(), token, f)
	if !s.backendOK(w, r, name+"/"+id, "/aggregates", err) {
		return
	}
	older, newer := paginate("/aggregates/"+name+"/"+id, f, evs)

	data := s.base(name+"/"+id, "/aggregates")
	data["Aggregate"] = name
	data["StreamID"] = id
	data["Events"] = evs
	data["Older"] = older
	data["Newer"] = newer
	s.render(w, "stream", "layout", data)
}

// events is the log browser: the whole feed with filters and paging.
func (s *server) events(w http.ResponseWriter, r *http.Request, token string) {
	f := eventFilter(r)

	// the catalog supplies the aggregate and type options for the filter form
	cat, err := s.backend.Catalog(r.Context(), token)
	if !s.backendOK(w, r, "Events", "/events", err) {
		return
	}
	evs, err := s.backend.Events(r.Context(), token, f)
	if !s.backendOK(w, r, "Events", "/events", err) {
		return
	}
	older, newer := paginate("/events", f, evs)

	types := map[string]bool{}
	for _, a := range cat.Aggregates {
		for _, e := range a.Events {
			types[e.Type] = true
		}
	}

	data := s.base("Events", "/events")
	data["Events"] = evs
	data["Filter"] = f
	data["Aggregates"] = cat.Aggregates
	data["Types"] = sortedKeys(types)
	data["Older"] = older
	data["Newer"] = newer
	s.render(w, "events", "layout", data)
}

// consumerRow is one row of the consumers table: the catalog's consumer
// plus how far behind the head of the log it is.
type consumerRow struct {
	Consumer
	Behind int64
}

// consumers shows checkpoints, lag and the dead-letter queue.
func (s *server) consumers(w http.ResponseWriter, r *http.Request, token string) {
	includeResolved := r.URL.Query().Get("all") == "1"

	cat, err := s.backend.Catalog(r.Context(), token)
	if !s.backendOK(w, r, "Consumers", "/consumers", err) {
		return
	}
	letters, err := s.backend.DeadLetters(r.Context(), token, includeResolved)
	if !s.backendOK(w, r, "Consumers", "/consumers", err) {
		return
	}

	data := s.base("Consumers", "/consumers")
	checkpoints(data, cat)
	data["DeadLetters"] = letters
	data["IncludeResolved"] = includeResolved
	data["Flash"] = flashMessage{} // no action was taken to report
	s.render(w, "consumers", "layout", data)
}

// checkpoints fills the keys the polled checkpoints table body reads.
func checkpoints(data map[string]any, cat *Catalog) {
	rows := make([]consumerRow, 0, len(cat.Consumers))
	for _, c := range cat.Consumers {
		// behind-by is measured against the head of the log, never the
		// event count: checkpoints record a position
		behind := cat.Totals.MaxPosition - c.Checkpoint
		if behind < 0 {
			behind = 0 // a checkpoint ahead of the head means the log was reset
		}
		rows = append(rows, consumerRow{Consumer: c, Behind: behind})
	}
	data["Poll"] = livePoll
	data["Consumers"] = rows
	data["MaxPosition"] = cat.Totals.MaxPosition
	data["Pending"] = cat.Totals.DeadLettersPending
}

// ---- system: the mode barrier and hot reload ----

// system renders the mode toggle and the reload control. The two belong on
// one page because the barrier is an ordering rule between them: schema-
// bearing files only reload in maintenance, so the sequence is maintenance
// on → reload → maintenance off.
func (s *server) system(w http.ResponseWriter, r *http.Request, token string) {
	mode, err := s.backend.Mode(r.Context(), token)
	if !s.backendOK(w, r, "System", "/system", err) {
		return
	}
	s.render(w, "system", "layout", s.systemData(mode, nil, ""))
}

// systemData assembles the System page. report and reloadErr are the outcome
// of a reload just performed, if any.
func (s *server) systemData(mode string, report *ReloadReport, reloadErr string) map[string]any {
	data := s.base("System", "/system")
	data["Mode"] = mode
	data["Maintenance"] = mode == "maintenance"
	data["Report"] = report
	data["ReloadError"] = reloadErr
	return data
}

// setMode moves the barrier. This one is POST-then-redirect: the outcome is
// the new page state, so a refresh must not re-submit the toggle.
//
// The barrier is the safety-critical control on this page, so a refused
// toggle has to say that the TOGGLE was refused. A 4xx is the backend
// rejecting the value itself (it validates like store.SetMode and leaves the
// current mode untouched) — reported on the page, naming the value. Only an
// unreachable backend falls through to the generic notice; without the
// distinction an operator reads "Backend error" and cannot tell whether the
// system moved.
func (s *server) setMode(w http.ResponseWriter, r *http.Request, token string) {
	mode := r.PostFormValue("mode")
	_, err := s.backend.SetMode(r.Context(), token, mode)
	if err == nil {
		http.Redirect(w, r, "/system", http.StatusSeeOther)
		return
	}
	if errors.Is(err, ErrUnauthorized) {
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return
	}

	var he *HTTPError
	if errors.As(err, &he) && he.StatusCode < 500 {
		current, merr := s.backend.Mode(r.Context(), token)
		if merr != nil {
			// the backend answered a moment ago, so this is unexpected;
			// fall back to the generic notice rather than guess a mode
			s.backendOK(w, r, "System", "/system", merr)
			return
		}
		data := s.systemData(current, nil, "")
		data["ModeError"] = fmt.Sprintf("The backend refused the mode %q, so the system is unchanged — it is still %s. (%s)",
			mode, current, he.Detail)
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "system", "layout", data)
		return
	}
	s.backendOK(w, r, "System", "/system", err)
}

// reload hot-reloads the backend's functions directory.
//
// Unlike the mode toggle this does NOT redirect: the report is the whole
// point of the action, and a redirect would throw it away. htmx swaps it
// into the report panel; without JS the same POST re-renders the page with
// the report in place.
func (s *server) reload(w http.ResponseWriter, r *http.Request, token string) {
	w.Header().Set("Vary", "HX-Request")

	report, err := s.backend.Reload(r.Context(), token)
	var reloadErr string
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			clearAuthCookie(w)
			s.redirectToLogin(w, r)
			return
		}
		// a file that fails to compile or validate is a 400 from the
		// backend, with the previous code left serving — that is a result
		// to report, not a dashboard failure
		reloadErr = err.Error()
	}

	mode := ""
	if report != nil {
		mode = report.Mode
	} else if m, merr := s.backend.Mode(r.Context(), token); merr == nil {
		mode = m
	}

	data := s.systemData(mode, report, reloadErr)
	if isHTMX(r) {
		s.render(w, "system", "reload-report", data)
		return
	}
	s.render(w, "system", "layout", data)
}

// ---- functions: the editor ----

// functions is the editor page: the file list, and the selected file's
// source. /functions/{name} selects one; /functions alone shows the list
// with a new-file form, so both are ordinary shareable URLs.
func (s *server) functions(w http.ResponseWriter, r *http.Request, token string) {
	name := r.PathValue("name")

	files, dir, err := s.backend.FunctionFiles(r.Context(), token)
	if !s.backendOK(w, r, "Functions", "/functions", err) {
		return
	}

	data := s.base("Functions", "/functions")
	data["CodeMirror"] = true // the editor stylesheet, loaded only on this page
	data["Files"] = files
	data["Dir"] = dir
	data["Selected"] = name
	data["Flash"] = flashMessage{}

	if name != "" {
		file, err := s.backend.FunctionSource(r.Context(), token, name)
		if !s.backendOK(w, r, "Functions", "/functions", err) {
			return
		}
		data["File"] = file
		data["Source"] = file.Source
		data["DryRunMode"] = file.Declaration.DryRunMode()
	}
	s.render(w, "functions", "layout", data)
}

// functionAction handles the editor form. Which job to do comes from the
// pressed button rather than from the URL, so the form has exactly one
// action and one htmx request: a Web Awesome submit button synthesises a
// real submit click, so per-button hx-post attributes fire the FORM's
// request as well, and the loser's response lands second and wins the swap.
func (s *server) functionAction(w http.ResponseWriter, r *http.Request, token string) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		// no silent default: an empty name used to write "new.js", and the
		// wa-input's `required` does not save us — Web Awesome validates on
		// the native submit path, which htmx never takes (the same gap that
		// made CodeMirror write through to the textarea necessary)
		s.renderEditor(w, r, token, "", r.PostFormValue("source"),
			flashMessage{"danger", "Give the file a name before saving or dry-running it (for example my_function.js)."}, nil)
		return
	}
	switch r.PostFormValue("action") {
	case "save":
		s.saveFunction(w, r, token, name)
	case "previous":
		s.loadPreviousFunction(w, r, token, name)
	default:
		s.dryRunFunction(w, r, token, name)
	}
}

// saveFunction writes the edited source. The backend refuses source that
// does not load — a file it cannot parse would abort every later reload —
// so a refusal comes back as the editor's error message with the source
// still in the box, never as a lost edit.
func (s *server) saveFunction(w http.ResponseWriter, r *http.Request, token, name string) {
	source := r.PostFormValue("source")

	res, err := s.backend.SaveFunction(r.Context(), token, name, source)
	flash := flashMessage{}
	switch {
	case err == nil:
		flash = flashMessage{"success", res.Hint}
	case errors.Is(err, ErrUnauthorized):
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return
	default:
		flash = flashMessage{"danger", "Not saved — " + backendDetail(err)}
	}
	s.renderEditor(w, r, token, name, source, flash, nil)
}

// loadPreviousFunction puts the copy kept from the last overwrite back in
// the editor. It does NOT save it: the operator looks at it, dry-runs it,
// and saves if that is what they wanted — the same path as any other edit.
func (s *server) loadPreviousFunction(w http.ResponseWriter, r *http.Request, token, name string) {
	source, err := s.backend.PreviousFunctionSource(r.Context(), token, name)
	switch {
	case err == nil:
		s.renderEditor(w, r, token, name, source,
			flashMessage{"warning", "This is the version replaced by the last save — it is in the editor, not saved. Save it to put it back."}, nil)
	case errors.Is(err, ErrUnauthorized):
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
	default:
		s.renderEditor(w, r, token, name, r.PostFormValue("source"),
			flashMessage{"danger", "No previous version to load — " + backendDetail(err)}, nil)
	}
}

// deleteFunction removes a file. What it registered keeps serving until a
// reload drops it, which is what the hint says.
func (s *server) deleteFunction(w http.ResponseWriter, r *http.Request, token string) {
	name := r.PathValue("name")
	res, err := s.backend.DeleteFunction(r.Context(), token, name)
	if errors.Is(err, ErrUnauthorized) {
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return
	}
	if err != nil {
		s.renderEditor(w, r, token, name, r.PostFormValue("source"),
			flashMessage{"danger", "Not deleted — " + backendDetail(err)}, nil)
		return
	}
	// the file is gone, so there is nothing to select: back to the list,
	// carrying the hint about what is still serving
	s.renderEditor(w, r, token, "", "", flashMessage{"warning", res.Hint}, nil)
}

// dryRunFunction runs the candidate source in the editor against real
// history — the check to make before saving, and the reason the editor
// exists rather than an scp and a restart.
func (s *server) dryRunFunction(w http.ResponseWriter, r *http.Request, token, name string) {
	source := r.PostFormValue("source")
	req := DryRunRequest{
		Name:     name,
		Source:   source,
		Mode:     r.PostFormValue("mode"),
		StreamID: strings.TrimSpace(r.PostFormValue("streamId")),
		Command:  strings.TrimSpace(r.PostFormValue("command")),
		Diff:     r.PostFormValue("diff") == "on",
	}
	if p := strings.TrimSpace(r.PostFormValue("payload")); p != "" && json.Valid([]byte(p)) {
		req.Payload = json.RawMessage(p)
	}
	// a command turns "fold the history" into "what would this command do"
	if req.Mode == "decider" && req.Command != "" {
		req.Mode = "decide"
	}

	res, err := s.backend.DryRun(r.Context(), token, req)
	flash := flashMessage{}
	switch {
	case err == nil:
		flash = flashMessage{"success", res.Summary}
	case errors.Is(err, ErrUnauthorized):
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return
	default:
		// a candidate the backend refuses is the dry run WORKING: report it
		// as a finding about the code, not as a dashboard failure
		flash = flashMessage{"danger", backendDetail(err)}
	}
	s.renderEditor(w, r, token, name, source, flash, res)
}

// renderEditor re-renders the editor with the source the operator has in
// hand, whatever the outcome. htmx swaps the editor panel; without JS the
// whole page comes back the same way.
func (s *server) renderEditor(w http.ResponseWriter, r *http.Request, token, name, source string, flash flashMessage, dryRun *DryRunResult) {
	w.Header().Set("Vary", "HX-Request")

	files, dir, err := s.backend.FunctionFiles(r.Context(), token)
	if err != nil {
		if msg, handled := s.fragmentBackendErr(w, r, err); handled {
			return
		} else if msg != "" {
			flash = flashMessage{"danger", msg}
		}
	}

	data := s.base("Functions", "/functions")
	data["CodeMirror"] = true
	data["Files"] = files
	data["Dir"] = dir
	data["Selected"] = name
	data["Source"] = source
	data["Flash"] = flash
	data["DryRun"] = dryRun
	data["DryRunMode"] = "compile"

	found := false
	for _, f := range files {
		if f.Name == name {
			data["File"] = f
			data["DryRunMode"] = f.Declaration.DryRunMode()
			found = true
			break
		}
	}
	// a file that is not on disk yet — generated source arriving from the
	// scaffolder — keeps the mode the caller asked for, so the editor offers
	// the right check for code it has never seen
	if !found {
		if mode := r.PostFormValue("mode"); mode != "" {
			data["DryRunMode"] = mode
		}
	}
	if isHTMX(r) {
		s.render(w, "functions", "editor-panel", data)
		return
	}
	s.render(w, "functions", "layout", data)
}

// backendDetail unwraps an HTTPError to the backend's own message — for the
// function API that message IS the result (the parse error, the failed
// fold), so burying it under a status code would throw away the answer.
func backendDetail(err error) string {
	var he *HTTPError
	if errors.As(err, &he) {
		var body struct {
			Message string `json:"message"`
			Data    struct {
				Message string `json:"message"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(he.Detail), &body) == nil {
			if body.Message != "" {
				return body.Message
			}
			if body.Data.Message != "" {
				return body.Data.Message
			}
		}
		return he.Detail
	}
	return err.Error()
}

// ---- scaffolder ----

// scaffoldCommand is one row of the wizard's command table.
type scaffoldCommand struct {
	Name             string              `json:"name"`
	Events           []scaffoldEvent     `json:"events"`
	Fields           []map[string]string `json:"fields,omitempty"`
	Once             bool                `json:"once,omitempty"`
	RequiresExisting bool                `json:"requiresExisting,omitempty"`
}

// scaffoldEvent is the event a wizard row records.
//
// The model never inherits an event's payload from its command, so the
// wizard COPIES the fields it collected onto the event here. It has the
// data; materialising it at model-construction time is what keeps the model
// explicit without making the form ask the same question twice.
type scaffoldEvent struct {
	Name     string              `json:"name"`
	Fields   []map[string]string `json:"fields,omitempty"`
	NoFields bool                `json:"noFields,omitempty"`
}

// scaffoldRow is one command row of the wizard, carrying what was typed so a
// refused generate re-renders the form rather than emptying it.
type scaffoldRow struct {
	Name, Event, Fields                  string
	Once                                 bool
	CommandPlaceholder, EventPlaceholder string
}

// scaffoldRows returns the command rows, prefilled from a previous submit.
// Four is enough to describe a slice and small enough to fill in; more
// commands are one edit away in the editor.
func scaffoldRows(r *http.Request) []scaffoldRow {
	placeholders := [][2]string{
		{"OpenTicket", "TicketOpened"},
		{"CloseTicket", "TicketClosed"},
		{"ReopenTicket", "TicketReopened"},
		{"", ""},
	}
	at := func(key string, i int) string {
		if r == nil {
			return ""
		}
		if v := r.PostForm[key]; i < len(v) {
			return v[i]
		}
		return ""
	}
	rows := make([]scaffoldRow, len(placeholders))
	for i := range rows {
		rows[i] = scaffoldRow{
			Name:               at("commandName", i),
			Event:              at("commandEvent", i),
			Fields:             at("commandFields", i),
			CommandPlaceholder: placeholders[i][0],
			EventPlaceholder:   placeholders[i][1],
		}
		if r != nil {
			for _, v := range r.PostForm["commandOnce"] {
				if v == strconv.Itoa(i) {
					rows[i].Once = true
				}
			}
		}
	}
	// a first visit suggests the create is the first row
	if r == nil {
		rows[0].Once = true
	}
	return rows
}

func (s *server) scaffold(w http.ResponseWriter, r *http.Request, token string) {
	data := s.base("Scaffold a slice", "/functions")
	data["Flash"] = flashMessage{}
	data["Form"] = map[string]string{}
	data["Rows"] = scaffoldRows(nil)
	s.render(w, "scaffold", "layout", data)
}

// scaffoldGenerate turns the form into a domain model, asks the backend to
// generate the slice, and dry-runs each file against real history before
// showing it. Generated code is presented already checked — but still only
// checked, never saved: saving is a separate, deliberate act.
func (s *server) scaffoldGenerate(w http.ResponseWriter, r *http.Request, token string) {
	domain, err := parseScaffoldForm(r)
	data := s.base("Scaffold a slice", "/functions")
	data["Form"] = map[string]string{
		"aggregate":       r.PostFormValue("aggregate"),
		"collection":      r.PostFormValue("collection"),
		"key":             r.PostFormValue("key"),
		"readModelFields": r.PostFormValue("readModelFields"),
	}
	data["Rows"] = scaffoldRows(r)
	if err != nil {
		data["Flash"] = flashMessage{"danger", err.Error()}
		s.render(w, "scaffold", "layout", data)
		return
	}

	files, warnings, err := s.backend.Scaffold(r.Context(), token, domain)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			clearAuthCookie(w)
			s.redirectToLogin(w, r)
			return
		}
		data["Flash"] = flashMessage{"danger", backendDetail(err)}
		s.render(w, "scaffold", "layout", data)
		return
	}

	// dry-run each generated file, so a generator bug shows up here rather
	// than as a puzzling refusal at save time
	type reviewed struct {
		GeneratedFile
		DryRun *DryRunResult
		Error  string
	}
	out := make([]reviewed, 0, len(files))
	for _, f := range files {
		item := reviewed{GeneratedFile: f}
		res, err := s.backend.DryRun(r.Context(), token, DryRunRequest{
			Name: f.Name, Source: f.Source, Mode: f.DryRunMode(),
		})
		if err != nil {
			item.Error = backendDetail(err)
		} else {
			item.DryRun = res
		}
		out = append(out, item)
	}

	data["Generated"] = out
	data["Warnings"] = warnings
	data["Flash"] = flashMessage{"success",
		"Generated and dry-run against the live log. Nothing has been written — open each file in the editor to save it."}
	s.render(w, "scaffold", "layout", data)
}

// parseScaffoldForm builds the domain model from the wizard's fields.
//
// The wizard collects commands as parallel arrays (name, event, fields, …)
// because that is what a form can express; the model it produces is the same
// one the M14 importer will build from a schema document.
func parseScaffoldForm(r *http.Request) (map[string]any, error) {
	if err := r.ParseForm(); err != nil {
		return nil, errors.New("could not read the form")
	}
	aggregate := strings.TrimSpace(r.PostFormValue("aggregate"))
	if aggregate == "" {
		return nil, errors.New("name the aggregate — it is the stream family every command writes to")
	}

	names := r.PostForm["commandName"]
	events := r.PostForm["commandEvent"]
	fieldSpecs := r.PostForm["commandFields"]
	once := r.PostForm["commandOnce"]

	commands := make([]scaffoldCommand, 0, len(names))
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue // an empty row is a row the operator did not fill in
		}
		cmd := scaffoldCommand{Name: name}
		eventName := ""
		if i < len(events) {
			eventName = strings.TrimSpace(events[i])
		}
		if eventName == "" {
			return nil, fmt.Errorf("command %q needs the event it records", name)
		}
		if i < len(fieldSpecs) {
			fields, err := parseFieldSpec(fieldSpecs[i])
			if err != nil {
				return nil, fmt.Errorf("command %q: %w", name, err)
			}
			cmd.Fields = fields
		}
		// A command may record more than one event — "PaymentAccepted,
		// PaymentRefused" — because the model supports it and a form that
		// did not would make that capability unreachable from the wizard.
		// Which one applies is the author's rule; the generator says so and
		// the warnings callout counts it.
		for _, name := range splitList(eventName) {
			// copy the command's fields onto the event, and say explicitly
			// when there are none — an event with no fields and no NoFields
			// reads as "nobody specified this yet", which is not what the
			// form meant
			cmd.Events = append(cmd.Events, scaffoldEvent{
				Name:     name,
				Fields:   cmd.Fields,
				NoFields: len(cmd.Fields) == 0,
			})
		}
		if len(cmd.Events) == 0 {
			return nil, fmt.Errorf("command %q needs the event it records", name)
		}
		// the create checkbox posts the row index it belongs to
		for _, v := range once {
			if v == strconv.Itoa(i) {
				cmd.Once = true
			}
		}
		cmd.RequiresExisting = !cmd.Once
		commands = append(commands, cmd)
	}
	if len(commands) == 0 {
		return nil, errors.New("add at least one command")
	}

	domain := map[string]any{"aggregate": aggregate, "commands": commands}

	if collection := strings.TrimSpace(r.PostFormValue("collection")); collection != "" {
		key := strings.TrimSpace(r.PostFormValue("key"))
		if key == "" {
			key = aggregate + "Id"
		}
		fields, err := parseFieldSpec(r.PostFormValue("readModelFields"))
		if err != nil {
			return nil, fmt.Errorf("read model: %w", err)
		}
		domain["readModels"] = []map[string]any{{
			"collection": collection, "key": key, "fields": fields,
		}}
	}
	return domain, nil
}

// splitList reads "A, B" or "A B" into names, which is how people type a
// short list into a single-line field.
func splitList(spec string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t'
	}) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// parseFieldSpec reads "title:text, priority:number" into field objects.
// A bare name defaults to text, which is what people type.
func parseFieldSpec(spec string) ([]map[string]string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	var out []map[string]string
	for _, part := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, typ, found := strings.Cut(part, ":")
		if !found {
			typ = "text"
		}
		if name == "" {
			return nil, fmt.Errorf("%q is not a field: write name:type", part)
		}
		out = append(out, map[string]string{"name": name, "type": typ})
	}
	return out, nil
}

// ---- dead-letter actions ----

// deadLetterRetry re-delivers one dead letter through the backend's current
// function code.
func (s *server) deadLetterRetry(w http.ResponseWriter, r *http.Request, token string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid dead letter id", http.StatusBadRequest)
		return
	}
	res, err := s.backend.RetryDeadLetter(r.Context(), token, id)
	s.afterDeadLetterAction(w, r, token, retryFlash(res), err)
}

// deadLetterRetryAll re-delivers every pending dead letter.
func (s *server) deadLetterRetryAll(w http.ResponseWriter, r *http.Request, token string) {
	results, err := s.backend.RetryAllDeadLetters(r.Context(), token)

	flash := flashMessage{}
	if err == nil {
		resolved := 0
		for _, res := range results {
			if res.Resolved {
				resolved++
			}
		}
		switch {
		case len(results) == 0:
			flash = flashMessage{"neutral", "Nothing pending to retry."}
		case resolved == len(results):
			flash = flashMessage{"success", fmt.Sprintf("Re-delivered %d dead letters; all resolved.", resolved)}
		default:
			flash = flashMessage{"warning", fmt.Sprintf(
				"Re-delivered %d dead letters: %d resolved, %d still failing (see the error details).",
				len(results), resolved, len(results)-resolved)}
		}
	}
	s.afterDeadLetterAction(w, r, token, flash, err)
}

// deadLetterDismiss resolves a dead letter without re-delivering it.
func (s *server) deadLetterDismiss(w http.ResponseWriter, r *http.Request, token string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid dead letter id", http.StatusBadRequest)
		return
	}
	err = s.backend.DismissDeadLetter(r.Context(), token, id)
	s.afterDeadLetterAction(w, r, token,
		flashMessage{"neutral", fmt.Sprintf("Dead letter #%d dismissed without retrying.", id)}, err)
}

// projectionRebuild asks the backend to rebuild a projection. The backend
// only records it; its engine wipes and replays the projection between its
// passes, so the row shows the rebuild as it happens (the checkpoint drops
// and catches up again) on the table's own poll.
func (s *server) projectionRebuild(w http.ResponseWriter, r *http.Request, token string) {
	name := r.PathValue("name")
	err := s.backend.RequestRebuild(r.Context(), token, name)
	w.Header().Set("Vary", "HX-Request")
	if errors.Is(err, ErrUnauthorized) {
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return
	}
	if !isHTMX(r) {
		http.Redirect(w, r, "/consumers", http.StatusSeeOther)
		return
	}
	flash := flashMessage{"success", "Rebuild of " + name + " requested. The engine wipes it and replays the log on its next pass; its read model is partial until it catches up."}
	if err != nil {
		flash = flashMessage{"danger", "The rebuild request failed: " + err.Error()}
	}
	data := map[string]any{"Poll": livePoll, "Fragment": true, "Flash": flash}
	cat, err := s.backend.Catalog(r.Context(), token)
	if msg, handled := s.fragmentBackendErr(w, r, err); handled {
		return
	} else if msg != "" {
		data["Error"] = msg
	} else {
		checkpoints(data, cat)
	}
	s.render(w, "consumers", "checkpoints-body", data)
}

// flashMessage is the one-line outcome shown above the dead-letter table.
type flashMessage struct {
	Variant string
	Text    string
}

// retryFlash turns a retry outcome into its message. A retry that fails
// again is the ordinary case — the backend answers 200 with resolved=false —
// so it reads as a result, not as an error.
func retryFlash(res *DeadLetterResult) flashMessage {
	if res == nil {
		return flashMessage{}
	}
	if res.Resolved {
		return flashMessage{"success", fmt.Sprintf("Dead letter #%d re-delivered and resolved.", res.ID)}
	}
	return flashMessage{"danger", fmt.Sprintf(
		"Dead letter #%d still failing after %d attempts: %s", res.ID, res.Attempts, res.Error)}
}

// afterDeadLetterAction re-renders the dead-letter panel with the outcome.
// htmx swaps just that panel; a plain form post goes back to the page.
func (s *server) afterDeadLetterAction(w http.ResponseWriter, r *http.Request, token string, flash flashMessage, err error) {
	w.Header().Set("Vary", "HX-Request")

	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			clearAuthCookie(w)
			s.redirectToLogin(w, r)
			return
		}
		flash = flashMessage{"danger", "The action failed: " + err.Error()}
	}

	includeResolved := r.URL.Query().Get("all") == "1"
	if !isHTMX(r) {
		target := "/consumers"
		if includeResolved {
			target += "?all=1"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	s.renderDeadLetterPanel(w, r, token, includeResolved, flash)
}

// ---- htmx fragments ----

// overviewFragment re-renders the mode banner and the totals cards.
func (s *server) overviewFragment(w http.ResponseWriter, r *http.Request, token string) {
	data := map[string]any{"Poll": livePoll}
	cat, err := s.backend.Catalog(r.Context(), token)
	if msg, handled := s.fragmentBackendErr(w, r, err); handled {
		return
	} else if msg != "" {
		data["Error"] = msg
	} else {
		liveOverview(data, cat)
	}
	s.render(w, "overview", "overview-live", data)
}

// checkpointsFragment re-renders the consumer checkpoints table body.
//
// Fragment=true lets the template add its out-of-band riders (the head-of-log
// and pending-dead-letters figures that live outside the table): inside the
// page's own <table> those elements would be invalid markup.
func (s *server) checkpointsFragment(w http.ResponseWriter, r *http.Request, token string) {
	data := map[string]any{"Poll": livePoll, "Fragment": true}
	cat, err := s.backend.Catalog(r.Context(), token)
	if msg, handled := s.fragmentBackendErr(w, r, err); handled {
		return
	} else if msg != "" {
		data["Error"] = msg
	} else {
		checkpoints(data, cat)
	}
	s.render(w, "consumers", "checkpoints-body", data)
}

// deadLettersFragment re-renders the dead-letter panel (the Refresh button).
func (s *server) deadLettersFragment(w http.ResponseWriter, r *http.Request, token string) {
	s.renderDeadLetterPanel(w, r, token, r.URL.Query().Get("all") == "1", flashMessage{})
}

func (s *server) renderDeadLetterPanel(w http.ResponseWriter, r *http.Request, token string, includeResolved bool, flash flashMessage) {
	data := map[string]any{"IncludeResolved": includeResolved, "Flash": flash}
	letters, err := s.backend.DeadLetters(r.Context(), token, includeResolved)
	if msg, handled := s.fragmentBackendErr(w, r, err); handled {
		return
	} else if msg != "" {
		data["Error"] = msg
	} else {
		data["DeadLetters"] = letters
	}
	s.render(w, "consumers", "deadletters-panel", data)
}

// fragmentBackendErr adjudicates a backend failure for a fragment response.
//
// An expired session is answered here and reported as handled: a fragment
// must never carry a whole sign-in page into a table body. Any other failure
// comes back as a message to render INSIDE the fragment — which keeps its own
// polling attributes, so the panel heals itself once the backend answers
// again. err == nil yields ("", false): render normally.
func (s *server) fragmentBackendErr(w http.ResponseWriter, r *http.Request, err error) (msg string, handled bool) {
	switch {
	case err == nil:
		return "", false
	case errors.Is(err, ErrUnauthorized):
		clearAuthCookie(w)
		s.redirectToLogin(w, r)
		return "", true
	default:
		return "Could not reach the pocketcqrs backend: " + err.Error(), false
	}
}

func (s *server) renderPlaceholder(w http.ResponseWriter, title, active, heading, text, variant string) {
	data := s.base(title, active)
	data["Heading"] = heading
	data["Text"] = text
	data["Variant"] = variant
	s.render(w, "placeholder", "layout", data)
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
