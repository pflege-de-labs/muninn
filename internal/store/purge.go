package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

type PurgeResult struct {
	Rows int     // memory rows deleted by this call
	Seqs []int64 // ascending; every local op matching the ids, incl. ones blanked earlier
}

func checkIDs(ids []string) error {
	if slices.Contains(ids, "") {
		return errors.New("empty memory id")
	}
	return nil
}

// inList builds "(?,?,…)" plus its bound args.
func inList(ids []string) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return "(?" + strings.Repeat(",?", len(ids)-1) + ")", args
}

// PurgeTargets returns rows (tombstones too) matching the ids by id or conflict_of; unknown ids have no row and no purged entry.
func (s *Store) PurgeTargets(ctx context.Context, ids []string) (rows []memory.Memory, unknown []string, err error) {
	if err := checkIDs(ids); err != nil {
		return nil, nil, err
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}
	in, args := inList(ids)
	// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
	rs, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM memories WHERE id IN `+in+` OR conflict_of IN `+in+` ORDER BY id`, slices.Concat(args, args)...)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()
	have := map[string]bool{}
	for rs.Next() {
		m, err := scan(rs)
		if err != nil {
			return nil, nil, err
		}
		if m.ConflictOf != "" && slices.Contains(ids, m.ID) {
			return nil, nil, fmt.Errorf("%s is a conflict copy of %s: purge %s", m.ID, m.ConflictOf, m.ConflictOf)
		}
		rows = append(rows, m)
		have[m.ID] = true
	}
	if err := rs.Err(); err != nil {
		return nil, nil, err
	}
	var src, derived string
	// Conflict copies of a named synopsis are purged with it, so they do not block.
	// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
	err = s.db.QueryRowContext(ctx, `SELECT j.value, m.id FROM memories m, json_each(m.replaces) j
		WHERE m.deleted=0 AND m.id NOT IN `+in+` AND m.conflict_of NOT IN `+in+` AND j.value IN `+in+` LIMIT 1`,
		slices.Concat(args, args, args)...).Scan(&src, &derived)
	if err == nil {
		return nil, nil, fmt.Errorf("%s is named by %s: purge %s too", src, derived, derived)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	for _, id := range ids {
		if have[id] {
			continue
		}
		var gone bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM purged WHERE id=?)`, id).Scan(&gone); err != nil {
			return nil, nil, err
		}
		if !gone {
			unknown = append(unknown, id)
		}
	}
	return rows, unknown, nil
}

// Purge deletes the rows, blanks their local ops and scrubs freed pages; it is safe to repeat.
func (s *Store) Purge(ctx context.Context, ids []string) (res PurgeResult, err error) {
	if err := checkIDs(ids); err != nil {
		return res, err
	}
	if len(ids) == 0 {
		return res, nil
	}
	// The losing edit's op keeps the text under the original id, so a copy id cannot be purged alone.
	if _, _, err := s.PurgeTargets(ctx, ids); err != nil {
		return res, err
	}
	in, args := inList(ids)
	args2 := slices.Concat(args, args)
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO purged(id) VALUES (?)`, id); err != nil {
				return err
			}
		}
		// The spec records copy ids too, so they stay known after their rows are gone.
		// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO purged(id) SELECT id FROM memories WHERE conflict_of IN `+in, args...); err != nil {
			return err
		}
		// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
		r, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE id IN `+in+` OR conflict_of IN `+in, args2...)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		res.Rows = int(n)
		// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
		rs, err := tx.QueryContext(ctx, `SELECT seq, op, payload FROM ops WHERE memory_id IN `+in+
			` OR json_extract(payload, '$.ConflictOf') IN `+in+` ORDER BY seq`, args2...)
		if err != nil {
			return err
		}
		type blank struct {
			seq     int64
			payload string
		}
		var todo []blank
		for rs.Next() {
			var seq int64
			var op, payload string
			if err := rs.Scan(&seq, &op, &payload); err != nil {
				_ = rs.Close()
				return err
			}
			res.Seqs = append(res.Seqs, seq)
			if op == "purged" {
				continue
			}
			var m memory.Memory
			if err := json.Unmarshal([]byte(payload), &m); err != nil {
				_ = rs.Close()
				return fmt.Errorf("op %d: %w", seq, err)
			}
			p, err := json.Marshal(m.Purged())
			if err != nil {
				_ = rs.Close()
				return err
			}
			todo = append(todo, blank{seq, string(p)})
		}
		// The single pooled connection must be free before the updates below.
		if err := errors.Join(rs.Err(), rs.Close()); err != nil {
			return err
		}
		for _, b := range todo {
			if _, err := tx.ExecContext(ctx, `UPDATE ops SET op='purged', payload=? WHERE seq=?`, b.payload, b.seq); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PurgeResult{}, err
	}
	return res, s.scrub(ctx)
}

// scrub drops freed FTS segments, free pages and the WAL so deleted content leaves the files.
func (s *Store) scrub(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO memories_fts(memories_fts) VALUES('optimize')`); err != nil {
		return err
	}
	// Pages freed by an older binary (secure_delete off) still hold content; VACUUM rewrites the file.
	if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
		return err
	}
	var busy, log, done int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("wal checkpoint incomplete because another process holds the database: rerun the purge")
	}
	return nil
}

func purgeDoneKey(key string) string { return "purge_done:" + key }

func (s *Store) PurgeDone(ctx context.Context, key string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM meta WHERE key=?)`, purgeDoneKey(key)).Scan(&ok)
	return ok, err
}

func (s *Store) MarkPurgeDone(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key, value) VALUES (?, '1')`, purgeDoneKey(key))
	return err
}
