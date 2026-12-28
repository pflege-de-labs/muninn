package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/memory"
)

const (
	DraftPending  = "pending"
	DraftRejected = "rejected"
)

// Draft is a local lesson proposal from a session; it is never in the op log.
type Draft struct {
	ID, SessionID, Project, Title, Body, Applicability string
	Kind                                               memory.Kind
	Tags                                               []string
	CreatedAt                                          time.Time
	State                                              string
}

// Known is what distilling needs to avoid proposing a lesson again.
type Known struct{ Title, Applicability string }

const draftCols = `id, session_id, project, title, body, applicability, kind, tags, created_at, state`

func scanDraft(r scanner) (Draft, error) {
	var d Draft
	var tags string
	var created int64
	err := r.Scan(&d.ID, &d.SessionID, &d.Project, &d.Title, &d.Body, &d.Applicability, &d.Kind, &tags, &created, &d.State)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.CreatedAt = unixTime(created)
	return d, json.Unmarshal([]byte(tags), &d.Tags)
}

// AddDraft stores a pending draft.
func (s *Store) AddDraft(ctx context.Context, d Draft) (out Draft, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) (err error) {
		out, err = s.addDraftTx(ctx, tx, d)
		return err
	})
	if err != nil {
		return Draft{}, err
	}
	return out, nil
}

// ErrSessionChanged means another run committed the session first.
var ErrSessionChanged = errors.New("session changed during the run")

// CommitSession stores drafts and state together and only for the part read, so overlapping runs never store it twice.
func (s *Store) CommitSession(ctx context.Context, id string, from int64, readStart time.Time, size int64, drafts []Draft) (out []Draft, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		for _, d := range drafts {
			d, err := s.addDraftTx(ctx, tx, d)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		// a session recorded after reading started has more to distill
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET state=CASE WHEN last_seen>? THEN ? ELSE ? END, distilled_size=?
			WHERE id=? AND state=? AND distilled_size=?`,
			readStart.UnixNano(), SessionPending, SessionDone, size, id, SessionPending, from)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrSessionChanged
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// addDraftTx validates on insert so approve cannot fail on content later.
func (s *Store) addDraftTx(ctx context.Context, tx *sql.Tx, d Draft) (Draft, error) {
	m := memory.Memory{Title: d.Title, Body: d.Body, Applicability: d.Applicability, Kind: d.Kind}
	if err := m.Validate(); err != nil {
		return Draft{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Draft{}, err
	}
	d.ID, d.State, d.CreatedAt = id.String(), DraftPending, time.Unix(0, s.now().UnixNano()).UTC()
	if d.Tags == nil {
		d.Tags = []string{}
	}
	tags, err := json.Marshal(d.Tags)
	if err != nil {
		return Draft{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO drafts(`+draftCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.SessionID, d.Project, d.Title, d.Body, d.Applicability, d.Kind, string(tags), d.CreatedAt.UnixNano(), d.State)
	if err != nil {
		return Draft{}, err
	}
	return d, nil
}

// Drafts lists the drafts in one state, oldest first.
func (s *Store) Drafts(ctx context.Context, state string) ([]Draft, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+draftCols+` FROM drafts WHERE state=? ORDER BY created_at, id`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Draft
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDraft(ctx context.Context, id string) (Draft, error) {
	return scanDraft(s.db.QueryRowContext(ctx, `SELECT `+draftCols+` FROM drafts WHERE id=?`, id))
}

// ApproveDraft turns a pending draft into a memory and drops the draft in one transaction.
func (s *Store) ApproveDraft(ctx context.Context, id string) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		d, err := scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM drafts WHERE id=? AND state=?`, id, DraftPending))
		if err != nil {
			return err
		}
		m, err = s.createTx(ctx, tx, NewMemory{Project: d.Project, Title: d.Title, Body: d.Body,
			Applicability: d.Applicability, Kind: d.Kind, Tags: d.Tags, Source: memory.SourceDistilled})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM drafts WHERE id=?`, id)
		return err
	})
	if err != nil {
		return memory.Memory{}, err
	}
	return m, nil
}

// RejectDraft keeps title and applicability so the lesson is not proposed again.
func (s *Store) RejectDraft(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE drafts SET state=?, body='' WHERE id=? AND state=?`, DraftRejected, id, DraftPending)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// KnownLessons returns title and applicability of memories and drafts in projects; nil = all.
func (s *Store) KnownLessons(ctx context.Context, projects []string) ([]Known, error) {
	if projects != nil && len(projects) == 0 {
		return nil, nil
	}
	in := ""
	var args []any
	if projects != nil {
		in = ` AND project IN (?` + strings.Repeat(",?", max(len(projects)-1, 0)) + `)`
		for _, p := range projects {
			args = append(args, p)
		}
		args = append(args, args...)
	}
	// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
	q := `SELECT title, applicability FROM memories WHERE deleted=0 AND status='approved' AND conflict_of=''` + in +
		` UNION ALL SELECT title, applicability FROM drafts WHERE state IN ('pending','rejected')` + in
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Known
	for rows.Next() {
		var k Known
		if err := rows.Scan(&k.Title, &k.Applicability); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
