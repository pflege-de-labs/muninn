package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/memory"
)

type NewMemory struct {
	Project, Title, Body, Applicability string
	Kind                                memory.Kind
	Tags                                []string
	Source                              memory.Source
}

type Patch struct {
	Title, Body, Applicability *string
	Kind                       *memory.Kind
	Tags                       *[]string
	IfVersion                  int64 // non-zero: fail with ErrStale unless the row is still at this version
}

type ListFilter struct {
	Projects   []string // nil = all
	Conflicts  bool
	ConflictOf string
	Status     memory.Status // empty = approved only; conflict copies via Conflicts
	Limit      int
}

const cols = `id, project, title, body, kind, applicability, tags, source, status, conflict_of,
	archive_reason, keep, replaces, replaced_versions, created_at, updated_at, version, base_version, updated_by, deleted`

type scanner interface{ Scan(...any) error }

func scan(r scanner) (memory.Memory, error) {
	var m memory.Memory
	var tags, replaces, versions string
	var created, updated int64
	err := r.Scan(&m.ID, &m.Project, &m.Title, &m.Body, &m.Kind, &m.Applicability, &tags, &m.Source,
		&m.Status, &m.ConflictOf, &m.ArchiveReason, &m.Keep, &replaces, &versions, &created, &updated, &m.Version, &m.BaseVersion, &m.UpdatedBy, &m.Deleted)
	if err != nil {
		return m, err
	}
	m.CreatedAt = time.Unix(0, created).UTC()
	m.UpdatedAt = time.Unix(0, updated).UTC()
	if err := json.Unmarshal([]byte(replaces), &m.Replaces); err != nil {
		return m, err
	}
	if len(m.Replaces) == 0 {
		m.Replaces = nil
	}
	if err := json.Unmarshal([]byte(versions), &m.ReplacedVersions); err != nil {
		return m, err
	}
	if len(m.ReplacedVersions) == 0 {
		m.ReplacedVersions = nil
	}
	return m, json.Unmarshal([]byte(tags), &m.Tags)
}

// getTx returns tombstones too; callers decide.
func getTx(ctx context.Context, tx *sql.Tx, id string) (memory.Memory, error) {
	m, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM memories WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

func (s *Store) Get(ctx context.Context, id string) (memory.Memory, error) {
	m, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM memories WHERE id=? AND deleted=0`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// putTx upserts the row and appends its op, bumping the clock; m.Version/UpdatedAt are set here.
func (s *Store) putTx(ctx context.Context, tx *sql.Tx, m memory.Memory, op string) (memory.Memory, error) {
	ver, err := s.nextVersion(ctx, tx)
	if err != nil {
		return m, err
	}
	m.Version = ver
	m.UpdatedBy = s.machine
	m.UpdatedAt = time.Unix(0, s.now().UnixNano()).UTC()
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if err := writeTx(ctx, tx, m); err != nil {
		return m, err
	}
	return m, logTx(ctx, tx, m, op)
}

// writeTx upserts the snapshot as given; remote rows and conflict copies keep their version key.
func writeTx(ctx context.Context, tx *sql.Tx, m memory.Memory) error {
	if m.Tags == nil {
		m.Tags = []string{}
	}
	tags, err := json.Marshal(m.Tags)
	if err != nil {
		return err
	}
	if m.Replaces == nil {
		m.Replaces = []string{}
	}
	replaces, err := json.Marshal(m.Replaces)
	if err != nil {
		return err
	}
	if m.ReplacedVersions == nil {
		m.ReplacedVersions = map[string]int64{}
	}
	versions, err := json.Marshal(m.ReplacedVersions)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memories(`+cols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET project=excluded.project, title=excluded.title, body=excluded.body,
		kind=excluded.kind, applicability=excluded.applicability, tags=excluded.tags, source=excluded.source,
		status=excluded.status, conflict_of=excluded.conflict_of, archive_reason=excluded.archive_reason,
		keep=excluded.keep, replaces=excluded.replaces, replaced_versions=excluded.replaced_versions, updated_at=excluded.updated_at,
		version=excluded.version, base_version=excluded.base_version, updated_by=excluded.updated_by,
		deleted=excluded.deleted`,
		m.ID, m.Project, m.Title, m.Body, m.Kind, m.Applicability, string(tags), m.Source, m.Status,
		m.ConflictOf, m.ArchiveReason, m.Keep, string(replaces), string(versions), m.CreatedAt.UnixNano(), m.UpdatedAt.UnixNano(), m.Version, m.BaseVersion, m.UpdatedBy, m.Deleted)
	return err
}

func logTx(ctx context.Context, tx *sql.Tx, m memory.Memory, op string) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ops(memory_id, op, version, payload) VALUES (?,?,?,?)`,
		m.ID, op, m.Version, string(payload))
	return err
}

func (s *Store) Create(ctx context.Context, n NewMemory) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) (err error) {
		m, err = s.createTx(ctx, tx, n)
		return err
	})
	if err != nil {
		return memory.Memory{}, err
	}
	return m, nil
}

func (s *Store) createTx(ctx context.Context, tx *sql.Tx, n NewMemory) (memory.Memory, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return memory.Memory{}, err
	}
	now := time.Unix(0, s.now().UnixNano()).UTC()
	m := memory.Memory{
		ID: id.String(), Project: n.Project, Title: n.Title, Body: n.Body, Applicability: n.Applicability,
		Kind: n.Kind, Tags: n.Tags, Source: n.Source, Status: memory.StatusApproved, CreatedAt: now,
	}
	if err := m.Validate(); err != nil {
		return memory.Memory{}, err
	}
	return s.putTx(ctx, tx, m, "create")
}

func (s *Store) updateTx(ctx context.Context, tx *sql.Tx, id string, p Patch) (memory.Memory, error) {
	m, err := getTx(ctx, tx, id)
	if err != nil {
		return m, err
	}
	if m.Deleted {
		return m, ErrNotFound
	}
	// An archived loser makes no conflict copy, so an edit to an archived row could vanish in a merge.
	if m.Status == memory.StatusArchived {
		return m, fmt.Errorf("%s is archived: run muninn restore %s first", id, id)
	}
	// An edit would change the merge the reviewer is asked to judge.
	if m.Status == memory.StatusCandidate || m.Status == memory.StatusRejected {
		return m, fmt.Errorf("%s is a merge proposal: approve or reject it", id)
	}
	if p.IfVersion != 0 && p.IfVersion != m.Version {
		return m, ErrStale
	}
	m.BaseVersion = m.Version
	if p.Title != nil {
		m.Title = *p.Title
	}
	if p.Body != nil {
		m.Body = *p.Body
	}
	if p.Applicability != nil {
		m.Applicability = *p.Applicability
	}
	if p.Kind != nil {
		m.Kind = *p.Kind
	}
	if p.Tags != nil {
		m.Tags = *p.Tags
	}
	if err := m.Validate(); err != nil {
		return m, err
	}
	return s.putTx(ctx, tx, m, "update")
}

func (s *Store) deleteTx(ctx context.Context, tx *sql.Tx, id string) error {
	m, err := getTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if m.Deleted {
		return ErrNotFound
	}
	m.BaseVersion = m.Version
	m.Deleted = true
	_, err = s.putTx(ctx, tx, m, "delete")
	return err
}

func (s *Store) Update(ctx context.Context, id string, p Patch) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) (err error) {
		m, err = s.updateTx(ctx, tx, id, p)
		return err
	})
	return m, err
}

func (s *Store) Delete(ctx context.Context, id string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error { return s.deleteTx(ctx, tx, id) })
}

func (s *Store) List(ctx context.Context, f ListFilter) ([]memory.Memory, error) {
	if f.Projects != nil && len(f.Projects) == 0 {
		return nil, nil
	}
	q := `SELECT ` + cols + ` FROM memories WHERE deleted=0`
	var args []any
	if f.Conflicts || f.ConflictOf != "" {
		q += ` AND status='conflict'`
	} else if f.Status == "" {
		q += ` AND status='approved'`
	}
	if f.ConflictOf != "" {
		q += ` AND conflict_of=?`
		args = append(args, f.ConflictOf)
	}
	if f.Status != "" {
		q += ` AND status=?`
		args = append(args, f.Status)
	}
	if f.Projects != nil {
		// #nosec G202 -- only a count of ? placeholders is concatenated; values are bound
		q += ` AND project IN (?` + strings.Repeat(",?", max(len(f.Projects)-1, 0)) + `)`
		for _, p := range f.Projects {
			args = append(args, p)
		}
	}
	q += ` ORDER BY updated_at DESC, id DESC`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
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
