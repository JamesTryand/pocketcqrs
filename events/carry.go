package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// A long stream is split into periods, each a stream of its own (a year of
// an account, say):
//
//   - the new stream's first event names the one before it (ContinuesField in
//     its metadata), for good;
//   - until the one before is closed, a replay reads both, oldest first;
//   - closing it writes, in one transaction, its last event (CarriedToField
//     in its metadata) and the new stream's sequence 0: the state the old one
//     ended with. A replay of the new stream then starts there.
//
// Sequences are otherwise 1-based, and only that closing writes sequence 0.
// It is for replay alone: consumers have had every event it stands for, so
// Poll, QueryEvents, EventsBefore and Subscribe never hand it out.
const (
	// ContinuesField is the metadata key, on a stream's first event, naming
	// the stream it continues.
	ContinuesField = "continues"
	// CarriedToField is the metadata key, on a closed stream's last event,
	// naming the stream its state was brought forward into.
	CarriedToField = "carriedTo"
	// CarriedStateType is the type of the event at sequence 0.
	CarriedStateType = "$carriedState"
)

// CarriedState is the data of the event at sequence 0.
type CarriedState struct {
	// State is the decider's folded state, as it encodes it.
	State json.RawMessage `json:"state"`
	// StateVersion names the fold that made State. A decider with another
	// one can't read it, and replays the previous stream instead.
	StateVersion string `json:"stateVersion"`
	// From and FromSequence are the stream State was folded from and its
	// last event.
	From         string `json:"from"`
	FromSequence int64  `json:"fromSequence"`
}

// StreamHead is a stream and the sequence of its last event.
type StreamHead struct {
	Aggregate   string
	AggregateID string
	Sequence    int64
}

// Carry is the state a closing stream leaves at sequence 0 of the stream
// that continues it.
type Carry struct {
	To    string
	State CarriedState
}

// ErrReservedEvent refuses an ordinary append of CarriedStateType.
var ErrReservedEvent = errors.New("events: only bringing a stream forward writes " + CarriedStateType)

func checkNotReserved(evts []NewEvent) error {
	for _, ne := range evts {
		if ne.Type == CarriedStateType {
			return ErrReservedEvent
		}
	}
	return nil
}

// IsCarriedState reports whether ev is a stream's sequence 0.
func IsCarriedState(ev Event) bool { return ev.Sequence == 0 && ev.Type == CarriedStateType }

// MetadataString is one string value of an event's metadata, "" when unset.
func MetadataString(metadata json.RawMessage, key string) string {
	if len(metadata) == 0 {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(metadata, &m) != nil {
		return ""
	}
	var v string
	_ = json.Unmarshal(m[key], &v)
	return v
}

// ContinuedBy returns the stream that continues aggregateID, "" when none
// does.
func (s *Store) ContinuedBy(ctx context.Context, aggregate, aggregateID string) (string, error) {
	return continuedBy(ctx, s.db, aggregate, aggregateID)
}

// continuedBySQL is written to use idx_events_continues.
const continuedBySQL = `SELECT aggregate_id FROM events
	WHERE aggregate = ? AND json_extract(metadata, '$.continues') = ?`

func continuedBy(ctx context.Context, q queryRower, aggregate, aggregateID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, continuedBySQL, aggregate, aggregateID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// writeDecided inserts one validated command's events after base, and the
// state it carries. The state goes first, so the log's head is always an
// event consumers are given and their lag still reaches zero.
//
// The registry has already refused a second continuation and a carry to a
// stream that does not continue this one. Finding either here means another
// command got there in between, which is a conflict like any other.
func writeDecided(ctx context.Context, tx *sql.Tx, dc DecidedCommand, base int64) ([]Event, error) {
	if c := dc.Carry; c != nil {
		var continues sql.NullString
		var zeros int
		err := tx.QueryRowContext(ctx,
			`SELECT (SELECT json_extract(metadata, '$.continues') FROM events
			          WHERE aggregate = ?1 AND aggregate_id = ?2 AND sequence = 1),
			        (SELECT COUNT(*) FROM events WHERE aggregate = ?1 AND aggregate_id = ?2 AND sequence = 0)`,
			dc.Aggregate, c.To).Scan(&continues, &zeros)
		if err != nil {
			return nil, err
		}
		if continues.String != dc.AggregateID || zeros != 0 {
			return nil, fmt.Errorf("%w: %s/%s cannot take the state of %s",
				ErrConcurrency, dc.Aggregate, c.To, dc.AggregateID)
		}
		data, err := json.Marshal(c.State)
		if err != nil {
			return nil, err
		}
		if _, err := insertEvent(ctx, tx, Event{ID: newID(), Aggregate: dc.Aggregate, AggregateID: c.To,
			Type: CarriedStateType, Data: data, Metadata: json.RawMessage("{}")}); err != nil {
			return nil, err
		}
	}
	appended := make([]Event, 0, len(dc.NewEvents))
	for i, ne := range dc.NewEvents {
		if previous := MetadataString(ne.Metadata, ContinuesField); previous != "" {
			other, err := continuedBy(ctx, tx, dc.Aggregate, previous)
			if err != nil {
				return nil, err
			}
			if other != "" {
				return nil, fmt.Errorf("%w: %s/%s is already continued by %s",
					ErrConcurrency, dc.Aggregate, previous, other)
			}
		}
		meta := ne.Metadata
		if len(meta) == 0 {
			meta = json.RawMessage("{}")
		}
		ev, err := insertEvent(ctx, tx, Event{ID: newID(), Aggregate: dc.Aggregate, AggregateID: dc.AggregateID,
			Sequence: base + int64(i) + 1, Type: ne.Type, Data: ne.Data, Metadata: meta, Version: ne.Version})
		if err != nil {
			return nil, err
		}
		appended = append(appended, ev)
	}
	return appended, nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, ev Event) (Event, error) {
	if ev.Version <= 0 {
		ev.Version = 1
	}
	err := tx.QueryRowContext(ctx,
		`INSERT INTO events (id, aggregate, aggregate_id, sequence, type, data, metadata, version)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING position, created`,
		ev.ID, ev.Aggregate, ev.AggregateID, ev.Sequence, ev.Type, string(ev.Data), string(ev.Metadata), ev.Version,
	).Scan(&ev.Position, &ev.Created)
	return ev, err
}

// AppendDecided appends one decided command: Append, with the other streams
// its decision was made from checked too (DecidedCommand.Unchanged) and the
// state it brings forward written with it (DecidedCommand.Carry).
func (s *Store) AppendDecided(ctx context.Context, dc DecidedCommand) ([]Event, error) {
	if s.readOnly {
		return nil, ErrReadOnly
	}
	if len(dc.NewEvents) == 0 {
		return nil, nil
	}
	if err := checkDecided(dc); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	current := func(aggregate, id string) (int64, error) { return currentSequence(ctx, tx, aggregate, id) }
	if err := checkHeads(dc, current); err != nil {
		return nil, err
	}
	appended, err := writeDecided(ctx, tx, dc, dc.ExpectedSequence)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, ev := range appended {
		s.publish(ev)
	}
	return appended, nil
}

func checkDecided(dc DecidedCommand) error {
	if err := checkEncoded(dc.NewEvents); err != nil {
		return err
	}
	if err := checkNotImported(dc.NewEvents); err != nil {
		return err
	}
	return checkNotReserved(dc.NewEvents)
}

// checkHeads is the optimistic check: the stream, and every other one the
// decision read, still end where they did.
func checkHeads(dc DecidedCommand, current func(aggregate, id string) (int64, error)) error {
	heads := append([]StreamHead{{dc.Aggregate, dc.AggregateID, dc.ExpectedSequence}}, dc.Unchanged...)
	for _, h := range heads {
		at, err := current(h.Aggregate, h.AggregateID)
		if err != nil {
			return err
		}
		if at != h.Sequence {
			return fmt.Errorf("%w: stream %s/%s is at sequence %d, expected %d",
				ErrConcurrency, h.Aggregate, h.AggregateID, at, h.Sequence)
		}
	}
	return nil
}

func currentSequence(ctx context.Context, tx *sql.Tx, aggregate, aggregateID string) (int64, error) {
	var v int64
	err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sequence), 0) FROM events WHERE aggregate = ? AND aggregate_id = ?`,
		aggregate, aggregateID).Scan(&v)
	return v, err
}
