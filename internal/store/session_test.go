package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func record(t *testing.T, s *Store, id, project string, size int64, ended bool) {
	t.Helper()
	if err := s.RecordSession(ctx, id, "/t/"+id, project, size, ended); err != nil {
		t.Fatal(err)
	}
}

func pendingSessions(t *testing.T, s *Store) []Session {
	t.Helper()
	got, err := s.PendingSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRecordSessionInsertsOnce(t *testing.T) {
	s := open(t)
	clockAt(s, time.Now())
	if ok, err := s.HasSession(ctx, "a"); ok || err != nil {
		t.Fatalf("before: %v %v", ok, err)
	}
	record(t, s, "a", "p1", 1, false)
	first := pendingSessions(t, s)[0]
	if err := s.RecordSession(ctx, "a", "/moved", "p2", 2, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasSession(ctx, "a"); !ok || err != nil {
		t.Fatalf("after: %v %v", ok, err)
	}
	got := pendingSessions(t, s)
	if len(got) != 1 {
		t.Fatalf("rows: %+v", got)
	}
	g := got[0]
	if g.Project != "p1" || g.Path != "/moved" || !g.FirstSeen.Equal(first.FirstSeen) || !g.LastSeen.After(first.LastSeen) {
		t.Fatalf("got %+v, first %+v", g, first)
	}
	if !first.FirstSeen.Equal(first.LastSeen) || !g.EndedAt.IsZero() || g.DistilledSize != 0 || g.State != SessionPending {
		t.Fatalf("defaults: %+v %+v", first, g)
	}
}

func TestRecordSessionEnded(t *testing.T) {
	s := open(t)
	clockAt(s, time.Now())
	record(t, s, "a", "p", 1, true)
	record(t, s, "b", "p", 1, false)
	record(t, s, "b", "p", 1, true)
	for _, g := range pendingSessions(t, s) {
		if !g.EndedAt.Equal(g.LastSeen) {
			t.Fatalf("ended_at: %+v", g)
		}
	}
	ended := pendingSessions(t, s)[0].EndedAt
	record(t, s, "a", "p", 1, false)
	if got := pendingSessions(t, s)[0].EndedAt; !got.Equal(ended) {
		t.Fatalf("ended_at lost: %v != %v", got, ended)
	}
}

func TestResumedSessionBecomesPending(t *testing.T) {
	s := open(t)
	record(t, s, "a", "p", 100, false)
	if err := s.MarkSessionDone(ctx, "a", 100); err != nil {
		t.Fatal(err)
	}
	record(t, s, "a", "p", 100, false)
	if got := pendingSessions(t, s); len(got) != 0 {
		t.Fatalf("same size: %+v", got)
	}
	record(t, s, "a", "p", 150, false)
	if got := pendingSessions(t, s); len(got) != 1 || got[0].DistilledSize != 100 {
		t.Fatalf("grown: %+v", got)
	}
	if err := s.MarkSessionLost(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	record(t, s, "a", "p", 200, false)
	if got := pendingSessions(t, s); len(got) != 0 {
		t.Fatalf("lost revived: %+v", got)
	}
}

func TestSessionBacklog(t *testing.T) {
	s := open(t)
	if n, oldest, err := s.SessionBacklog(ctx); n != 0 || !oldest.IsZero() || err != nil {
		t.Fatalf("empty: %d %v %v", n, oldest, err)
	}
	clockAt(s, time.Now())
	for _, id := range []string{"done", "z-older", "a-newer", "lost"} {
		record(t, s, id, "p", 1, false)
	}
	if err := s.MarkSessionDone(ctx, "done", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionLost(ctx, "lost"); err != nil {
		t.Fatal(err)
	}
	got := pendingSessions(t, s)
	if len(got) != 2 || got[0].ID != "z-older" || got[1].ID != "a-newer" {
		t.Fatalf("pending: %+v", got)
	}
	n, oldest, err := s.SessionBacklog(ctx)
	if n != 2 || !oldest.Equal(got[0].FirstSeen) || err != nil {
		t.Fatalf("backlog: %d %v %v", n, oldest, err)
	}
}

func TestSessionsNotInOpLog(t *testing.T) {
	s := open(t)
	mkID(t, s, "m")
	before, err := s.PendingOps(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	record(t, s, "a", "p", 1, true)
	if err := s.MarkSessionDone(ctx, "a", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionLost(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	after, err := s.PendingOps(ctx, 0)
	if err != nil || len(after) != len(before) {
		t.Fatalf("ops %d -> %d: %v", len(before), len(after), err)
	}
}

func TestMigrationV3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:2] {
		if err := m(ctx, tx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES ('schema_version', '2')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := metaVal(t, s, "schema_version"); v != "3" {
		t.Fatalf("schema_version = %s", v)
	}
	sqlx(t, s, `SELECT id, path, project, first_seen, last_seen, ended_at, distilled_size, state FROM sessions`)
	sqlx(t, s, `SELECT id, session_id, project, title, body, applicability, kind, tags, created_at, state FROM drafts`)
}

func TestSession(t *testing.T) {
	s := open(t)
	record(t, s, "a", "p", 1, true)
	got, err := s.Session(ctx, "a")
	if err != nil || got != pendingSessions(t, s)[0] {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := s.Session(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
