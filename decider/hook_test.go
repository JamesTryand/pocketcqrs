package decider

import (
	"errors"
	"testing"
)

func decideWith(hook func()) (made []string, refused error) {
	defer CatchHookRefusal(&refused)
	hook()
	return []string{"Made"}, nil
}

func TestAHookRefusesWithItsOwnError(t *testing.T) {
	made, err := decideWith(func() { RefuseFromHook(Refuse("full", "the room is full")) })
	if made != nil || err == nil || err.Error() != "the room is full" || RefusalReason(err, "room") != "full" {
		t.Fatalf("got %v, %v", made, err)
	}
	if made, err := decideWith(func() { RefuseFromHook(nil) }); err != nil || len(made) != 1 {
		t.Fatalf("a nil error refused: %v, %v", made, err)
	}
}

// A fault in a hook is never reported as a refusal.
func TestAnyOtherPanicInAHookGoesOn(t *testing.T) {
	fault := errors.New("a fault")
	defer func() {
		if p := recover(); p != fault {
			t.Fatalf("got %v, want the hook's own panic", p)
		}
	}()
	_, err := decideWith(func() { panic(fault) })
	t.Fatalf("the panic was taken for a refusal: %v", err)
}
