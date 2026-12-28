package signin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
)

// CollectionName is the auth collection a caller signed in this way belongs to,
// never users, roles or _superusers. A row is a caller's id and role and no
// more. It is there because PocketBase's access rules (@request.auth.role) look
// the caller up; it decides nothing, and a node without it makes the same one.
const CollectionName = "outside_users"

// EnsureCollection makes the collection, and at every start shuts it again:
// closed to everyone, with every sign-in of PocketBase's own off, so nobody can
// register in it or be given a token of this program's, which would outlast
// their sign-in. One this package did not make is refused: its rows would be
// callers this deployment never named.
func (v *Verifier) EnsureCollection(app core.App) error {
	col, err := app.FindCollectionByNameOrId(CollectionName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("signin: %w", err)
	}
	if err != nil {
		col = core.NewAuthCollection(CollectionName)
		if f, ok := col.Fields.GetByName(core.FieldNameId).(*core.TextField); ok {
			f.Pattern, f.AutogeneratePattern = "^"+idPattern+"$", idPattern
			f.Min, f.Max = idLength, idLength
		}
	} else if f, ok := col.Fields.GetByName(core.FieldNameId).(*core.TextField); !col.IsAuth() || !ok || f.Pattern != "^"+idPattern+"$" {
		return fmt.Errorf("signin: there is already a collection %q, made for something else: rename it", CollectionName)
	}
	before, err := json.Marshal(col)
	if err != nil {
		return fmt.Errorf("signin: %w", err)
	}

	col.ListRule, col.ViewRule, col.CreateRule, col.UpdateRule, col.DeleteRule, col.ManageRule = nil, nil, nil, nil, nil, nil
	col.AuthRule = nil // PocketBase issues and renews no token for it
	col.PasswordAuth.Enabled = false
	col.OTP.Enabled = false
	col.OAuth2.Enabled = false
	if f, ok := col.Fields.GetByName(core.FieldNameEmail).(*core.EmailField); ok {
		f.Required = false
	}
	for _, name := range []string{v.cfg.RoleField, v.cfg.SubjectField} {
		if name != "" && col.Fields.GetByName(name) == nil {
			col.Fields.Add(&core.TextField{Name: name})
		}
	}

	after, err := json.Marshal(col)
	if err != nil {
		return fmt.Errorf("signin: %w", err)
	}
	if !col.IsNew() && bytes.Equal(before, after) {
		return nil
	}
	if err := app.Save(col); err != nil {
		return fmt.Errorf("signin: collection %q: %w", CollectionName, err)
	}
	return nil
}

// shut are PocketBase's own routes that ask only for a caller and act on an
// account: these callers have none here. One would mail any address, one give a
// token of this program's own, and one renew it.
func shut(path string) bool {
	p := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(p) == 3 && p[0] == "api" && p[1] == "files" && p[2] == "token":
		return true
	case len(p) == 4 && p[0] == "api" && p[1] == "collections":
		return p[3] == "request-email-change" || p[3] == "auth-refresh"
	}
	return false
}

// Register makes a request carrying the sign-in server's token that person's.
//
// It runs after PocketBase's own token check and acts only when that found
// nobody (authverify.Register's place in the chain, and its reasons). Bind it
// before authverify's: a secondary has no need to ask its master about a token
// it can check itself.
func Register(e *core.ServeEvent, v *Verifier) {
	e.Router.Bind(&hook.Handler[*core.RequestEvent]{
		Id: "pcOutsideSignIn",
		Func: func(re *core.RequestEvent) error {
			if re.Auth != nil {
				if re.Auth.Collection().Name != CollectionName {
					return re.Next()
				}
				re.Auth = nil // only the sign-in server speaks for these
			}
			token := bearer(re.Request)
			if token == "" {
				return re.Next()
			}
			subject, until, err := v.subject(re.Request.Context(), token)
			switch {
			case errors.Is(err, ErrNotOurs):
				return re.Next()
			case errors.Is(err, ErrNoKeys):
				// not a 401: that would send the person to sign in again, at a
				// server that cannot be reached
				re.App.Logger().Warn("signin: cannot check a token", "error", err)
				re.Response.Header().Set("Retry-After", "10")
				return apis.NewApiError(http.StatusServiceUnavailable,
					"The sign-in cannot be checked: the sign-in server cannot be reached. Nothing was done.", nil)
			case err != nil:
				// as PocketBase does with a token of its own that does not hold:
				// the request goes on as nobody's, and what needs a caller
				// answers 401
				re.App.Logger().Debug("signin: token refused", "error", err)
				return re.Next()
			}
			if shut(re.Request.URL.Path) {
				return re.ForbiddenError("Someone signed in elsewhere has no account here.", nil)
			}
			rec, err := v.record(re.App, subject)
			if err != nil {
				return re.InternalServerError("", err)
			}
			re.Auth = rec
			switch re.Request.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				// something being done is not cut off half way
			default:
				// a view being followed ends with the sign-in it was opened with
				ctx, cancel := context.WithDeadline(re.Request.Context(), until.Add(leeway))
				defer cancel()
				re.Request = re.Request.WithContext(ctx)
			}
			return re.Next()
		},
	})
}

// record is the caller's row, made the first time they call and changed only
// when the deployment gives another role.
func (v *Verifier) record(app core.App, subject string) (*core.Record, error) {
	id := CallerID(v.cfg.Issuer, subject)
	want := map[string]string{v.cfg.RoleField: v.cfg.Role}
	if v.cfg.SubjectField != "" {
		want[v.cfg.SubjectField] = subject
	}
	rec, err := app.FindRecordById(CollectionName, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("signin: %w", err)
	}
	if err != nil {
		col, err := app.FindCachedCollectionByNameOrId(CollectionName)
		if err != nil {
			return nil, fmt.Errorf("signin: no collection %q: %w", CollectionName, err)
		}
		rec = core.NewRecord(col)
		rec.Id = id
		rec.SetRandomPassword() // PocketBase wants one; nobody knows it, and it opens nothing
	}
	changed := rec.IsNew()
	for field, value := range want {
		if rec.GetString(field) != value {
			rec.Set(field, value)
			changed = true
		}
	}
	if !changed {
		return rec, nil
	}
	if err := app.Save(rec); err != nil {
		// two first calls at once: the other one made it
		if made, again := app.FindRecordById(CollectionName, id); again == nil && holds(made, want) {
			return made, nil
		}
		return nil, fmt.Errorf("signin: %w", err)
	}
	return rec, nil
}

// holds reports a row that says all of want: one still naming somebody by an
// older id would put that id in events for good.
func holds(rec *core.Record, want map[string]string) bool {
	for field, value := range want {
		if rec.GetString(field) != value {
			return false
		}
	}
	return true
}

// bearer mirrors PocketBase's own reading of the header.
func bearer(r *http.Request) string {
	token := r.Header.Get("Authorization")
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		return token[7:]
	}
	return token
}
