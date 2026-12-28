package signin

import (
	"context"
	"database/sql"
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

// EnsureCollection makes the collection, closed to everyone and with every
// sign-in of PocketBase's own off: nobody can register in it, and nobody in it
// can be given a token of this program's, which would outlast their sign-in.
func (v *Verifier) EnsureCollection(app core.App) error {
	col, err := app.FindCollectionByNameOrId(CollectionName)
	changed := err != nil
	if err != nil {
		col = core.NewAuthCollection(CollectionName)
		col.PasswordAuth.Enabled = false
		col.OTP.Enabled = false
		col.OAuth2.Enabled = false
		col.AuthRule = nil // PocketBase issues and renews no token for it
		if f, ok := col.Fields.GetByName(core.FieldNameEmail).(*core.EmailField); ok {
			f.Required = false
		}
		if f, ok := col.Fields.GetByName(core.FieldNameId).(*core.TextField); ok {
			f.Pattern, f.AutogeneratePattern = "^"+idPattern+"$", idPattern
			f.Min, f.Max = idLength, idLength
		}
	} else if !col.IsAuth() {
		return fmt.Errorf("signin: collection %q exists and is not an auth collection", CollectionName)
	}
	for _, name := range []string{v.cfg.RoleField, v.cfg.SubjectField} {
		if name != "" && col.Fields.GetByName(name) == nil {
			col.Fields.Add(&core.TextField{Name: name})
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return app.Save(col)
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
				return re.Next()
			}
			token := bearer(re.Request)
			if token == "" {
				return re.Next()
			}
			id, until, err := v.Verify(re.Request.Context(), token)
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
			rec, err := v.record(re.App, id)
			if err != nil {
				return re.InternalServerError("", err)
			}
			re.Auth = rec
			if re.Request.Method == http.MethodGet {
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
func (v *Verifier) record(app core.App, id string) (*core.Record, error) {
	want := map[string]string{v.cfg.RoleField: v.cfg.Role}
	if v.cfg.SubjectField != "" {
		want[v.cfg.SubjectField] = id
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
		if made, again := app.FindRecordById(CollectionName, id); again == nil && made.GetString(v.cfg.RoleField) == v.cfg.Role {
			return made, nil
		}
		return nil, fmt.Errorf("signin: %w", err)
	}
	return rec, nil
}

// bearer mirrors PocketBase's own reading of the header.
func bearer(r *http.Request) string {
	token := r.Header.Get("Authorization")
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		return token[7:]
	}
	return token
}
