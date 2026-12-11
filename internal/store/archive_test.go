package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

func metaVal(t *testing.T, s *Store, key string) string {
	t.Helper()
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&v); err != nil {
		t.Fatal(key, err)
	}
	return v
}

func TestMigrateOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES ('machine_id', 'old')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := metaVal(t, s, "schema_version"); v != "1" {
		t.Fatalf("schema_version = %s", v)
	}
	if metaVal(t, s, "recall_since") == "" {
		t.Fatal("recall_since empty")
	}
	for _, col := range []string{"archive_reason", "keep"} {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('memories') WHERE name=?`, col).Scan(&n); err != nil || n != 1 {
			t.Fatalf("column %s: n=%d err=%v", col, n, err)
		}
	}
	if _, err := s.db.Exec(`SELECT memory_id, machine, at FROM recalls`); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateKeepsRecallSince(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first := metaVal(t, s, "recall_since")
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := metaVal(t, s, "recall_since"); got != first {
		t.Fatalf("recall_since changed: %s -> %s", first, got)
	}
}

func TestArchiveRestore(t *testing.T) {
	s := open(t)
	c, _ := s.Create(ctx, nm("p", "t"))
	a, err := s.Archive(ctx, c.ID, "r")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != memory.StatusArchived || a.ArchiveReason != "r" || a.BaseVersion != c.Version {
		t.Fatalf("archived: %+v", a)
	}
	r, err := s.Restore(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != memory.StatusApproved || !r.Keep || r.ArchiveReason != "" {
		t.Fatalf("restored: %+v", r)
	}
}

func TestArchiveRejects(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	exchange(t, a, b)
	t1, t2 := "x", "y"
	a.Update(ctx, m.ID, Patch{Title: &t1})
	b.Update(ctx, m.ID, Patch{Title: &t2})
	exchange(t, a, b)
	cs := conflicts(t, a)
	if len(cs) != 1 {
		t.Fatalf("want 1 copy, got %d", len(cs))
	}
	if _, err := a.Archive(ctx, cs[0].ID, "r"); err == nil {
		t.Fatal("archived a conflict copy")
	}
	gone, _ := a.Create(ctx, nm("p", "gone"))
	a.Delete(ctx, gone.ID)
	if _, err := a.Archive(ctx, gone.ID, "r"); err == nil {
		t.Fatal("archived a tombstone")
	}
	if _, err := a.Archive(ctx, m.ID, "r"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Archive(ctx, m.ID, "r"); err == nil {
		t.Fatal("archived an archived row")
	}
	live, _ := a.Create(ctx, nm("p", "live"))
	if _, err := a.Restore(ctx, live.ID); err == nil {
		t.Fatal("restored an approved row")
	}
}

func TestListHidesArchived(t *testing.T) {
	s := open(t)
	m1, _ := s.Create(ctx, nm("p", "one"))
	s.Create(ctx, nm("p", "two"))
	if _, err := s.Archive(ctx, m1.ID, "why"); err != nil {
		t.Fatal(err)
	}
	ms, err := s.List(ctx, ListFilter{})
	if err != nil || len(ms) != 1 {
		t.Fatalf("default list: %d %v", len(ms), err)
	}
	ms, err = s.List(ctx, ListFilter{Status: memory.StatusArchived})
	if err != nil || len(ms) != 1 || ms[0].ArchiveReason != "why" {
		t.Fatalf("archived list: %+v %v", ms, err)
	}
}

func TestArchiveConcurrentNoCopy(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	exchange(t, a, b)
	if _, err := a.Archive(ctx, m.ID, "ra"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Archive(ctx, m.ID, "rb"); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	if len(conflicts(t, a)) != 0 || len(conflicts(t, b)) != 0 {
		t.Fatal("conflict copy made for concurrent archives")
	}
	ga, _ := a.Get(ctx, m.ID)
	gb, _ := b.Get(ctx, m.ID)
	if ga.Status != memory.StatusArchived || gb.Status != memory.StatusArchived ||
		ga.Version != gb.Version || ga.UpdatedBy != gb.UpdatedBy {
		t.Fatalf("diverged: %+v %+v", ga, gb)
	}
}

func TestSameContentNoCopy(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	exchange(t, a, b)
	title := "same"
	a.Update(ctx, m.ID, Patch{Title: &title})
	b.Update(ctx, m.ID, Patch{Title: &title})
	exchange(t, a, b)
	if len(conflicts(t, a)) != 0 || len(conflicts(t, b)) != 0 {
		t.Fatal("conflict copy made for identical content")
	}
}

func TestArchiveBeatsEditMakesCopy(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	exchange(t, a, b)
	t1, t2 := "a-edit", "b-edit"
	a.Update(ctx, m.ID, Patch{Title: &t1})
	if _, err := a.Archive(ctx, m.ID, "r"); err != nil {
		t.Fatal(err)
	}
	b.Update(ctx, m.ID, Patch{Title: &t2})
	exchange(t, a, b)
	for _, s := range []*Store{a, b} {
		cs := conflicts(t, s)
		if len(cs) != 1 || cs[0].Title != t2 {
			t.Fatalf("want one copy of b's edit, got %+v", cs)
		}
		if g, _ := s.Get(ctx, m.ID); g.Status != memory.StatusArchived {
			t.Fatalf("status %s", g.Status)
		}
	}
}
