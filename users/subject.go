package users

import (
	"strings"

	validation "github.com/pocketbase/ozzo-validation/v4"
	"github.com/pocketbase/pocketbase/core"
)

// RefuseBlankSubject refuses to store a caller's subject id that is only
// spaces, in any auth collection. The commands take such a caller for one with
// no subject; a read rule can only compare, and would take the spaces for an
// id. field names the auth-record field (--cqrsSubjectField); it is read at
// each save, since flags are parsed after this is called. Empty: subjects are
// record ids, and nothing is refused.
func RefuseBlankSubject(app core.App, field *string) {
	app.OnRecordValidate().BindFunc(func(e *core.RecordEvent) error {
		if name := *field; name != "" && e.Record.Collection().IsAuth() {
			if s := e.Record.GetString(name); s != "" && strings.TrimSpace(s) == "" {
				return validation.Errors{name: validation.NewError("blank_subject", "A subject id cannot be only spaces; leave it empty for none.")}
			}
		}
		return e.Next()
	})
}
