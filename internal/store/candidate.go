package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/memory"
)

// CreateCandidate stores a distilled merge of replaces; nothing is archived until Approve.
func (s *Store) CreateCandidate(ctx context.Context, n NewMemory, replaces []string) (m memory.Memory, err error) {
	ids := slices.Clone(replaces)
	slices.Sort(ids)
	if len(ids) < 2 || len(slices.Compact(slices.Clone(ids))) != len(ids) {
		return m, errors.New("a candidate needs 2 or more distinct memories to replace")
	}
	id, err := uuid.NewV7()
	if err != nil {
		return m, err
	}
	m = memory.Memory{
		ID: id.String(), Project: n.Project, Title: n.Title, Body: n.Body, Applicability: n.Applicability,
		Kind: n.Kind, Tags: n.Tags, Source: memory.SourceDistilled, Status: memory.StatusCandidate,
		Replaces: ids, CreatedAt: time.Unix(0, s.now().UnixNano()).UTC(),
	}
	if err := m.Validate(); err != nil {
		return memory.Memory{}, err
	}
	m.ReplacedVersions = map[string]int64{}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		for _, r := range ids {
			o, err := getTx(ctx, tx, r)
			if err != nil {
				return fmt.Errorf("replaced memory %s: %w", r, err)
			}
			if o.Deleted || o.Status != memory.StatusApproved || o.ConflictOf != "" || o.Project != n.Project {
				return fmt.Errorf("%s is not a live approved memory of project %q", r, n.Project)
			}
			m.ReplacedVersions[r] = o.Version
		}
		m, err = s.putTx(ctx, tx, m, "candidate")
		return err
	})
	return m, err
}

func candidateTx(ctx context.Context, tx *sql.Tx, id string) (memory.Memory, error) {
	m, err := getTx(ctx, tx, id)
	if err != nil {
		return m, fmt.Errorf("%s: %w", id, err)
	}
	if m.Deleted || m.Status != memory.StatusCandidate {
		return m, fmt.Errorf("%s is not a candidate", id)
	}
	return m, nil
}

// Approve promotes the candidate and archives what it replaces in one tx.
func (s *Store) Approve(ctx context.Context, id string) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if m, err = candidateTx(ctx, tx, id); err != nil {
			return err
		}
		for _, r := range m.Replaces {
			o, err := getTx(ctx, tx, r)
			if err != nil || o.Deleted || o.Status != memory.StatusApproved || o.Version != m.ReplacedVersions[r] {
				return fmt.Errorf("replaced memory %s changed since the candidate was made: reject %s and run condense again", r, id)
			}
		}
		for _, r := range m.Replaces {
			if _, err := s.archiveTx(ctx, tx, r, "merged into "+id); err != nil {
				return err
			}
		}
		m.BaseVersion, m.Status = m.Version, memory.StatusApproved
		m, err = s.putTx(ctx, tx, m, "approve")
		return err
	})
	return m, err
}

// Reject keeps the candidate as a rejected row so condense skips the same set next time.
func (s *Store) Reject(ctx context.Context, id string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		m, err := candidateTx(ctx, tx, id)
		if err != nil {
			return err
		}
		m.BaseVersion, m.Status = m.Version, memory.StatusRejected
		_, err = s.putTx(ctx, tx, m, "reject")
		return err
	})
}

// RejectedSets returns the sorted Replaces of every live rejected row.
func (s *Store) RejectedSets(ctx context.Context) ([][]string, error) {
	ms, err := s.List(ctx, ListFilter{Status: memory.StatusRejected})
	if err != nil {
		return nil, err
	}
	var out [][]string
	for _, m := range ms {
		r := slices.Clone(m.Replaces)
		slices.Sort(r)
		out = append(out, r)
	}
	return out, nil
}

// PendingReplaced returns the ids named by live candidates.
func (s *Store) PendingReplaced(ctx context.Context) (map[string]bool, error) {
	ms, err := s.List(ctx, ListFilter{Status: memory.StatusCandidate})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range ms {
		for _, r := range m.Replaces {
			out[r] = true
		}
	}
	return out, nil
}

// UntouchedClusters returns the signatures of clusters the agent left alone; local only, never synced.
func (s *Store) UntouchedClusters(ctx context.Context) ([]string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='condense_untouched'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	return out, json.Unmarshal([]byte(v), &out)
}

func (s *Store) MarkUntouched(ctx context.Context, sig string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('condense_untouched', json_array(?))
		ON CONFLICT(key) DO UPDATE SET value=json_insert(value, '$[#]', ?)`, sig, sig)
	return err
}
