package consumers_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jamestryand/pocketcqrs/consumers"
	"github.com/jamestryand/pocketcqrs/events"
)

type noHead struct{}

func (noHead) Poll(context.Context, int64, int) ([]events.Event, error) { return nil, nil }
func (noHead) Subscribe(func(events.Event))                             {}

// Engine.Head is its source's newest position, and an error when the source
// cannot say.
func TestEngineHead(t *testing.T) {
	ctx := context.Background()
	store, err := events.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, id := range []string{"a", "b"} {
		if _, err := store.Append(ctx, "order", id, 0, []events.NewEvent{{Type: "order.Placed", Data: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	if head, err := consumers.NewEngine(store, nil).Head(ctx); err != nil || head != 2 {
		t.Fatalf("head %d, %v; want 2", head, err)
	}
	if _, err := consumers.NewEngineWithCheckpoints(noHead{}, store, nil).Head(ctx); err == nil {
		t.Fatal("a source with no head must be an error")
	}
}
