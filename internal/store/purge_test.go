package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

func mustPurge(t *testing.T, s *Store, ids ...string) PurgeResult {
	t.Helper()
	res, err := s.Purge(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPurgeRemovesRowsAndCopies(t *testing.T) {
	a, b, id := concurrentEdit(t)
	exchange(t, a, b)
	cp := oneCopy(t, a, b)
	if res := mustPurge(t, b, id); res.Rows != 2 {
		t.Fatalf("rows %d", res.Rows)
	}
	for _, x := range []string{id, cp.ID} {
		if _, err := b.Get(ctx, x); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v", x, err)
		}
	}
	rows, unknown, err := b.PurgeTargets(ctx, []string{id, cp.ID})
	if err != nil || len(rows) != 0 || len(unknown) != 0 {
		t.Fatalf("%v %v %v", rows, unknown, err)
	}
}

func TestPurgeRejectsEmptyID(t *testing.T) {
	s := open(t)
	m, _ := s.Create(ctx, nm("p", "t"))
	if _, err := s.Purge(ctx, []string{""}); err == nil {
		t.Fatal("Purge accepted empty id")
	}
	if _, _, err := s.PurgeTargets(ctx, []string{m.ID, ""}); err == nil {
		t.Fatal("PurgeTargets accepted empty id")
	}
	if _, err := s.Get(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.PurgeDone(ctx, ""); ok {
		t.Fatal("unexpected marker")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM purged`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("purged rows %d %v", n, err)
	}
}

func TestPurgeTombstoned(t *testing.T) {
	s := open(t)
	m, _ := s.Create(ctx, nm("p", "t"))
	if err := s.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.PurgeTargets(ctx, []string{m.ID})
	if err != nil || len(rows) != 1 || !rows[0].Deleted {
		t.Fatalf("%v %v", rows, err)
	}
	if res := mustPurge(t, s, m.ID); res.Rows != 1 {
		t.Fatalf("rows %d", res.Rows)
	}
}

func TestPurgeBlanksOwnOps(t *testing.T) {
	s := open(t)
	m, _ := s.Create(ctx, nm("p", "secret"))
	if _, err := s.Update(ctx, m.ID, Patch{Title: str("secret2")}); err != nil {
		t.Fatal(err)
	}
	res := mustPurge(t, s, m.ID)
	ops, err := s.PendingOps(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, o := range ops {
		if o.Memory.ID != m.ID {
			continue
		}
		if o.Memory.Title != "" || !o.Memory.Deleted {
			t.Fatalf("op not blanked: %+v", o)
		}
		seqs = append(seqs, o.Seq)
	}
	if len(seqs) != 2 || !slices.Equal(seqs, res.Seqs) {
		t.Fatalf("seqs %v vs %v", seqs, res.Seqs)
	}
}

func TestPurgeIdempotent(t *testing.T) {
	s := open(t)
	m, _ := s.Create(ctx, nm("p", "t"))
	first := mustPurge(t, s, m.ID)
	second := mustPurge(t, s, m.ID)
	if second.Rows != 0 || len(first.Seqs) == 0 || !slices.Equal(first.Seqs, second.Seqs) {
		t.Fatalf("%+v vs %+v", first, second)
	}
}

func TestPurgeTargetsUnknown(t *testing.T) {
	s := open(t)
	_, unknown, err := s.PurgeTargets(ctx, []string{"nope"})
	if err != nil || !slices.Equal(unknown, []string{"nope"}) {
		t.Fatalf("%v %v", unknown, err)
	}
	mustPurge(t, s, "nope")
	if _, unknown, _ = s.PurgeTargets(ctx, []string{"nope"}); len(unknown) != 0 {
		t.Fatalf("still unknown: %v", unknown)
	}
}

func TestApplySkipsPurged(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	ship(t, a, b)
	mustPurge(t, b, m.ID)
	if _, err := a.Update(ctx, m.ID, Patch{Title: str("again")}); err != nil {
		t.Fatal(err)
	}
	if res := ship(t, a, b); res.Applied != 0 {
		t.Fatalf("%+v", res)
	}
	if _, err := b.Get(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestApplySkipsPurgedConflictOf(t *testing.T) {
	b := open(t)
	m := memory.Memory{ID: "orig"}
	mustPurge(t, b, m.ID)
	cp := memory.Memory{ID: "fresh", ConflictOf: m.ID, Project: "p", Title: "t", Body: "b", Applicability: "a",
		Kind: memory.KindGotcha, Status: memory.StatusConflict, Version: 5, UpdatedBy: "x"}
	res, err := b.ApplyRemote(ctx, "x", 1, []Op{{Seq: 1, Memory: cp}})
	if err != nil || res.Applied != 0 || res.Conflicts != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := getRaw(t, b, "fresh"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func getRaw(t *testing.T, s *Store, id string) (memory.Memory, error) {
	t.Helper()
	rows, _, err := s.PurgeTargets(ctx, []string{id})
	if err != nil || len(rows) == 0 {
		return memory.Memory{}, ErrNotFound
	}
	return rows[0], nil
}

func TestPlaceholderOnUnawareStore(t *testing.T) {
	a, c := pair(t)
	m, _ := a.Create(ctx, nm("p", "secret"))
	mustPurge(t, a, m.ID)
	ship(t, a, c)
	if l, _ := c.List(ctx, ListFilter{}); len(l) != 0 {
		t.Fatalf("%v", l)
	}
	rows, _, err := c.PurgeTargets(ctx, []string{m.ID})
	if err != nil || len(rows) != 1 || rows[0].Title != "" || !rows[0].Deleted {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestPurgeDone(t *testing.T) {
	s := open(t)
	if ok, err := s.PurgeDone(ctx, "purges/x"); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if err := s.MarkPurgeDone(ctx, "purges/x"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.PurgeDone(ctx, "purges/x"); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestPurgeScrubsDBFile(t *testing.T) {
	const secret = "zqxsecretvalue"
	path := filepath.Join(t.TempDir(), "muninn.db")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	other, err := Open(path) // like a running `muninn mcp`
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	m, err := w.Create(ctx, NewMemory{Project: "p", Title: secret, Body: secret, Applicability: secret,
		Kind: memory.KindGotcha, Tags: []string{secret}, Source: memory.SourceHuman})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Update(ctx, m.ID, Patch{Body: str(secret + " v2")}); err != nil {
		t.Fatal(err)
	}
	raw := func() (db, wal []byte) {
		db, _ = os.ReadFile(path)
		wal, _ = os.ReadFile(path + "-wal")
		return
	}
	if db, wal := raw(); !bytes.Contains(db, []byte(secret)) && !bytes.Contains(wal, []byte(secret)) {
		t.Fatal("secret not visible before purge; test is blind")
	}
	mustPurge(t, w, m.ID)
	db, wal := raw()
	if bytes.Contains(db, []byte(secret)) || bytes.Contains(wal, []byte(secret)) {
		t.Fatalf("secret survives: db=%v wal=%v", bytes.Contains(db, []byte(secret)), bytes.Contains(wal, []byte(secret)))
	}
}

func TestPurgeScrubsPagesFreedBeforeUpgrade(t *testing.T) {
	const secret = "zqxsecretvalue"
	path := filepath.Join(t.TempDir(), "muninn.db")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ExecContext(ctx, `PRAGMA secure_delete=0`); err != nil { // the old binary
		t.Fatal(err)
	}
	m, err := w.Create(ctx, NewMemory{Project: "p", Title: secret, Body: secret, Applicability: "a", Kind: memory.KindGotcha, Source: memory.SourceHuman})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if _, err := w.Create(ctx, NewMemory{Project: "p", Title: "other", Body: "filler", Applicability: "a", Kind: memory.KindGotcha, Source: memory.SourceHuman}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	var busy, log, done int
	if err := w.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if db, _ := os.ReadFile(path); !bytes.Contains(db, []byte(secret)) {
		t.Fatal("secret not left in free pages; test is blind")
	}
	w, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	mustPurge(t, w, m.ID)
	db, _ := os.ReadFile(path)
	wal, _ := os.ReadFile(path + "-wal")
	if bytes.Contains(db, []byte(secret)) || bytes.Contains(wal, []byte(secret)) {
		t.Fatal("secret survives in free pages")
	}
}

func TestPurgeRefusesConflictCopy(t *testing.T) {
	a, b, id := concurrentEdit(t)
	exchange(t, a, b)
	cp := oneCopy(t, a, b)
	want := cp.ID + " is a conflict copy of " + id + ": purge " + id
	if _, _, err := b.PurgeTargets(ctx, []string{cp.ID}); err == nil || err.Error() != want {
		t.Fatalf("PurgeTargets: %v", err)
	}
	if _, err := b.Purge(ctx, []string{cp.ID}); err == nil || err.Error() != want {
		t.Fatalf("Purge: %v", err)
	}
	if _, err := b.Get(ctx, cp.ID); err != nil {
		t.Fatal(err)
	}
}
