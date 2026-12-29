package users

import (
	"fmt"
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

// A subject id of only spaces is nobody to a command and somebody to a read rule, which can only compare. None is stored.
func TestABlankSubjectIsNeverStored(t *testing.T) {
	app := freshApp(t)
	field := ""
	RefuseBlankSubject(app, &field)
	people := core.NewAuthCollection("buyers")
	people.Fields.Add(&core.TextField{Name: "subject"})
	plain := core.NewBaseCollection("notes")
	plain.Fields.Add(&core.TextField{Name: "subject"})
	for _, c := range []*core.Collection{people, plain} {
		if err := app.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	save := func(in *core.Collection, subject string) (*core.Record, error) {
		n++
		r := core.NewRecord(in)
		if in.IsAuth() {
			r.SetEmail(fmt.Sprintf("p%d@people.test", n))
			r.SetPassword("1234567890")
		}
		r.Set("subject", subject)
		return r, app.Save(r)
	}
	if _, err := save(people, "  "); err != nil {
		t.Errorf("no subject field is named, so it is an ordinary field: %v", err)
	}
	field = "subject"
	for _, blank := range []string{" ", "   ", "	", string(rune(160))} {
		if _, err := save(people, blank); err == nil {
			t.Errorf("%q was stored as a subject", blank)
		}
	}
	for _, fine := range []string{"", "ann-1", "ann 1"} {
		if _, err := save(people, fine); err != nil {
			t.Errorf("%q: %v", fine, err)
		}
	}
	if _, err := save(plain, "  "); err != nil {
		t.Errorf("nobody signs in from an ordinary collection: %v", err)
	}
	ann, err := save(people, "ann-1b")
	if err != nil {
		t.Fatal(err)
	}
	ann.Set("subject", " ")
	if err := app.Save(ann); err == nil {
		t.Error("a subject was changed to a blank one")
	}
}
