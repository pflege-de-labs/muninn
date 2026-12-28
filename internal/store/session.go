package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	SessionPending = "pending"
	SessionDone    = "done"
	SessionLost    = "lost"
)

// Session is a local record of an agent transcript; it is never in the op log.
type Session struct {
	ID, Path, Project            string
	FirstSeen, LastSeen, EndedAt time.Time
	DistilledSize                int64
	State                        string
}

const sessionCols = `id, path, project, first_seen, last_seen, ended_at, distilled_size, state`

func scanSession(r scanner) (x Session, err error) {
	var first, last, ended int64
	err = r.Scan(&x.ID, &x.Path, &x.Project, &first, &last, &ended, &x.DistilledSize, &x.State)
	x.FirstSeen, x.LastSeen, x.EndedAt = unixTime(first), unixTime(last), unixTime(ended)
	return x, err
}

// unixTime keeps a stored 0 as the zero time instead of 1970.
func unixTime(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func (s *Store) HasSession(ctx context.Context, id string) (ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id=?)`, id).Scan(&ok)
	return ok, err
}

// RecordSession upserts a session; a done one that grew past its distilled size is pending again.
func (s *Store) RecordSession(ctx context.Context, id, path, project string, size int64, ended bool) error {
	now := s.now().UnixNano()
	var endedAt int64
	if ended {
		endedAt = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id, path, project, first_seen, last_seen, ended_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET path=excluded.path, last_seen=excluded.last_seen,
			ended_at=max(ended_at, excluded.ended_at),
			state=CASE WHEN state=? AND ?>distilled_size THEN ? ELSE state END`,
		id, path, project, now, now, endedAt, SessionDone, size, SessionPending)
	return err
}

// PendingSessions lists the sessions that wait for distilling, oldest first.
func (s *Store) PendingSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE state=? ORDER BY first_seen, id`, SessionPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return x, err
}

// MarkSessionDone records how far the transcript was distilled.
func (s *Store) MarkSessionDone(ctx context.Context, id string, size int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET state=?, distilled_size=? WHERE id=?`, SessionDone, size, id)
	return err
}

// MarkSessionLost records that the transcript is gone.
func (s *Store) MarkSessionLost(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET state=? WHERE id=?`, SessionLost, id)
	return err
}

// SessionBacklog counts the pending sessions and returns the oldest first_seen.
func (s *Store) SessionBacklog(ctx context.Context) (n int, oldest time.Time, err error) {
	var first int64
	err = s.db.QueryRowContext(ctx, `SELECT count(*), COALESCE(min(first_seen), 0) FROM sessions WHERE state=?`,
		SessionPending).Scan(&n, &first)
	return n, unixTime(first), err
}
