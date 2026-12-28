package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

// migrations[i] upgrades schema_version i to i+1; append, never edit.
var migrations = []func(ctx context.Context, tx *sql.Tx, now time.Time) error{
	func(ctx context.Context, tx *sql.Tx, now time.Time) error {
		for _, q := range []string{
			`ALTER TABLE memories ADD COLUMN archive_reason TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE memories ADD COLUMN keep INTEGER NOT NULL DEFAULT 0`,
			`CREATE TABLE recalls (memory_id TEXT NOT NULL, machine TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(memory_id, machine))`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key, value) VALUES ('recall_since', ?)`, strconv.FormatInt(now.UnixNano(), 10))
		return err
	},
	func(ctx context.Context, tx *sql.Tx, _ time.Time) error {
		for _, q := range []string{
			`ALTER TABLE memories ADD COLUMN replaces TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE memories ADD COLUMN replaced_versions TEXT NOT NULL DEFAULT '{}'`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	func(ctx context.Context, tx *sql.Tx, _ time.Time) error {
		for _, q := range []string{
			`CREATE TABLE sessions (id TEXT PRIMARY KEY, path TEXT NOT NULL, project TEXT NOT NULL DEFAULT '',
				first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0,
				distilled_size INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'pending')`,
			`CREATE TABLE drafts (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, project TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL, body TEXT NOT NULL, applicability TEXT NOT NULL, kind TEXT NOT NULL,
				tags TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'pending')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
}

func migrate(ctx context.Context, tx *sql.Tx, now time.Time) error {
	var v int
	var raw string
	switch err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='schema_version'`).Scan(&raw); err {
	case nil:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("meta.schema_version: %w", err)
		}
		v = n
	case sql.ErrNoRows:
	default:
		return err
	}
	for ; v < len(migrations); v++ {
		if err := migrations[v](ctx, tx, now); err != nil {
			return fmt.Errorf("migrate to schema %d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.Itoa(v+1)); err != nil {
			return err
		}
	}
	return nil
}

// Archive hides a live approved memory from default listing and search.
func (s *Store) Archive(ctx context.Context, id, reason string) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) (err error) {
		m, err = s.archiveTx(ctx, tx, id, reason)
		return err
	})
	return m, err
}

// ArchiveStale archives id only if it is still stale, since a sync may have restored or recalled it after Stale.
func (s *Store) ArchiveStale(ctx context.Context, id, reason string, before time.Time) (memory.Memory, bool, error) {
	return s.archiveIf(ctx, id, reason, staleWhere, memory.StatusApproved, before.UnixNano())
}

// ArchiveUnlessKept archives id unless keep is set at write time, since a restore can land after the caller read it.
func (s *Store) ArchiveUnlessKept(ctx context.Context, id, reason string) (memory.Memory, bool, error) {
	return s.archiveIf(ctx, id, reason, `keep=0`)
}

// archiveIf archives id only if its row matches where inside the same tx.
func (s *Store) archiveIf(ctx context.Context, id, reason, where string, args ...any) (m memory.Memory, archived bool, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		// #nosec G202 -- where is a constant from this package; values are bound
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memories WHERE id=? AND `+where+`)`,
			append([]any{id}, args...)...).Scan(&archived); err != nil || !archived {
			return err
		}
		m, err = s.archiveTx(ctx, tx, id, reason)
		return err
	})
	return m, archived && err == nil, err
}

func (s *Store) archiveTx(ctx context.Context, tx *sql.Tx, id, reason string) (memory.Memory, error) {
	m, err := getTx(ctx, tx, id)
	if err != nil {
		return m, err
	}
	if m.Deleted || m.Status != memory.StatusApproved || m.ConflictOf != "" {
		return m, fmt.Errorf("%s is not a live approved memory", id)
	}
	m.BaseVersion = m.Version
	m.Status, m.ArchiveReason = memory.StatusArchived, reason
	return s.putTx(ctx, tx, m, "archive")
}

// Restore returns an archived memory to approved and pins it against auto-archiving.
func (s *Store) Restore(ctx context.Context, id string) (m memory.Memory, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if m, err = getTx(ctx, tx, id); err != nil {
			return err
		}
		if m.Deleted || m.Status != memory.StatusArchived {
			return fmt.Errorf("%s is not archived", id)
		}
		m.BaseVersion = m.Version
		m.Status, m.ArchiveReason, m.Keep = memory.StatusApproved, "", true
		m, err = s.putTx(ctx, tx, m, "restore")
		return err
	})
	return m, err
}
