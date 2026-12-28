package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/memory"
)

// ApplyResult counts rows changed by remote ops (Applied) and conflict copies created (Conflicts).
type ApplyResult struct{ Applied, Conflicts int }

func appliedKey(machine string) string { return "applied_seq:" + machine }

func (s *Store) AppliedSeq(ctx context.Context, machine string) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key=?`, appliedKey(machine)).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// ConflictCopyID is deterministic so every machine detecting the same conflict creates the same copy.
func ConflictCopyID(memoryID string, loserVersion int64, loserMachine string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(memoryID+"/"+strconv.FormatInt(loserVersion, 10)+"/"+loserMachine)).String()
}

// newer orders snapshots by the last-writer-wins key (Version, UpdatedBy).
func newer(a, b memory.Memory) bool {
	return a.Version > b.Version || a.Version == b.Version && a.UpdatedBy > b.UpdatedBy
}

// ApplyRemote applies ops in order and sets applied_seq:<machine>=lastSeq in one tx. Remote ops are not logged.
func (s *Store) ApplyRemote(ctx context.Context, machine string, lastSeq int64, ops []Op) (ApplyResult, error) {
	var res ApplyResult
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		for _, o := range ops {
			if err := s.applyTx(ctx, tx, o.Memory, &res); err != nil {
				return fmt.Errorf("apply op %d of %s: %w", o.Seq, machine, err)
			}
		}
		if err := s.unmergeRejectedTx(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			appliedKey(machine), strconv.FormatInt(lastSeq, 10))
		return err
	})
	return res, err
}

func (s *Store) applyTx(ctx context.Context, tx *sql.Tx, in memory.Memory, res *ApplyResult) error {
	if in.ID == "" || in.UpdatedBy == "" {
		return errors.New("snapshot without id or updated_by")
	}
	var gone bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM purged WHERE id IN (?, NULLIF(?, '')))`, in.ID, in.ConflictOf).Scan(&gone); err != nil {
		return err
	}
	if gone {
		return nil
	}
	if err := in.Validate(); err != nil {
		return err
	}
	// meta.value is TEXT: compare as integers, not strings.
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('clock', ?)
		ON CONFLICT(key) DO UPDATE SET value=CAST(max(CAST(value AS INTEGER), CAST(excluded.value AS INTEGER)) AS TEXT)`,
		strconv.FormatInt(in.Version, 10)); err != nil {
		return err
	}
	cur, err := getTx(ctx, tx, in.ID)
	if errors.Is(err, ErrNotFound) {
		res.Applied++
		return writeTx(ctx, tx, in)
	}
	if err != nil {
		return err
	}
	// Keep is grow-only so a restore pins the memory whichever snapshot wins.
	keep := cur.Keep || in.Keep
	if keep && !cur.Keep && !newer(in, cur) {
		cur.Keep = true
		if err := writeTx(ctx, tx, cur); err != nil {
			return err
		}
	}
	if in.Version == cur.Version && in.UpdatedBy == cur.UpdatedBy {
		return nil
	}
	win, lose := cur, in
	if newer(in, cur) {
		in.Keep = keep
		win, lose = in, cur
		res.Applied++
		if err := writeTx(ctx, tx, in); err != nil {
			return err
		}
	}
	// Stale losers (the winner was built on them), tombstones and copies are dropped.
	if win.BaseVersion >= lose.Version || lose.Deleted || lose.Status == memory.StatusConflict ||
		lose.Status == memory.StatusArchived || sameContent(win, lose) {
		return nil
	}
	cp := lose
	cp.ID = ConflictCopyID(lose.ID, lose.Version, lose.UpdatedBy)
	cp.Status = memory.StatusConflict
	cp.ConflictOf = lose.ID
	// Any existing row, tombstone included, means this copy was made before and maybe resolved.
	if _, err := getTx(ctx, tx, cp.ID); !errors.Is(err, ErrNotFound) {
		return err
	}
	res.Conflicts++
	if err := writeTx(ctx, tx, cp); err != nil {
		return err
	}
	return logTx(ctx, tx, cp, "conflict")
}

// unmergeRejectedTx brings back memories archived by an approve that lost to a concurrent reject of the same proposal.
func (s *Store) unmergeRejectedTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.id FROM memories m JOIN memories c ON m.archive_reason = 'merged into ' || c.id
		WHERE m.deleted=0 AND m.status='archived' AND c.deleted=0 AND c.status='rejected'`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		m, err := getTx(ctx, tx, id)
		if err != nil {
			return err
		}
		m.BaseVersion = m.Version
		m.Status, m.ArchiveReason = memory.StatusApproved, ""
		if _, err := s.putTx(ctx, tx, m, "restore"); err != nil {
			return err
		}
	}
	return nil
}

// Resolve makes the copy's content the new version of the original (undeleting it) and tombstones the copy.
func (s *Store) Resolve(ctx context.Context, copyID string) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		c, err := getTx(ctx, tx, copyID)
		if err != nil {
			return err
		}
		if c.Deleted || c.Status != memory.StatusConflict {
			return fmt.Errorf("%s is not an open conflict copy", copyID)
		}
		orig, err := getTx(ctx, tx, c.ConflictOf)
		if err != nil {
			return fmt.Errorf("original %s of conflict copy: %w", c.ConflictOf, err)
		}
		m = c
		m.ID, m.ConflictOf, m.Status = orig.ID, "", memory.StatusApproved
		// Resolving must not approve a proposal that nobody reviewed.
		if orig.Status == memory.StatusCandidate || orig.Status == memory.StatusRejected {
			m.Status = orig.Status
		}
		m.CreatedAt, m.BaseVersion, m.Keep = orig.CreatedAt, orig.Version, c.Keep || orig.Keep
		if err := m.Validate(); err != nil {
			return err
		}
		if m, err = s.putTx(ctx, tx, m, "update"); err != nil {
			return err
		}
		return s.deleteTx(ctx, tx, copyID)
	})
	return m, err
}

// sameContent is true when nothing a human would want to review differs between the snapshots.
func sameContent(a, b memory.Memory) bool {
	return a.Title == b.Title && a.Body == b.Body && a.Applicability == b.Applicability &&
		a.Kind == b.Kind && slices.Equal(a.Tags, b.Tags) && slices.Equal(a.Replaces, b.Replaces) &&
		maps.Equal(a.ReplacedVersions, b.ReplacedVersions) && a.Status == b.Status
}
