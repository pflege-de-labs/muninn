// Package store is the local SQLite memory store with op log and hybrid clock.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("memory not found")
	ErrStale    = errors.New("memory changed since it was read")
)

type Store struct {
	db      *sql.DB
	machine string
	now     func() time.Time
}

// FTS indexes the raw JSON tags column: punctuation is a separator, so it tokenizes like space-joined tags.
const schema = `
CREATE TABLE IF NOT EXISTS memories (
	id TEXT PRIMARY KEY,
	project TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	kind TEXT NOT NULL,
	applicability TEXT NOT NULL,
	tags TEXT NOT NULL,
	source TEXT NOT NULL,
	status TEXT NOT NULL,
	conflict_of TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	version INTEGER NOT NULL,
	base_version INTEGER NOT NULL,
	updated_by TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS memories_project ON memories(project);
CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
	title, body, applicability, tags, content='memories', content_rowid='rowid');
CREATE TRIGGER IF NOT EXISTS memories_ai AFTER INSERT ON memories BEGIN
	INSERT INTO memories_fts(rowid, title, body, applicability, tags)
	VALUES (new.rowid, new.title, new.body, new.applicability, new.tags);
END;
CREATE TRIGGER IF NOT EXISTS memories_ad AFTER DELETE ON memories BEGIN
	INSERT INTO memories_fts(memories_fts, rowid, title, body, applicability, tags)
	VALUES ('delete', old.rowid, old.title, old.body, old.applicability, old.tags);
END;
CREATE TRIGGER IF NOT EXISTS memories_au AFTER UPDATE ON memories BEGIN
	INSERT INTO memories_fts(memories_fts, rowid, title, body, applicability, tags)
	VALUES ('delete', old.rowid, old.title, old.body, old.applicability, old.tags);
	INSERT INTO memories_fts(rowid, title, body, applicability, tags)
	VALUES (new.rowid, new.title, new.body, new.applicability, new.tags);
END;
CREATE TABLE IF NOT EXISTS ops (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	memory_id TEXT NOT NULL,
	op TEXT NOT NULL,
	version INTEGER NOT NULL,
	payload TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS purged (id TEXT PRIMARY KEY);
`

// busy_timeout precedes journal_mode so new pooled connections wait instead of failing on the WAL switch.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One conn per process queues writers in Go; many connections starve under SQLite busy-polling.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init() error {
	ctx := context.Background()
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		if err := migrate(ctx, tx, s.now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key, value) VALUES ('machine_id', ?)`, uuid.NewString()); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='machine_id'`).Scan(&s.machine)
	})
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) MachineID() string { return s.machine }

// StoredMachineID reads the id from the DB; it differs from MachineID after another process ran Reidentify.
func (s *Store) StoredMachineID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='machine_id'`).Scan(&id)
	return id, err
}

func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// nextVersion must run inside a write tx: the immediate lock serializes the read-modify-write of meta.clock.
func (s *Store) nextVersion(ctx context.Context, tx *sql.Tx) (int64, error) {
	var clock int64
	var v string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='clock'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err == nil {
		if clock, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, fmt.Errorf("meta.clock: %w", err)
		}
	}
	ver := max(s.now().UnixNano(), clock+1)
	_, err = tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('clock', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.FormatInt(ver, 10))
	return ver, err
}
