package events

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ReactionRetry is an event whose reactions a reactor could not all apply,
// being tried again by the engine (v0.42.0; the venture hub's QUESTIONS GO1
// and GP1, 2026-12-22). It is written at the first failed try, so its reactor
// goes on, only later reactions to the streams it holds wait, and a restart
// forgets nothing. It is not a dead letter: nobody has to act on it. Kept too
// long, it becomes one (KeepReactionRetry).
type ReactionRetry struct {
	ID       int64
	Consumer string
	EventPos int64
	Error    string
	// Attempts counts the failed tries; a wait behind another counts none.
	Attempts int64
	// First is when it first failed on its own; Next is when it is tried
	// next. Neither is set while Waiting.
	First, Next time.Time
	// Waiting: it waits behind an earlier reaction to one of its streams, and
	// goes in the pass that settles that one.
	Waiting bool
	// Holds: the streams of its reactions not yet applied.
	Holds []Stream
}

const reactionRetriesSchema = `
CREATE TABLE IF NOT EXISTS reaction_retries (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	consumer  TEXT NOT NULL,
	event_pos INTEGER NOT NULL,
	error     TEXT NOT NULL,
	attempts  INTEGER NOT NULL,
	first_ms  INTEGER NOT NULL,
	next_ms   INTEGER NOT NULL,
	waiting   INTEGER NOT NULL,
	settled   INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_reaction_retries_open
	ON reaction_retries (consumer, event_pos) WHERE settled = 0;
CREATE TABLE IF NOT EXISTS reaction_retry_holds (
	retry_id     INTEGER NOT NULL,
	aggregate    TEXT NOT NULL,
	aggregate_id TEXT NOT NULL,
	PRIMARY KEY (aggregate, aggregate_id, retry_id)
);
`

func toMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// SaveReactionRetry writes r: a new one, or the unsettled one of the same
// consumer and event, whose holds become r's. Returns its id.
func (s *Store) SaveReactionRetry(ctx context.Context, r ReactionRetry) (int64, error) {
	if s.readOnly {
		return 0, ErrReadOnly
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	var id int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO reaction_retries (consumer, event_pos, error, attempts, first_ms, next_ms, waiting)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (consumer, event_pos) WHERE settled = 0 DO UPDATE SET
		   error = excluded.error, attempts = excluded.attempts, first_ms = excluded.first_ms,
		   next_ms = excluded.next_ms, waiting = excluded.waiting
		 RETURNING id`,
		r.Consumer, r.EventPos, r.Error, r.Attempts, toMs(r.First), toMs(r.Next), r.Waiting).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM reaction_retry_holds WHERE retry_id = ?`, id); err != nil {
		return 0, err
	}
	for _, h := range r.Holds {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO reaction_retry_holds (retry_id, aggregate, aggregate_id) VALUES (?, ?, ?)`,
			id, h.Aggregate, h.ID); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// ReactionRetries lists the unsettled ones, in event order.
func (s *Store) ReactionRetries(ctx context.Context) ([]ReactionRetry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.consumer, r.event_pos, r.error, r.attempts, r.first_ms, r.next_ms, r.waiting, h.aggregate, h.aggregate_id
		 FROM reaction_retries r LEFT JOIN reaction_retry_holds h ON h.retry_id = r.id
		 WHERE r.settled = 0 ORDER BY r.event_pos, r.id, h.aggregate, h.aggregate_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReactionRetry
	for rows.Next() {
		var r ReactionRetry
		var first, next int64
		var aggregate, id sql.NullString
		if err := rows.Scan(&r.ID, &r.Consumer, &r.EventPos, &r.Error, &r.Attempts, &first, &next, &r.Waiting, &aggregate, &id); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].ID != r.ID {
			r.First, r.Next = fromMs(first), fromMs(next)
			out = append(out, r)
		}
		if aggregate.Valid {
			last := &out[len(out)-1]
			last.Holds = append(last.Holds, Stream{Aggregate: aggregate.String, ID: id.String})
		}
	}
	return out, rows.Err()
}

// RetryHoldingBefore finds the earliest unsettled retry holding stream whose
// event came before position.
func (s *Store) RetryHoldingBefore(ctx context.Context, stream Stream, position int64) (consumer string, eventPos int64, found bool, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT r.consumer, r.event_pos FROM reaction_retries r
		 JOIN reaction_retry_holds h ON h.retry_id = r.id
		 WHERE h.aggregate = ? AND h.aggregate_id = ? AND r.settled = 0 AND r.event_pos < ?
		 ORDER BY r.event_pos, r.id LIMIT 1`,
		stream.Aggregate, stream.ID, position).Scan(&consumer, &eventPos)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	return consumer, eventPos, err == nil, err
}

// SettleReactionRetry marks one settled: its reactions applied, or were
// refused by their target.
func (s *Store) SettleReactionRetry(ctx context.Context, id int64) error {
	if s.readOnly {
		return ErrReadOnly
	}
	_, err := s.db.ExecContext(ctx, `UPDATE reaction_retries SET settled = 1 WHERE id = ?`, id)
	return err
}

// KeepReactionRetry turns an event's reactions into a dead letter holding
// holds, and settles the retry of the same consumer and event if there is
// one, in one transaction: the streams are never free in between. Returns the
// letter's id.
func (s *Store) KeepReactionRetry(ctx context.Context, consumer string, ev Event, attempts int64, cause error, holds []Stream) (int64, error) {
	if s.readOnly {
		return 0, ErrReadOnly
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	id, err := addDeadLetterHolding(ctx, tx, consumer, ev, attempts, cause, holds)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE reaction_retries SET settled = 1 WHERE consumer = ? AND event_pos = ? AND settled = 0`,
		consumer, ev.Position); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
