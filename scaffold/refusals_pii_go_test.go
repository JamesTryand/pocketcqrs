package scaffold

import "testing"

// The decode check before the rules types each field as the command's own
// decode does. v0.40.0 typed a personal-data field as plain text, so a
// command sealed at intake (command batching seals every payload, and is on
// by default) and a reaction carrying a stored event's sealed data were
// refused by the check itself, where v0.39.0 took both (the retrospective of
// 2026-12-22, finding 1). The test domain has personal data and a rule
// together, which none had before.
func TestTheDecodeCheckTakesSealedPersonalData(t *testing.T) {
	d := piiDomain()
	d.Commands[0].Refusals = []Refusal{{Message: "name is reserved", All: []RefusalCondition{
		{Side: "command", Field: "name", Op: "equals", Operand: &RefusalOperand{Literal: "root"}}}}}
	runGeneratedGo(t, d, piiRefusalBehaviour)
}

const piiRefusalBehaviour = `package customer

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/decider"
	"github.com/jamestryand/pocketcqrs/events"
	"github.com/jamestryand/pocketcqrs/kms"
	"github.com/jamestryand/pocketcqrs/pii"
	"github.com/jamestryand/pocketcqrs/reactors"
)

func setup(t *testing.T) (*events.Store, *decider.Registry) {
	store, reg, _ := setupWithKMS(t)
	return store, reg
}

func setupWithKMS(t *testing.T) (*events.Store, *decider.Registry, *kms.Memory) {
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg := decider.NewRegistry(store)
	keys := kms.NewMemory()
	deps := pii.Deps{KMS: keys, Cache: pii.NewCache(0), Subjects: pii.StoreSubjectStatus{Loader: store}}
	decider.RegisterProtected(reg, "customer", Customer(), NewProtector(deps))
	pii.RegisterDataSubjects(reg)
	return store, reg, keys
}

func register(id, name string) decider.Command {
	return decider.Command{Name: "RegisterCustomer", Payload: json.RawMessage(` + "`" + `{"customerId":"` + "`" + ` + id + ` + "`" + `","email":"alice@example.com","name":"` + "`" + ` + name + ` + "`" + `"}` + "`" + `)}
}

func TestPlainAndSealedCommandsAreTaken(t *testing.T) {
	ctx := context.Background()
	_, reg := setup(t)
	if _, err := reg.Handle(ctx, "customer", "c1", register("c1", "Alice")); err != nil {
		t.Fatalf("a plain command with a rule: %v", err)
	}
	sealed, err := reg.Seal(ctx, "customer", register("c2", "Alice"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Handle(ctx, "customer", "c2", decider.Command{Name: "RegisterCustomer", Payload: sealed}); err != nil {
		t.Fatalf("a command sealed at intake must be taken, not refused by the decode check: %v", err)
	}
}

func TestTheRuleStillRefusesAndAMalformedCommandHearsItsDecodeError(t *testing.T) {
	ctx := context.Background()
	_, reg := setup(t)
	_, err := reg.Handle(ctx, "customer", "c3", register("c3", "root"))
	if err == nil || err.Error() != "name is reserved" {
		t.Fatalf("the rule: got %v", err)
	}
	_, err = reg.Handle(ctx, "customer", "c4", decider.Command{Name: "RegisterCustomer",
		Payload: json.RawMessage(` + "`" + `{"customerId":"c4","email":"a@example.com","name":"root"` + "`" + `)})
	if err == nil || strings.Contains(err.Error(), "name is reserved") {
		t.Fatalf("a malformed command hears its decode error before any rule: got %v", err)
	}
}

func TestAReactionCarryingStoredSealedDataIsDispatched(t *testing.T) {
	ctx := context.Background()
	store, reg := setup(t)
	evs, err := reg.Handle(ctx, "customer", "c1", register("c1", "Alice"))
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	err = reactors.Dispatch(ctx, reg, "copy", evs[0], []reactors.Reaction{{Aggregate: "customer", ID: "c1-copy",
		Command: decider.Command{Name: "RegisterCustomer", Payload: evs[0].Data}}},
		func(m string, _ ...any) { logged = append(logged, m) }, nil)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	copied, err := store.LoadStream(ctx, "customer", "c1-copy")
	if err != nil {
		t.Fatal(err)
	}
	if len(copied) != 1 {
		t.Fatalf("a reaction carrying the stored event's sealed data must be applied, got %d events (logged %v)", len(copied), logged)
	}
}

// copier registers each customer again on a stream of its own, with fresh
// personal data for the same subject: a reaction whose events need the
// subject's key. (One that copies the stored, sealed values needs no key, and
// is applied even for an erased subject: what it copies is unreadable.)
type copier struct{}

func (copier) Name() string { return "copier" }
func (copier) React(ev events.Event) []reactors.Reaction {
	if ev.Type != "CustomerRegistered" || strings.HasSuffix(ev.AggregateID, "-copy") {
		return nil
	}
	return []reactors.Reaction{{Aggregate: "customer", ID: ev.AggregateID + "-copy",
		Command: register(ev.AggregateID, "Copy")}}
}

// A reaction for a subject erased since its cause was recorded can never be
// applied: the key service refuses the subject for good. The generated
// protector meets it through the real registry; the reactor keeps it as a
// dead letter at once and goes on (v0.41.0, the venture hub's QUESTIONS GM1),
// where v0.40.1 retried it every pass and stopped.
func TestAReactionForAnErasedSubjectIsKeptAsADeadLetterAtOnce(t *testing.T) {
	ctx := context.Background()
	store, reg, keys := setupWithKMS(t)
	if _, err := reg.Handle(ctx, "customer", "c1", register("c1", "Alice")); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Handle(ctx, "customer", "c2", register("c2", "Bob")); err != nil {
		t.Fatal(err)
	}
	if err := keys.DestroyKey(ctx, "c1"); err != nil {
		t.Fatal(err)
	}

	causes, err := store.Poll(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	say := func(m string, args ...any) { said = append(said, fmt.Sprint(append([]any{m}, args...)...)) }
	err = reactors.Dispatch(ctx, reg, "copier", causes[0], copier{}.React(causes[0]), say, say)
	if err == nil || !kms.IsSubjectErased(err) || !consumers.IsPermanent(err) {
		copied, _ := store.LoadStream(ctx, "customer", "c1-copy")
		t.Fatalf("an erased subject's reaction: got %v, want a permanent failure (said %v; c1-copy has %d events)", err, said, len(copied))
	}

	engine := consumers.NewEngine(store, nil)
	engine.DeadLetters = store
	engine.Register(reactors.AsConsumer(copier{}, reg, nil, nil))
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatalf("the reactor must go on past an erased subject: %v", err)
	}
	letters, err := store.DeadLetters(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(letters) != 1 || letters[0].Consumer != "reactor:copier" || letters[0].Event.AggregateID != "c1" {
		t.Fatalf("dead letters %+v, want c1's reaction alone", letters)
	}
	bob, err := store.LoadStream(ctx, "customer", "c2-copy")
	if err != nil {
		t.Fatal(err)
	}
	if len(bob) != 1 {
		t.Fatalf("the reaction after it was not applied: %d events", len(bob))
	}
}
`
