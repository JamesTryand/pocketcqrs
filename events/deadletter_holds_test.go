package events

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// v0.41.0: a reactor's dead letter holds the streams its reactions not yet
// applied were bound for; a later reaction to one of them waits behind it
// while it is pending.
func TestAPendingLetterHoldsItsStreamsForLaterEventsOnly(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stream := Stream{Aggregate: "offering", ID: "s"}
	id, err := s.AddDeadLetterHolding(ctx, "reactor:a", Event{Position: 5, ID: "e5"}, errors.New("boom"), []Stream{stream, stream})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := s.HoldingBefore(ctx, stream, 5); found {
		t.Fatal("the same event's reactions never wait behind it")
	}
	got, pos, found, err := s.HoldingBefore(ctx, stream, 6)
	if err != nil || !found || got != id || pos != 5 {
		t.Fatalf("a later event's reaction waits behind it: %d %d %v %v", got, pos, found, err)
	}
	if _, _, found, _ := s.HoldingBefore(ctx, Stream{Aggregate: "offering", ID: "t"}, 6); found {
		t.Fatal("another stream is not held")
	}
	letters, _ := s.DeadLetters(ctx, false)
	if len(letters) != 1 || len(letters[0].Holds) != 1 || letters[0].Holds[0] != stream {
		t.Fatalf("listed with what it holds: %+v", letters)
	}
	if err := s.ResolveDeadLetter(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := s.HoldingBefore(ctx, stream, 6); found {
		t.Fatal("a resolved letter holds nothing")
	}
}

// A letter with no holds (an effect function's, one written before v0.41.0)
// holds nothing back.
func TestALetterWithoutHoldsHoldsNothing(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AddDeadLetter(ctx, "fn:notify.js", Event{Position: 1, ID: "e1", Aggregate: "offering", AggregateID: "s"}, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := s.HoldingBefore(ctx, Stream{Aggregate: "offering", ID: "s"}, 9); found {
		t.Fatal("a letter with no holds holds nothing")
	}
}

// A store written before v0.41.0 has no holds table: opened read-only (a
// secondary following it) its letters are still listed; opened writable, the
// table is added.
func TestAStoreFromBeforeHoldsListsItsLettersAndGainsTheTableWhenOpenedWritable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "events.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddDeadLetter(ctx, "reactor:a", Event{Position: 1, ID: "e1"}, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	// as a store made by v0.40.x: no holds table
	if _, err := s.db.Exec(`DROP TABLE dead_letter_holds`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	letters, err := ro.DeadLetters(ctx, false)
	ro.Close()
	if err != nil || len(letters) != 1 || len(letters[0].Holds) != 0 {
		t.Fatalf("listed read-only, holding nothing: %+v %v", letters, err)
	}

	rw, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, _, found, err := rw.HoldingBefore(ctx, Stream{Aggregate: "offering", ID: "s"}, 9); err != nil || found {
		t.Fatalf("opened writable, the table is there and the old letter holds nothing: %v %v", found, err)
	}
}
