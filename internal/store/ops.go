package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/memory"
)

type Op struct {
	Seq    int64
	Memory memory.Memory // full snapshot; Deleted = tombstone
}

func (s *Store) PendingOps(ctx context.Context, limit int) ([]Op, error) {
	q := `SELECT seq, payload FROM ops WHERE seq > COALESCE((SELECT CAST(value AS INTEGER) FROM meta WHERE key='pushed_seq'), 0) ORDER BY seq`
	args := []any{}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Op
	for rows.Next() {
		var o Op
		var payload string
		if err := rows.Scan(&o.Seq, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &o.Memory); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// MarkPushed sets pushed_seq outright (may lower it) so callers can rewind.
func (s *Store) MarkPushed(ctx context.Context, seq int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('pushed_seq', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, seq)
	return err
}

// UseRemote records url as the sync remote; switching from another remote rewinds pushed_seq so the new one gets the full log.
func (s *Store) UseRemote(ctx context.Context, url string) (reset bool, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		var cur string
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='remote_url'`).Scan(&cur)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if cur == url {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('remote_url', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, url); err != nil {
			return err
		}
		if cur == "" {
			return nil
		}
		reset = true
		if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key='stats_pushed'`); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('pushed_seq', 0) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
		return err
	})
	return reset, err
}

// Reidentify (for copied/restored DBs) sets a new machine id and re-logs every row, tombstones and copies too, as a snapshot op.
func (s *Store) Reidentify(ctx context.Context) error {
	id := uuid.NewString()
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		// sqlite_sequence reset: the new id's log must start at seq 1 or peers wait for missing ops forever.
		for _, q := range []string{`DELETE FROM ops`, `DELETE FROM sqlite_sequence WHERE name='ops'`,
			`INSERT INTO meta(key, value) VALUES ('pushed_seq', 0) ON CONFLICT(key) DO UPDATE SET value=excluded.value`} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE meta SET value=? WHERE key='machine_id'`, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM memories ORDER BY version, id`)
		if err != nil {
			return err
		}
		var all []memory.Memory
		for rows.Next() {
			m, err := scan(rows)
			if err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, m)
		}
		_ = rows.Close() // rows.Err below reports iteration failures
		if err := rows.Err(); err != nil {
			return err
		}
		for _, m := range all {
			if err := logTx(ctx, tx, m, "snapshot"); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.machine = id
	}
	return err
}
