// Package queryroute serves a read model over HTTP: one generated route
// per read model, at /api/cqrs/rm/{collection}. It is the read path for
// personal data — the port of dotnetcqrs's generated read-model query
// routes — and works the same for a read model without any.
//
// A query is a GET with its terms in the query string, or a POST with the
// same terms as a JSON object body ({"email":"a@b.example","perPage":20}:
// each value a string, a number, true or false, one per term; 64 KiB at most), so a
// search by a personal field never has to be in a URL. Both answer the
// same: the same access rules, paging, reveals, errors and body. A body
// that is not such an object is 400. Config.RefusePersonalTermsInURL
// (off by default; to be turned on once callers have moved, decided
// 2026-11-21) makes a GET searching a personal field a 400 naming POST.
// A generated host builds Config in generated code, so a deployment turns
// it on without code instead: Register also turns it on when the
// environment variable CQRS_REFUSE_PERSONAL_TERMS_IN_URL is "1" or "true"
// (as dotnetcqrs reads Cqrs:RefusePersonalTermsInUrl from configuration).
//
// What it guarantees (decided 2026-10-06):
//
//   - Authorization is the read model's requiredRole, resolved by the same
//     kind of host hook the command side uses (ResolveOwnRole). Superusers
//     see every row.
//   - Self-access: a caller without the role may still read the rows whose
//     subject column holds their own subject id, when the host sets the
//     default-off SubjectOf hook — a person reading their own data (GDPR
//     Art. 15). Only for a read model whose pii columns share one subject
//     column, so a row can't also carry someone else's personal data.
//   - Personal data is revealed per page with one decrypt-batch per data
//     subject (package pii's Buffer and per-process Cache). An erased value
//     is {"$redacted":true}, distinct from null. A pii cell that isn't an
//     envelope fails closed.
//   - A pii column can't be filtered or sorted on: it is ciphertext, so the
//     comparison would be meaningless (400, not a silent empty result).
//   - Registering the route for a collection with pii columns makes it the
//     only read path: the collection's List and View rules are forced to
//     superuser-only, so PocketBase's own record API (list, view, realtime,
//     expand) refuses everyone else.
package queryroute

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/jamestryand/pocketcqrs/kms"
	"github.com/jamestryand/pocketcqrs/pii"
	"github.com/jamestryand/pocketcqrs/searchindex"
)

// RefusePersonalTermsInURLEnv names the environment variable that, set to
// "1" or "true", turns Config.RefusePersonalTermsInURL on for every read
// model Register serves.
const RefusePersonalTermsInURLEnv = "CQRS_REFUSE_PERSONAL_TERMS_IN_URL"

// refusePersonalTermsFromEnv reports whether RefusePersonalTermsInURLEnv
// asks for the refusal.
func refusePersonalTermsFromEnv() bool {
	v := strings.TrimSpace(os.Getenv(RefusePersonalTermsInURLEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// PathPrefix is where every read-model route lives.
const PathPrefix = "/api/cqrs/rm/"

// Spec is one read model's route, generated from the document.
type Spec struct {
	Collection string
	Key        string
	// Columns are returned in every row (the key included).
	Columns []string
	// PII maps each personal-data column to the column holding its subject.
	PII map[string]string
	// RequiredRole: any one of these roles reads every row. Empty: any
	// authenticated caller does — unless the read model holds personal
	// data, where empty means nobody but superusers (and, with SubjectOf,
	// each subject for their own rows): personal data is never readable by
	// default.
	RequiredRole []string
	// Public (schema 6.3.0): anyone, signed in or not, reads every row: the
	// read and live routes need no sign-in. Refused with personal data or
	// with any access rule.
	Public bool
	// SelfSubject is the column naming each row's data subject, from the
	// read model's selfAccess (schema 3.2.0): a caller without
	// RequiredRole sees the rows whose SelfSubject is their own subject id
	// (Config.SubjectOf). Every pii column must share it.
	SelfSubject string
	// SelfParam (selfAccess.param, 3.8.0) narrows any caller, role holders
	// too, to their own rows when the request carries it; its value is
	// ignored.
	SelfParam string
	// Grants are the read model's granting scopes (3.8.0): a caller without
	// RequiredRole also sees the rows each admits for their subject id.
	Grants []Grant
	// Match is the read model's match filters (schema 3.1.0): each Param is
	// a search, answered from search.db, even over a pii column.
	Match []searchindex.Field
}

// Grant is one granting scope: a row is admitted when a row of Collection
// has MatchField equal to the caller's subject id and SelectField equal to
// this row's LocalField (a team lead's teams, say).
type Grant struct {
	Collection, MatchField, SelectField, LocalField string
}

// hasAccessRules reports whether reading the collection depends on who the
// caller is.
func (s Spec) hasAccessRules() bool {
	return len(s.RequiredRole) > 0 || s.SelfSubject != "" || len(s.Grants) > 0
}

// Config is the host's part.
type Config struct {
	// PII is required when the spec has pii columns (pii.Wire returns it).
	PII *pii.Deps
	// ResolveOwnRole returns the caller's role ("" for none), as the
	// command side's authorize.Authorizer does.
	ResolveOwnRole func(auth *core.Record) string
	// SubjectOf returns the caller's own data-subject id ("" for none). nil
	// (the default) means no self-access.
	SubjectOf func(auth *core.Record) string
	// Indexes holds each read model's registered search (searchindex.Register),
	// by collection; required for a spec with Match filters.
	Indexes map[string]*searchindex.Index
	// RefusePersonalTermsInURL answers 400 to a GET whose query string
	// searches a personal-data match filter, telling the caller to send
	// the search as POST (its terms in the body), so a person's email or
	// address never sits in a URL, where access logs, proxies and browser
	// history keep it. Off by default while callers move to POST; it will
	// be turned on once they have (decided 2026-11-21). The live route
	// is refused the same. Register also turns it on when the environment variable
	// RefusePersonalTermsInURLEnv is "1" or "true", so a deployment whose
	// host builds Config in generated code can switch it on; the variable
	// never turns it off.
	RefusePersonalTermsInURL bool
	// Logger may be nil.
	Logger func(msg string, args ...any)
}

const (
	defaultPerPage = 50
	maxPerPage     = 500
)

// RedactedMarker is what an erased value reads as. The same shape
// dotnetcqrs returns, so a client sees one contract on both stacks.
var RedactedMarker = map[string]any{"$redacted": true}

func (s Spec) validate(cfg Config) error {
	cols := map[string]bool{}
	for _, c := range s.Columns {
		cols[c] = true
	}
	if !cols[s.Key] {
		return fmt.Errorf("queryroute %s: key %q is not a column", s.Collection, s.Key)
	}
	if s.Public && (len(s.PII) > 0 || s.hasAccessRules()) {
		return fmt.Errorf("queryroute %s: public, but it holds personal data or narrows who may read it", s.Collection)
	}
	for col, subj := range s.PII {
		if !cols[col] || !cols[subj] {
			return fmt.Errorf("queryroute %s: pii column %q and its subject %q must both be columns", s.Collection, col, subj)
		}
		if s.PII[subj] != "" {
			return fmt.Errorf("queryroute %s: subject column %q is itself pii", s.Collection, subj)
		}
	}
	if s.SelfSubject != "" {
		for _, subj := range s.PII {
			if subj != s.SelfSubject {
				return fmt.Errorf("queryroute %s: self-access needs every pii column to share subject %q", s.Collection, s.SelfSubject)
			}
		}
	}
	if len(s.PII) > 0 && (cfg.PII == nil || cfg.PII.KMS == nil) {
		return fmt.Errorf("queryroute %s: has personal-data columns but no pii.Deps (call pii.Wire)", s.Collection)
	}
	if len(s.Match) > 0 && cfg.Indexes[s.Collection] == nil {
		return fmt.Errorf("queryroute %s: has match filters but no registered search index (searchindex.Register)", s.Collection)
	}
	if len(s.RequiredRole) > 0 && cfg.ResolveOwnRole == nil {
		return fmt.Errorf("queryroute %s: declares requiredRole %v but no ResolveOwnRole hook", s.Collection, s.RequiredRole)
	}
	if (s.SelfSubject != "" || len(s.Grants) > 0) && cfg.SubjectOf == nil {
		return fmt.Errorf("queryroute %s: declares self or granted access but no SubjectOf hook", s.Collection)
	}
	if s.SelfSubject != "" && !cols[s.SelfSubject] {
		return fmt.Errorf("queryroute %s: self-access subject %q is not a column", s.Collection, s.SelfSubject)
	}
	if s.SelfParam != "" && s.SelfSubject == "" {
		return fmt.Errorf("queryroute %s: SelfParam needs a SelfSubject", s.Collection)
	}
	for _, g := range s.Grants {
		for _, name := range []string{g.Collection, g.MatchField, g.SelectField, g.LocalField} {
			if !identifier.MatchString(name) {
				return fmt.Errorf("queryroute %s: grant names %q, which is not an identifier", s.Collection, name)
			}
		}
		if !cols[g.LocalField] {
			return fmt.Errorf("queryroute %s: grant filters on %q, which is not a column", s.Collection, g.LocalField)
		}
	}
	return nil
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Register adds GET /api/cqrs/rm/{collection} and, for a collection with
// personal-data columns, locks PocketBase's own record API to superusers.
// It fails rather than serve a misconfigured route.
func Register(se *core.ServeEvent, spec Spec, cfg Config) error {
	if err := spec.validate(cfg); err != nil {
		return err
	}
	if cfg.Logger == nil {
		cfg.Logger = func(string, ...any) {}
	}
	if refusePersonalTermsFromEnv() {
		cfg.RefusePersonalTermsInURL = true
	}
	// the route applies the access rules; PocketBase's own record API
	// would serve the rows without them, so it is closed to all but
	// superusers whenever there are any (or the rows hold personal data)
	if len(spec.PII) > 0 || spec.hasAccessRules() {
		if err := LockRecordAPI(se.App, spec.Collection, cfg.Logger); err != nil {
			return err
		}
	}
	read := se.Router.GET(PathPrefix+spec.Collection, func(re *core.RequestEvent) error {
		return serve(re, spec, cfg)
	})
	// the same query with its terms in the body, so a search by a personal
	// field never has to be in a URL
	search := se.Router.POST(PathPrefix+spec.Collection, func(re *core.RequestEvent) error {
		return servePost(re, spec, cfg)
	})
	// its live route: the same result, pushed when it changes (see live).
	// A read model whose record API is locked gets no PocketBase realtime,
	// so this is how a screen stays current for it.
	hubOf(se.App).watch(se.App, spec, cfg)
	lv := se.Router.GET(PathPrefix+spec.Collection+LiveSuffix, func(re *core.RequestEvent) error {
		query := re.Request.URL.Query()
		if refused := personalTermsInURL(spec, cfg, query); refused != "" {
			return re.JSON(failed(http.StatusBadRequest, refused))
		}
		return live(re, spec, cfg, query)
	})
	// QUERY (the HTTP QUERY method, IETF httpbis draft: safe and idempotent, its terms in the body; hub QUESTIONS
	// DC1, the user's suggestion): the read and its live stream with the terms in a JSON object body, as POST takes
	// them, so a search by a personal field is never in a URL and can still be followed
	query := se.Router.Route(MethodQuery, PathPrefix+spec.Collection, func(re *core.RequestEvent) error {
		return servePost(re, spec, cfg)
	})
	lq := se.Router.Route(MethodQuery, PathPrefix+spec.Collection+LiveSuffix, func(re *core.RequestEvent) error {
		terms, status, msg := termsOf(re)
		if status != 0 {
			return re.JSON(failed(status, msg))
		}
		return live(re, spec, cfg, terms)
	})
	// a public read model (schema 6.3.0) is read without signing in; every
	// other one needs a signed-in caller, whose access answer() then decides
	if !spec.Public {
		read.Bind(apis.RequireAuth())
		search.Bind(apis.RequireAuth())
		lv.Bind(apis.RequireAuth())
		query.Bind(apis.RequireAuth())
		lq.Bind(apis.RequireAuth())
	}
	return nil
}

// LockRecordAPI forces a collection's List and View rules to superuser-only
// (nil), so PocketBase's record API — list, view, realtime and expand from
// another collection — refuses everyone but superusers. Idempotent; logs
// when it changes a rule, because it overrides what a migration set.
func LockRecordAPI(app core.App, collection string, logger func(string, ...any)) error {
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		return fmt.Errorf("queryroute: collection %q: %w", collection, err)
	}
	if col.ListRule == nil && col.ViewRule == nil {
		return nil
	}
	col.ListRule, col.ViewRule = nil, nil
	if err := app.Save(col); err != nil {
		return fmt.Errorf("queryroute: locking %q to superusers: %w", collection, err)
	}
	if logger != nil {
		logger("queryroute: collection holds personal data; its List/View rules were set to superuser-only "+
			"so the generated read route is the only way to read it", "collection", collection)
	}
	return nil
}

// answer is the route's result for this request and these terms (the GET's
// query string or the POST's body, one shape): its status and its JSON
// body. The read route sends it once; the live route sends it again
// whenever it changes, so all of them apply the same access rules. terms
// is not changed.
func answer(re *core.RequestEvent, spec Spec, cfg Config, terms url.Values) (int, any) {
	// who may see what (the whole rule of schema 3.8.0): a role holder sees
	// every row; anyone else their own rows (SelfSubject) and those a
	// granting scope admits for their subject id; with none of those, a
	// read model holding personal data is superusers' only
	subjectOf := func() string {
		if cfg.SubjectOf == nil || re.Auth == nil || re.HasSuperuserAuth() {
			return ""
		}
		return cfg.SubjectOf(re.Auth)
	}
	var access []string
	params := dbx.Params{}
	if !re.HasSuperuserAuth() && (spec.hasAccessRules() || len(spec.PII) > 0) {
		role := ""
		if cfg.ResolveOwnRole != nil {
			role = cfg.ResolveOwnRole(re.Auth)
		}
		if !hasRole(spec.RequiredRole, role) {
			subject := subjectOf()
			if subject == "" || (spec.SelfSubject == "" && len(spec.Grants) == 0) {
				return failed(http.StatusForbidden, "not authorized to read "+spec.Collection)
			}
			params["self"] = subject
			if spec.SelfSubject != "" {
				access = append(access, spec.SelfSubject+" = {:self}")
			}
			for i, g := range spec.Grants {
				// one aliased join per grant: both conditions on one row
				via := fmt.Sprintf("@collection.%s:grant%d", g.Collection, i)
				access = append(access, fmt.Sprintf("(%s.%s ?= {:self} && %s.%s ?= %s)",
					via, g.MatchField, via, g.SelectField, g.LocalField))
			}
		}
	}

	query := make(url.Values, len(terms)) // answer deletes the terms it has used
	for k, v := range terms {
		query[k] = v
	}
	// selfAccess.param narrows anyone, role holders too, to their own rows
	narrowToSelf := false
	if spec.SelfParam != "" {
		if _, ok := query[spec.SelfParam]; ok {
			delete(query, spec.SelfParam)
			subject := subjectOf()
			if subject == "" {
				return http.StatusOK, map[string]any{"items": []map[string]any{}, "page": 1, "perPage": defaultPerPage}
			}
			params["self"] = subject
			narrowToSelf = true
		}
	}
	// match filters first: each is a search in search.db, narrowing the page
	// to the row keys every one of them found
	var keys []string
	searched := false
	for _, f := range spec.Match {
		terms, ok := query[f.Param]
		if !ok {
			continue
		}
		delete(query, f.Param)
		found, err := cfg.Indexes[spec.Collection].Search(re.Request.Context(), f, terms[0])
		var bad *searchindex.BadTermError
		switch {
		case errors.As(err, &bad):
			return failed(http.StatusBadRequest, bad.Msg)
		case errors.Is(err, searchindex.ErrTooBroad):
			return failed(http.StatusBadRequest, fmt.Sprintf("'%s' matches too many rows; narrow the search", f.Param))
		case kms.IsUnavailable(err):
			re.Response.Header().Set("Retry-After", "1")
			return failed(http.StatusServiceUnavailable, "search is unavailable: the key service could not hash the term")
		case err != nil:
			return failed(http.StatusInternalServerError, "search failed: "+err.Error())
		}
		if !searched {
			keys, searched = found, true
		} else {
			keys = intersect(keys, found)
		}
	}
	page, perPage := 1, defaultPerPage
	if searched && len(keys) == 0 {
		return http.StatusOK, map[string]any{"items": []map[string]any{}, "page": page, "perPage": perPage}
	}

	col, err := re.App.FindCachedCollectionByNameOrId(spec.Collection)
	if err != nil {
		return failed(http.StatusInternalServerError, "query failed: "+err.Error())
	}
	filter, queryParams, sortExpr, page, perPage, err := parseQuery(query, spec, col)
	if err != nil {
		return failed(http.StatusBadRequest, err.Error())
	}
	if sortExpr == "" {
		// a stable order: pages don't shuffle, and a live view doesn't push
		// the same rows again because SQLite returned them differently
		sortExpr = spec.Key
	}
	for k, v := range params {
		queryParams[k] = v
	}
	params = queryParams
	if searched {
		or := make([]string, len(keys))
		for i, k := range keys {
			p := "k" + strconv.Itoa(i)
			or[i] = spec.Key + " = {:" + p + "}"
			params[p] = k
		}
		filter = append(filter, "("+strings.Join(or, " || ")+")")
	}
	if len(access) > 0 {
		filter = append(filter, "("+strings.Join(access, " || ")+")")
	}
	if narrowToSelf {
		filter = append(filter, spec.SelfSubject+" = {:self}")
	}

	records, err := re.App.FindRecordsByFilter(spec.Collection, strings.Join(filter, " && "), sortExpr,
		perPage, (page-1)*perPage, params)
	if err != nil {
		return failed(http.StatusInternalServerError, "query failed: "+err.Error())
	}

	rows := make([]map[string]any, len(records))
	var buf *pii.Buffer
	if len(spec.PII) > 0 {
		buf = pii.NewBuffer(cfg.PII.KMS, cfg.PII.Cache)
	}
	for i, rec := range records {
		row := make(map[string]any, len(spec.Columns))
		for _, col := range spec.Columns {
			if _, isPII := spec.PII[col]; isPII {
				if err := queueReveal(buf, row, col, rec.GetString(col)); err != nil {
					cfg.Logger("queryroute: personal-data column does not hold an envelope", "collection", spec.Collection, "column", col, "error", err)
					return failed(http.StatusInternalServerError, fmt.Sprintf("%s.%s does not hold encrypted data; refusing to serve it", spec.Collection, col))
				}
				continue
			}
			row[col] = rec.Get(col)
		}
		rows[i] = row
	}
	if buf != nil {
		if err := buf.Flush(re.Request.Context()); err != nil {
			if kms.IsUnavailable(err) {
				re.Response.Header().Set("Retry-After", "1")
				return failed(http.StatusServiceUnavailable, "dependency unavailable: the key service is unavailable; retry later")
			}
			return failed(http.StatusInternalServerError, "revealing personal data failed: "+err.Error())
		}
	}
	return http.StatusOK, map[string]any{"items": rows, "page": page, "perPage": perPage}
}

func serve(re *core.RequestEvent, spec Spec, cfg Config) error {
	query := re.Request.URL.Query()
	if refused := personalTermsInURL(spec, cfg, query); refused != "" {
		return re.JSON(failed(http.StatusBadRequest, refused))
	}
	return re.JSON(answer(re, spec, cfg, query))
}

// MethodQuery is the HTTP QUERY method: a safe, idempotent request whose terms are its body.
const MethodQuery = "QUERY"

// personalTermsInURL is why a GET (the read or its live stream) is refused when RefusePersonalTermsInURL is on and
// its query string searches a personal field, or "" when it is not. Before v0.36.0 the live stream was not checked.
func personalTermsInURL(spec Spec, cfg Config, query url.Values) string {
	if !cfg.RefusePersonalTermsInURL {
		return ""
	}
	for _, f := range spec.Match {
		if _, ok := query[f.Param]; ok && f.PII {
			return fmt.Sprintf("'%s' searches personal data, which must not be in a URL: send the search as POST or "+
				"QUERY %s%s (or QUERY %s%s%s to follow it) with the terms in a JSON object body", f.Param, PathPrefix,
				spec.Collection, PathPrefix, spec.Collection, LiveSuffix)
		}
	}
	return ""
}

// maxQueryBody caps a POST query's body: its terms are a few short values.
const maxQueryBody = 64 << 10

// servePost answers a query whose terms are a JSON object body instead of
// the query string: the same keys, each value a string, a number, true or false.
func servePost(re *core.RequestEvent, spec Spec, cfg Config) error {
	terms, status, msg := termsOf(re)
	if status != 0 {
		return re.JSON(failed(status, msg))
	}
	return re.JSON(answer(re, spec, cfg, terms))
}

// termsOf reads a POST query's body as the query string it stands for. An
// empty body is no terms, as on the command route.
func termsOf(re *core.RequestEvent) (url.Values, int, string) {
	const notObject = "the body must be a JSON object of query terms, each a string, a number, true or false"
	raw, err := io.ReadAll(http.MaxBytesReader(re.Response, re.Request.Body, maxQueryBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("the body is over %d bytes", maxQueryBody)
	case err != nil:
		return nil, http.StatusBadRequest, "reading the body: " + err.Error()
	}
	terms := url.Values{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return terms, 0, ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var body any
	if err := dec.Decode(&body); err != nil {
		return nil, http.StatusBadRequest, notObject
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, http.StatusBadRequest, notObject
	}
	obj, ok := body.(map[string]any)
	if !ok {
		return nil, http.StatusBadRequest, notObject
	}
	for k, v := range obj {
		switch v := v.(type) {
		case string:
			terms.Set(k, v)
		case json.Number:
			terms.Set(k, v.String())
		case bool:
			terms.Set(k, strconv.FormatBool(v))
		default:
			// the query string takes one value per term, so a list is refused
			// rather than read as its first value
			return nil, http.StatusBadRequest, fmt.Sprintf("'%s' must be a string, a number, true or false", k)
		}
	}
	return terms, 0, ""
}

func failed(status int, msg string) (int, any) {
	return status, map[string]string{"error": msg}
}

// queueReveal reads one pii cell: empty is null, an erased envelope is the
// redacted marker, anything else is queued for the page's single flush.
// Plaintext in a pii column is an error: fail closed, never serve it.
func queueReveal(buf *pii.Buffer, row map[string]any, col, cell string) error {
	if strings.TrimSpace(cell) == "" || cell == "null" {
		row[col] = nil
		return nil
	}
	if !pii.IsEnvelope([]byte(cell)) {
		return errors.New("not a $pii envelope")
	}
	subject, cipher, hasCipher, err := pii.ParseEnvelope([]byte(cell))
	if err != nil {
		return err
	}
	if !hasCipher {
		row[col] = RedactedMarker
		return nil
	}
	buf.RevealRaw(subject, cipher, func(plain []byte, redacted bool) {
		if redacted {
			row[col] = RedactedMarker
			return
		}
		var v any
		if err := json.Unmarshal(plain, &v); err != nil {
			row[col] = string(plain)
			return
		}
		row[col] = v
	})
	return nil
}

func intersect(a, b []string) []string {
	in := make(map[string]bool, len(b))
	for _, k := range b {
		in[k] = true
	}
	var out []string
	for _, k := range a {
		if in[k] {
			out = append(out, k)
		}
	}
	return out
}

func hasRole(roles []string, role string) bool {
	if role == "" {
		return false
	}
	for _, r := range roles {
		if strings.EqualFold(r, role) {
			return true
		}
	}
	return false
}

// parseQuery turns query params into a PocketBase filter over plain
// columns. Column names only ever come from the spec, values only ever
// travel as bound params. A pii column can't be filtered or sorted on; an
// unknown param is an error rather than silently ignored, and so is a value
// its column cannot hold: compared as it is, it would find nothing.
func parseQuery(q map[string][]string, spec Spec, col *core.Collection) (filter []string, params dbx.Params, sortExpr string, page, perPage int, err error) {
	params = dbx.Params{}
	page, perPage = 1, defaultPerPage
	plain := map[string]bool{}
	for _, c := range spec.Columns {
		if _, isPII := spec.PII[c]; !isPII {
			plain[c] = true
		}
	}
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	sort.Strings(names)
	for i, name := range names {
		val := q[name][0]
		switch {
		case name == "page" || name == "perPage":
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 {
				return nil, nil, "", 0, 0, fmt.Errorf("%s must be a positive integer", name)
			}
			if name == "page" {
				page = n
			} else {
				perPage = min(n, maxPerPage)
			}
		case name == "sort":
			col := strings.TrimLeft(val, "-+")
			if _, isPII := spec.PII[col]; isPII {
				return nil, nil, "", 0, 0, fmt.Errorf("'%s' is personal data and is stored encrypted, so it cannot be sorted on", col)
			}
			if !plain[col] {
				return nil, nil, "", 0, 0, fmt.Errorf("cannot sort on unknown column '%s'", col)
			}
			sortExpr = val
		case spec.PII[name] != "":
			return nil, nil, "", 0, 0, fmt.Errorf("'%s' is personal data and is stored encrypted, so it cannot be used as a query filter", name)
		case plain[name]:
			p := "p" + strconv.Itoa(i)
			var expr string
			if expr, err = compare(col.Fields.GetByName(name), name, val, p, params); err != nil {
				return nil, nil, "", 0, 0, err
			}
			filter = append(filter, expr)
		default:
			return nil, nil, "", 0, 0, fmt.Errorf("unknown query parameter '%s'", name)
		}
	}
	return filter, params, sortExpr, page, perPage, nil
}

// instants are the ways a term may write a moment: as RFC 3339, or as a row shows it.
var instants = []string{time.RFC3339, "2006-01-02 15:04:05Z07:00"}

// compare is the filter for one term, its value read as what the column holds and bound under p.
func compare(field core.Field, name, val, p string, params dbx.Params) (string, error) {
	equal := name + " = {:" + p + "}"
	switch field.(type) {
	case *core.BoolField:
		switch strings.ToLower(val) {
		case "true", "1":
			params[p] = true
		case "false", "0":
			params[p] = false
		default:
			return "", fmt.Errorf("'%s' must be true or false", name)
		}
	case *core.NumberField:
		n, err := strconv.ParseFloat(val, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", fmt.Errorf("'%s' must be a number", name)
		}
		params[p] = n
	case *core.DateField:
		if val == "" { // no date yet
			return name + " = ''", nil
		}
		if day, err := time.Parse(time.DateOnly, val); err == nil { // the whole of it
			params[p], params[p+"end"] = day.Format(types.DefaultDateLayout), day.AddDate(0, 0, 1).Format(types.DefaultDateLayout)
			return "(" + name + " >= {:" + p + "} && " + name + " < {:" + p + "end})", nil
		}
		for _, layout := range instants {
			if at, err := time.Parse(layout, val); err == nil {
				params[p] = at.UTC().Format(types.DefaultDateLayout)
				return equal, nil
			}
		}
		return "", fmt.Errorf("'%s' must be a day (2026-12-28) or a moment (2026-12-28T09:30:00Z)", name)
	default:
		params[p] = val
	}
	return equal, nil
}
