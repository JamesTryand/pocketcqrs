package functions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
)

const purseJS = `//@trigger decider purse
//@handles PurseOpened YearOpened YearClosed PaidIn Spent
//@commands Open OpenYear CloseYear PayIn Spend
//@continues OpenYear previousId
//@carriesTo YearClosed nextId
function initialState() { return { open: false, left: 0, by: {} } }
function decide(command, state) {
  if (command.name === 'Spend' && command.payload.amount > state.left) throw new Error('only ' + state.left + ' left')
  const types = { Open: 'PurseOpened', OpenYear: 'YearOpened', CloseYear: 'YearClosed', PayIn: 'PaidIn', Spend: 'Spent' }
  return [{ type: types[command.name], data: command.payload }]
}
function evolve(state, event) {
  switch (event.type) {
    case 'PurseOpened': return { ...state, open: true }
    case 'PaidIn': return { ...state, left: state.left + event.data.amount, by: { ...state.by, [event.data.who]: event.data.amount } }
    case 'Spent': return { ...state, left: state.left - event.data.amount }
  }
  return state
}
`

func TestAJSDeciderBringsItsStateForward(t *testing.T) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	rt := NewGojaRuntime(nil)
	spec, err := LoadDeciderSource(rt, "purse.js", purseJS)
	if err != nil {
		t.Fatal(err)
	}
	reg := decider.NewRegistry(store)
	reg.RegisterUntyped("purse", spec.UntypedDecider())
	send := func(id, name, payload string) {
		t.Helper()
		if _, err := reg.Handle(ctx, "purse", id, decider.Command{Name: name, Payload: json.RawMessage(payload)}); err != nil {
			t.Fatalf("%s to %s: %v", name, id, err)
		}
	}
	send("a", "Open", `{}`)
	send("a", "PayIn", `{"amount":80,"who":"jo"}`)
	send("b", "OpenYear", `{"previousId":"a"}`)
	send("b", "PayIn", `{"amount":50.5,"who":"al"}`)
	before, err := DryRunDecider(store, spec, "b")
	if err != nil {
		t.Fatal(err)
	}
	send("a", "CloseYear", `{"nextId":"b"}`)

	// the start-up check folds every stream, the carried one too
	if err := ValidateDeciderSpec(store, spec); err != nil {
		t.Fatal(err)
	}
	after, err := DryRunDecider(store, spec, "b")
	if err != nil {
		t.Fatal(err)
	}
	was, _ := json.Marshal(before.State)
	is, _ := json.Marshal(after.State)
	if string(was) != string(is) || before.Events != 4 || after.Events != 2 {
		t.Fatalf("%s from %d events, then %s from %d", was, before.Events, is, after.Events)
	}

	// changed source is another version unless it says otherwise, and reads
	// the year before again
	changed, err := LoadDeciderSource(rt, "purse.js", purseJS+"// changed\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateDeciderSpec(store, changed); err != nil {
		t.Fatal(err)
	}
	if again, err := DryRunDecider(store, changed, "b"); err != nil || again.Events != 5 {
		t.Fatalf("%+v %v", again, err)
	}

	res, err := DryRunDecide(store, spec, "b", decider.Command{Name: "Spend", Payload: json.RawMessage(`{"amount":131}`)}, nil)
	if err != nil || !res.Rejected || res.Message != "only 130.5 left" {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = DryRunDecide(store, spec, "a", decider.Command{Name: "PayIn", Payload: json.RawMessage(`{"amount":1}`)}, nil)
	if err != nil || !res.Rejected || !strings.Contains(res.Message, "is closed") {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestContinuesAndCarriesToMustNameWhatTheFileDeclares(t *testing.T) {
	rt := NewGojaRuntime(nil)
	for from, to := range map[string]string{
		"//@carriesTo YearClosed": "//@carriesTo Nothing",
		"//@continues OpenYear":   "//@continues Nothing",
		"//@continues OpenYear p": "//@continues OpenYear p q",
	} {
		if _, err := LoadDeciderSource(rt, "purse.js", strings.Replace(purseJS, from, to, 1)); err == nil {
			t.Errorf("%s was accepted", to)
		}
	}
}
