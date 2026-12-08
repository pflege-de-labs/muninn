package store

import (
	"context"
	"encoding/json"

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
