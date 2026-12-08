package store

import (
	"context"
	"strings"
	"unicode"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

type SearchQuery struct {
	Text     string
	Projects []string // nil = all
	Kind     memory.Kind
	Limit    int
}

type Hit struct {
	memory.Memory
	Snippet string
}

// qualified so columns don't collide with same-named memories_fts columns.
var mcols = "m." + strings.ReplaceAll(strings.Join(strings.Fields(cols), ""), ",", ",m.")

func (s *Store) Search(ctx context.Context, q SearchQuery) ([]Hit, error) {
	toks := strings.FieldsFunc(q.Text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(toks) == 0 || (q.Projects != nil && len(q.Projects) == 0) {
		return nil, nil
	}
	for i, t := range toks {
		toks[i] = `"` + t + `"`
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}
	limit = min(limit, 50)
	hits, err := s.search(ctx, strings.Join(toks, " AND "), q, limit)
	if err != nil || len(hits) > 0 || len(toks) == 1 {
		return hits, err
	}
	return s.search(ctx, strings.Join(toks, " OR "), q, limit)
}

func (s *Store) search(ctx context.Context, match string, q SearchQuery, limit int) ([]Hit, error) {
	// #nosec G202 -- mcols is a constant column list; all values are bound via ?
	sql := `SELECT ` + mcols + `, snippet(memories_fts, 1, '', '', '...', 16)
		FROM memories_fts JOIN memories m ON m.rowid = memories_fts.rowid
		WHERE memories_fts MATCH ? AND m.deleted=0 AND m.status='approved'`
	args := []any{match}
	if q.Projects != nil {
		sql += ` AND m.project IN (?` + strings.Repeat(",?", len(q.Projects)-1) + `)`
		for _, p := range q.Projects {
			args = append(args, p)
		}
	}
	if q.Kind != "" {
		sql += ` AND m.kind=?`
		args = append(args, q.Kind)
	}
	sql += ` ORDER BY bm25(memories_fts) LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if h.Memory, err = scan(withExtra{rows, &h.Snippet}); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// withExtra lets scan() read a trailing column after the memory columns.
type withExtra struct {
	scanner
	extra any
}

func (w withExtra) Scan(dest ...any) error { return w.scanner.Scan(append(dest, w.extra)...) }
