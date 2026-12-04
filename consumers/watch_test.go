package consumers

import (
	"context"
	"testing"
)

// v0.37.0: a watcher is told when a consumer's progress changes, and only then (venture-overview hub CZ item 4).
func TestWatchProgressIsToldWhenProgressChangesAndOnlyThen(t *testing.T) {
	store, engine := seeded(t, 2)
	engine.Register(&recorder{})
	notices, stop := engine.WatchProgress()
	defer stop()
	ctx := context.Background()

	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notices:
	default:
		t.Fatal("catching up moved the checkpoint, but the watcher was not told")
	}

	if err := engine.RunOnce(ctx); err != nil { // nothing new: nothing changes
		t.Fatal(err)
	}
	select {
	case <-notices:
		t.Fatal("a pass that changed nothing told the watcher")
	default:
	}

	appendOne(t, store, "tz")
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notices:
	default:
		t.Fatal("an applied append moved the checkpoint, but the watcher was not told")
	}

	stop()
	appendOne(t, store, "ty")
	if err := engine.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notices:
		t.Fatal("a stopped watcher was told")
	default:
	}
}
