package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DeadLetter is a failed function delivery, captured for inspection and
// retry. Written by the functions runtime when an effect function fails on
// an event; retried through the deadletter CLI.
type DeadLetter struct {
	ID          int64  `json:"id"`
	Consumer    string `json:"consumer"`
	EventPos    int64  `json:"eventPos"`
	Event       Event  `json:"event"`
	Error       string `json:"error"`
	Attempts    int64  `json:"attempts"`
	FirstFailed string `json:"firstFailed"`
	LastFailed  string `json:"lastFailed"`
	Resolved    bool   `json:"resolved"`
	// Holds: the streams a reactor's letter keeps later reactions behind
	// until it is resolved (v0.41.0): the reactions of the event not yet
	// applied when it was kept. Empty for every other letter (an effect
	// function's, a JS reactTo that threw, a letter older than v0.41.0),
	// which holds nothing back.
	Holds []Stream `json:"holds,omitempty"`
}

// Stream names one aggregate instance: what a reaction is sent to.
type Stream struct {
	Aggregate string `json:"aggregate"`
	ID        string `json:"id"`
}

func (s Stream) String() string { return s.Aggregate + "/" + s.ID }

const deadLettersSchema = `
CREATE TABLE IF NOT EXISTS dead_letters (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	consumer     TEXT NOT NULL,
	event_pos    INTEGER NOT NULL,
	event        TEXT NOT NULL,
	error        TEXT NOT NULL,
	attempts     INTEGER NOT NULL DEFAULT 1,
	first_failed TEXT NOT NULL,
	last_failed  TEXT NOT NULL,
	resolved     INTEGER NOT NULL DEFAULT 0
);
-- v0.41.0: the streams a reactor's dead letter holds (DeadLetter.Holds)
CREATE TABLE IF NOT EXISTS dead_letter_holds (
	dead_letter_id INTEGER NOT NULL,
	aggregate      TEXT NOT NULL,
	aggregate_id   TEXT NOT NULL,
	PRIMARY KEY (aggregate, aggregate_id, dead_letter_id)
);
`

func nowString() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05.000Z")
}

// AddDeadLetter records a failed delivery of ev by consumer. A read-only
// store refuses with ErrReadOnly, like every other write method.
func (s *Store) AddDeadLetter(ctx context.Context, consumer string, ev Event, cause error) error {
	if s.readOnly {
		return ErrReadOnly
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	now := nowString()
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO dead_letters (consumer, event_pos, event, error, first_failed, last_failed)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		consumer, ev.Position, string(raw), cause.Error(), now, now)
	return err
}

// AddDeadLetterHolding records a failed delivery of ev by consumer, as
// AddDeadLetter does, and the streams it holds: until it is resolved, a later
// reaction to one of them waits behind it (HoldingBefore). Returns its id.
func (s *Store) AddDeadLetterHolding(ctx context.Context, consumer string, ev Event, cause error, holds []Stream) (int64, error) {
	if s.readOnly {
		return 0, ErrReadOnly
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	id, err := addDeadLetterHolding(ctx, tx, consumer, ev, 1, cause, holds)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func addDeadLetterHolding(ctx context.Context, tx *sql.Tx, consumer string, ev Event, attempts int64, cause error, holds []Stream) (int64, error) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return 0, err
	}
	now := nowString()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO dead_letters (consumer, event_pos, event, error, attempts, first_failed, last_failed)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		consumer, ev.Position, string(raw), cause.Error(), attempts, now, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, h := range holds {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO dead_letter_holds (dead_letter_id, aggregate, aggregate_id) VALUES (?, ?, ?)`,
			id, h.Aggregate, h.ID); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// HoldingBefore finds the earliest pending dead letter holding stream whose
// event came before position: the letter a reaction to stream from the event
// at position waits behind. found is false when none does. It reads the
// store each time, so a letter resolved or dismissed by another process lifts
// its hold at once.
func (s *Store) HoldingBefore(ctx context.Context, stream Stream, position int64) (id, eventPos int64, found bool, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT d.id, d.event_pos FROM dead_letters d
		 JOIN dead_letter_holds h ON h.dead_letter_id = d.id
		 WHERE h.aggregate = ? AND h.aggregate_id = ? AND d.resolved = 0 AND d.event_pos < ?
		 ORDER BY d.event_pos, d.id LIMIT 1`,
		stream.Aggregate, stream.ID, position).Scan(&id, &eventPos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return id, eventPos, true, nil
}

// DeadLetters lists dead letters, pending only unless includeResolved.
func (s *Store) DeadLetters(ctx context.Context, includeResolved bool) ([]DeadLetter, error) {
	query := `SELECT id, consumer, event_pos, event, error, attempts, first_failed, last_failed, resolved
	          FROM dead_letters`
	if !includeResolved {
		query += ` WHERE resolved = 0`
	}
	query += ` ORDER BY id`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeadLetter
	for rows.Next() {
		var dl DeadLetter
		var rawEvent string
		var resolved int
		if err := rows.Scan(&dl.ID, &dl.Consumer, &dl.EventPos, &rawEvent, &dl.Error,
			&dl.Attempts, &dl.FirstFailed, &dl.LastFailed, &resolved); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rawEvent), &dl.Event); err != nil {
			return nil, err
		}
		dl.Resolved = resolved != 0
		out = append(out, dl)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachHolds(ctx, out)
}

// attachHolds fills each letter's Holds.
func (s *Store) attachHolds(ctx context.Context, letters []DeadLetter) error {
	if len(letters) == 0 {
		return nil
	}
	// a store written before v0.41.0 and opened read-only has no holds table
	// (a writable open adds it): its letters hold nothing
	var tables int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'dead_letter_holds'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		return nil
	}
	at := make(map[int64]int, len(letters))
	for i, dl := range letters {
		at[dl.ID] = i
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT dead_letter_id, aggregate, aggregate_id FROM dead_letter_holds ORDER BY dead_letter_id, aggregate, aggregate_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var h Stream
		if err := rows.Scan(&id, &h.Aggregate, &h.ID); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			letters[i].Holds = append(letters[i].Holds, h)
		}
	}
	return rows.Err()
}

// ResolveDeadLetter marks a dead letter resolved (retry succeeded or dismissed).
func (s *Store) ResolveDeadLetter(ctx context.Context, id int64) error {
	if s.readOnly {
		return ErrReadOnly
	}
	res, err := s.db.ExecContext(ctx, `UPDATE dead_letters SET resolved = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// FailDeadLetterRetry records a failed retry attempt.
func (s *Store) FailDeadLetterRetry(ctx context.Context, id int64, cause error) error {
	if s.readOnly {
		return ErrReadOnly
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE dead_letters SET attempts = attempts + 1, last_failed = ?, error = ? WHERE id = ?`,
		nowString(), cause.Error(), id)
	return err
}
