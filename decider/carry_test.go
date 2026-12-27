package decider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/events"
)

type accountState struct {
	Open    bool   `json:"open"`
	Owner   string `json:"owner"`
	Balance int    `json:"balance"`
}

// account may not spend more than it has, and closes its years.
func account(version string) *Decider[accountState] {
	return &Decider[accountState]{
		InitialState: func() accountState { return accountState{} },
		StateVersion: version,
		Continues:    map[string]string{"OpenYear": "previousId"},
		CarriesTo:    map[string]string{"YearClosed": "nextId"},
		Decide: func(cmd Command, s accountState) ([]events.NewEvent, error) {
			var p struct{ Amount int }
			_ = json.Unmarshal(cmd.Payload, &p)
			if cmd.Name != "Open" && !s.Open {
				return nil, errors.New(DoesNotExistMessage("account"))
			}
			if cmd.Name != "Open" && cmd.Actor != "" && cmd.Actor != s.Owner {
				return nil, Forbidden("not yours")
			}
			if cmd.Name == "Spend" && p.Amount > s.Balance {
				return nil, fmt.Errorf("only %d left", s.Balance)
			}
			types := map[string]string{"Open": "Opened", "OpenYear": "YearOpened", "CloseYear": "YearClosed", "PayIn": "PaidIn", "Spend": "Spent"}
			return []events.NewEvent{{Type: types[cmd.Name], Data: cmd.Payload}}, nil
		},
		Evolve: func(s accountState, ev events.Event) (accountState, error) {
			var p struct {
				Owner  string
				Amount int
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return s, err
			}
			switch ev.Type {
			case "Opened":
				s.Open, s.Owner = true, p.Owner
			case "PaidIn":
				s.Balance += p.Amount
			case "Spent":
				s.Balance -= p.Amount
			}
			return s, nil
		},
	}
}

// counting counts the events each load returned.
type counting struct {
	*events.Store
	read int
}

func (c *counting) LoadStream(ctx context.Context, aggregate, id string) ([]events.Event, error) {
	evs, err := c.Store.LoadStream(ctx, aggregate, id)
	c.read += len(evs)
	return evs, err
}

type years struct {
	t     *testing.T
	store *events.Store
	reg   *Registry
}

func openYears(t *testing.T) years {
	t.Helper()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	y := years{t, store, NewRegistry(store)}
	Register(y.reg, "account", account("1"))
	return y
}

func (y years) send(id, name, payload string) error {
	_, err := y.reg.Handle(context.Background(), "account", id, Command{Name: name, Payload: json.RawMessage(payload)})
	return err
}

func (y years) ok(id, name, payload string) {
	y.t.Helper()
	if err := y.send(id, name, payload); err != nil {
		y.t.Fatalf("%s to %s: %v", name, id, err)
	}
}

func (y years) refused(id, name, payload, want string) {
	y.t.Helper()
	err := y.send(id, name, payload)
	if !IsRejection(err) || !strings.Contains(err.Error(), want) {
		y.t.Fatalf("%s to %s: got %v, want a refusal saying %q", name, id, err, want)
	}
}

// state folds as a decider of the given version would, and says how many
// events that read.
func (y years) state(id, version string) (accountState, int) {
	y.t.Helper()
	loader := &counting{Store: y.store}
	rep, err := LoadReplay(context.Background(), loader, "account", id, version)
	if err != nil {
		y.t.Fatal(err)
	}
	reg := NewRegistry(nil)
	Register(reg, "account", account(version))
	s, err := reg.deciders["account"].fold(rep)
	if err != nil {
		y.t.Fatal(err)
	}
	return s.(accountState), loader.read
}

func twoYears(t *testing.T) years {
	y := openYears(t)
	y.ok("a", "Open", `{"owner":"jo"}`)
	y.ok("a", "PayIn", `{"amount":500}`)
	y.ok("a", "Spend", `{"amount":420}`)
	y.ok("b", "OpenYear", `{"previousId":"a"}`)
	y.ok("b", "PayIn", `{"amount":50}`)
	return y
}

func TestANewYearReadsTheOneBeforeUntilItIsClosed(t *testing.T) {
	y := twoYears(t)
	y.refused("b", "Spend", `{"amount":131}`, "only 130 left")
	y.ok("a", "Spend", `{"amount":10}`) // a late correction counts at once
	y.refused("b", "Spend", `{"amount":121}`, "only 120 left")
	y.ok("b", "Spend", `{"amount":120}`)
}

func TestClosingAYearGivesTheSameStateFromFarFewerEvents(t *testing.T) {
	y := twoYears(t)
	before, readBefore := y.state("b", "1")
	y.ok("a", "CloseYear", `{"nextId":"b"}`)

	after, readAfter := y.state("b", "1")
	if after != before || after.Balance != 130 || after.Owner != "jo" {
		t.Fatalf("before the handover %+v, after it %+v", before, after)
	}
	if readBefore != 5 || readAfter != 3 { // the state, the pointer, one payment
		t.Fatalf("read %d events before and %d after", readBefore, readAfter)
	}
	y.refused("b", "Spend", `{"amount":131}`, "only 130 left")
	y.ok("b", "Spend", `{"amount":130}`) // the expected sequence is not the number of events read
	y.refused("a", "PayIn", `{"amount":1}`, "is closed")

	stream, err := y.store.LoadStream(context.Background(), "account", "b")
	if err != nil {
		t.Fatal(err)
	}
	if !events.IsCarriedState(stream[0]) || stream[1].Sequence != 1 || stream[0].Position < stream[1].Position {
		t.Fatalf("the state is stored last and read first: %+v", stream[:2])
	}
}

func TestAStateMadeByAnotherVersionIsPassedOver(t *testing.T) {
	y := twoYears(t)
	y.ok("a", "CloseYear", `{"nextId":"b"}`)
	same, _ := y.state("b", "1")
	other, read := y.state("b", "2")
	if other != same || read != 7 {
		t.Fatalf("version 2 gave %+v from %d events, version 1 gave %+v", other, read, same)
	}
}

func TestAThirdYearStopsAtTheSecondsState(t *testing.T) {
	y := twoYears(t)
	y.ok("c", "OpenYear", `{"previousId":"b"}`)
	if s, _ := y.state("c", "1"); s.Balance != 130 {
		t.Fatalf("three open years: %+v", s)
	}
	y.refused("b", "CloseYear", `{"nextId":"c"}`, "cannot be closed before the one it continues")
	y.ok("a", "CloseYear", `{"nextId":"b"}`)
	s, read := y.state("c", "1")
	if s.Balance != 130 || read != 4 { // c's pointer; b's state, pointer and payment
		t.Fatalf("got %+v from %d events", s, read)
	}
	y.ok("b", "CloseYear", `{"nextId":"c"}`)
	if s, read := y.state("c", "1"); s.Balance != 130 || read != 2 {
		t.Fatalf("got %+v from %d events", s, read)
	}
}

func TestWhatOpeningAndClosingRefuse(t *testing.T) {
	y := twoYears(t)
	y.refused("x", "OpenYear", `{"previousId":"nobody"}`, "does not exist")
	y.refused("x", "OpenYear", `{}`, "must name the one it continues")
	y.refused("x", "OpenYear", `{"previousId":"x"}`, "must name the one it continues")
	y.refused("b", "OpenYear", `{"previousId":"a"}`, "already exists")
	y.refused("x", "OpenYear", `{"previousId":"a"}`, "already continued by")
	y.refused("a", "CloseYear", `{"nextId":"x"}`, "does not continue")
	y.ok("z", "Open", `{"owner":"al"}`)
	y.refused("a", "CloseYear", `{"nextId":"z"}`, "does not continue")
	y.ok("a", "CloseYear", `{"nextId":"b"}`)
	y.refused("a", "CloseYear", `{"nextId":"b"}`, "is closed")

	// opening is decided on the year before, so its owner rule holds
	_, err := y.reg.HandleWithMeta(context.Background(), "account", "x",
		Command{Name: "OpenYear", Payload: json.RawMessage(`{"previousId":"b"}`)}, map[string]any{"actor": "eve"})
	if !IsForbidden(err) {
		t.Fatalf("eve continued jo's account: %v", err)
	}
}

func TestACorrectionToTheYearBeforeMakesADecisionStartAgain(t *testing.T) {
	y := twoYears(t)
	ctx := context.Background()
	spend := Command{Name: "Spend", Payload: json.RawMessage(`{"amount":130}`)}
	decided, err := y.reg.Decide(ctx, y.store, "account", "b", spend, nil)
	if err != nil {
		t.Fatal(err)
	}
	y.ok("a", "Spend", `{"amount":10}`)
	if _, err := y.store.AppendDecided(ctx, decided.Command("account", "b", "")); !errors.Is(err, events.ErrConcurrency) {
		t.Fatalf("130 was spent from 120: %v", err)
	}
	// an append that cannot check the other stream is not given the decision
	if _, _, err := y.reg.DecideWithMeta(ctx, y.store, "account", "b", Command{Name: "PayIn", Payload: json.RawMessage(`{}`)}, nil); !errors.Is(err, ErrDecideFault) {
		t.Fatalf("got %v", err)
	}
}

func TestConsumersNeverSeeTheCarriedState(t *testing.T) {
	y := twoYears(t)
	y.ok("a", "CloseYear", `{"nextId":"b"}`)
	ctx := context.Background()
	log, err := y.store.Poll(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	feed, err := y.store.QueryEvents(ctx, events.EventQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, evs := range [][]events.Event{log, feed} {
		if len(evs) != 6 {
			t.Fatalf("%d events", len(evs))
		}
		for _, ev := range evs {
			if ev.Sequence == 0 {
				t.Fatalf("handed out %+v", ev)
			}
		}
	}
	// a consumer that has read them all is not behind
	if head, _ := y.store.MaxPosition(ctx); head != log[len(log)-1].Position {
		t.Fatalf("head %d, last delivered %d", head, log[len(log)-1].Position)
	}
	if _, err := y.store.Append(ctx, "account", "q", 0, []events.NewEvent{{Type: events.CarriedStateType, Data: json.RawMessage("{}")}}); !errors.Is(err, events.ErrReservedEvent) {
		t.Fatalf("an ordinary append wrote it: %v", err)
	}
}

func TestAStateJSONWouldCutShortIsNotBroughtForward(t *testing.T) {
	type hidden struct {
		Shown int
		kept  int
	}
	if _, err := encodeState(hidden{1, 2}); err == nil || !strings.Contains(err.Error(), "hidden.kept") {
		t.Fatalf("got %v", err)
	}
	raw, err := encodeState(map[string][]accountState{"a": {{Balance: 3}}})
	if err != nil {
		t.Fatal(err)
	}
	var back map[string][]accountState
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back["a"][0], accountState{Balance: 3}) {
		t.Fatalf("%v %v", back, err)
	}
}
