package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/jamestryand/pocketcqrs/batching"
	"github.com/jamestryand/pocketcqrs/events"
)

// The time runs out as the answer comes: the caller is given the answer, not a
// 504 for a command that was applied.
func TestAnAnswerAtTheTimeLimitIsGiven(t *testing.T) {
	over, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 { // which of the two is seen first is chance
		wait := make(chan batching.Outcome, 1)
		wait <- batching.Outcome{Events: []events.Event{{ID: "e1"}}}
		if got, err := answerOf(over, wait, func() bool { return false }); err != nil || len(got) != 1 {
			t.Fatalf("%v, %v", got, err)
		}
	}
	if _, err := answerOf(over, make(chan batching.Outcome), func() bool { return true }); !errors.Is(err, errBatchTimeout) {
		t.Errorf("with no answer: %v", err)
	}
}
