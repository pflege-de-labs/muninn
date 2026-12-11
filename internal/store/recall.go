package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

// Recall records that this machine just surfaced the memories; it is not an op, so it never syncs as a version bump.
func (s *Store) Recall(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		at := s.now().UnixNano()
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recalls(memory_id, machine, at) VALUES (?, ?, ?)
				ON CONFLICT(memory_id, machine) DO UPDATE SET at=excluded.at`, id, s.machine, at); err != nil {
				return err
			}
		}
		return nil
	})
}

// OwnRecalls returns this machine's recall times (unix nanos) by memory id.
func (s *Store) OwnRecalls(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT memory_id, at FROM recalls WHERE machine=?`, s.machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// MergeRecalls stores another machine's recalls, keeping the later time per memory.
func (s *Store) MergeRecalls(ctx context.Context, machine string, at map[string]int64) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		for id, n := range at {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recalls(memory_id, machine, at) VALUES (?, ?, ?)
				ON CONFLICT(memory_id, machine) DO UPDATE SET at=max(at, excluded.at)`, id, machine, n); err != nil {
				return err
			}
		}
		return nil
	})
}

const lastSeenExpr = `max(updated_at, CAST((SELECT value FROM meta WHERE key='recall_since') AS INTEGER),
	COALESCE((SELECT max(at) FROM recalls r WHERE r.memory_id=memories.id), 0))`

// staleWhere takes the status and the cutoff in unix nanos; a pending proposal's memories wait for its review.
const staleWhere = `deleted=0 AND status=? AND keep=0 AND conflict_of='' AND NOT EXISTS(SELECT 1 FROM memories c, json_each(c.replaces) j
	WHERE c.deleted=0 AND c.status='candidate' AND j.value=memories.id) AND ` + lastSeenExpr + ` < ?`

// Stale lists live approved, unpinned memories not seen (recalled, updated or since tracking began) before the cutoff.
func (s *Store) Stale(ctx context.Context, before time.Time) ([]memory.Memory, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM memories WHERE `+staleWhere+` ORDER BY id`,
		memory.StatusApproved, before.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memory.Memory
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// LastSeen is the newest of the memory's recalls on any machine, its update time and the recall_since cold start.
func (s *Store) LastSeen(ctx context.Context, id string) (time.Time, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT `+lastSeenExpr+` FROM memories WHERE id=?`, id).Scan(&n)
	return time.Unix(0, n).UTC(), err
}

// StatsPushed is the signature of the recalls last uploaded, empty if never.
func (s *Store) StatsPushed(ctx context.Context) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='stats_pushed'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) MarkStatsPushed(ctx context.Context, sig string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('stats_pushed', ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, sig)
	return err
}
