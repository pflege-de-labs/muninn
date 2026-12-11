package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

var ctx = context.Background()

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func nm(project, title string) NewMemory {
	return NewMemory{Project: project, Title: title, Body: "body", Applicability: "when", Kind: memory.KindGotcha,
		Tags: []string{"a", "b"}, Source: memory.SourceHuman}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	s := open(t)
	c, err := s.Create(ctx, nm("p", "t1"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.Title != "t1" || g.Project != "p" || g.Status != memory.StatusApproved || len(g.Tags) != 2 ||
		g.Version <= 0 || g.BaseVersion != 0 || g.UpdatedBy != s.MachineID() || !g.CreatedAt.Equal(c.CreatedAt) {
		t.Fatalf("bad memory %+v", g)
	}
	title := "t2"
	u, err := s.Update(ctx, c.ID, Patch{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if u.BaseVersion != g.Version || u.Version <= g.Version || u.Title != "t2" {
		t.Fatalf("bad update %+v", u)
	}
	if err := s.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestUpdateRejectsInvalid(t *testing.T) {
	s := open(t)
	c, _ := s.Create(ctx, nm("p", "t"))
	empty := ""
	if _, err := s.Update(ctx, c.ID, Patch{Title: &empty}); err == nil {
		t.Fatal("want error")
	}
	g, _ := s.Get(ctx, c.ID)
	if g.Title != "t" || g.Version != c.Version {
		t.Fatalf("row changed: %+v", g)
	}
	if ops, _ := s.PendingOps(ctx, 0); len(ops) != 1 {
		t.Fatalf("want 1 op, got %d", len(ops))
	}
}

func TestOpsLog(t *testing.T) {
	s := open(t)
	c, _ := s.Create(ctx, nm("p", "t"))
	title := "x"
	s.Update(ctx, c.ID, Patch{Title: &title})
	s.Delete(ctx, c.ID)
	ops, err := s.PendingOps(ctx, 10)
	if err != nil || len(ops) != 3 {
		t.Fatalf("ops=%d err=%v", len(ops), err)
	}
	for i, o := range ops {
		if o.Seq != int64(i+1) {
			t.Fatalf("seq %d at %d", o.Seq, i)
		}
	}
	if !ops[2].Memory.Deleted || ops[0].Memory.Deleted {
		t.Fatal("tombstone wrong")
	}
	if err := s.MarkPushed(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if ops, _ = s.PendingOps(ctx, 10); len(ops) != 1 || ops[0].Seq != 3 {
		t.Fatalf("got %+v", ops)
	}
}

func TestClockMonotonic(t *testing.T) {
	s := open(t)
	T := time.Unix(1_000_000, 0)
	s.now = func() time.Time { return T.Add(-time.Hour) }
	c, _ := s.Create(ctx, nm("p", "t"))
	s.now = func() time.Time { return T }
	a, b := "a", "b"
	u1, _ := s.Update(ctx, c.ID, Patch{Title: &a})
	u2, _ := s.Update(ctx, c.ID, Patch{Title: &b})
	if u1.Version != T.UnixNano() || u2.Version != T.UnixNano()+1 {
		t.Fatalf("versions %d %d", u1.Version, u2.Version)
	}
}

func TestMachineIDPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.db")
	s1, _ := Open(p)
	id := s1.MachineID()
	s1.Close()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.MachineID() != id {
		t.Fatal("id changed")
	}
	if open(t).MachineID() == id {
		t.Fatal("id reused")
	}
}

func TestConcurrentWriters(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.db")
	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for _, s := range []*Store{a, b} {
		for range 50 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.Create(ctx, nm("p", "t")); err != nil {
					errs <- err
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if l, _ := a.List(ctx, ListFilter{}); len(l) != 100 {
		t.Fatalf("got %d", len(l))
	}
}

func TestListFilter(t *testing.T) {
	s := open(t)
	s.Create(ctx, nm("p", "1"))
	s.Create(ctx, nm("", "2"))
	s.Create(ctx, nm("q", "3"))
	c, _ := s.Create(ctx, nm("p", "4"))
	if _, err := s.db.Exec(`UPDATE memories SET status='conflict', conflict_of='orig' WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	l, _ := s.List(ctx, ListFilter{Projects: []string{"p", ""}})
	if len(l) != 2 {
		t.Fatalf("got %d", len(l))
	}
	if l[0].Title != "2" {
		t.Fatalf("not newest first: %s", l[0].Title)
	}
	l, _ = s.List(ctx, ListFilter{Conflicts: true})
	if len(l) != 1 || l[0].ID != c.ID {
		t.Fatalf("conflicts: %+v", l)
	}
	if l, _ = s.List(ctx, ListFilter{ConflictOf: "orig"}); len(l) != 1 {
		t.Fatal("conflict_of filter")
	}
	if l, _ = s.List(ctx, ListFilter{Limit: 1}); len(l) != 1 {
		t.Fatal("limit")
	}
}

func TestUpdateIfVersion(t *testing.T) {
	s := open(t)
	c, _ := s.Create(ctx, nm("p", "t"))
	if _, err := s.Update(ctx, c.ID, Patch{Title: str("other"), IfVersion: c.Version + 1}); !errors.Is(err, ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
	if g, _ := s.Get(ctx, c.ID); g.Title != "t" {
		t.Fatalf("stale update written: %q", g.Title)
	}
	if ops, _ := s.PendingOps(ctx, 0); len(ops) != 1 {
		t.Fatalf("stale update logged: %d ops", len(ops))
	}
	if _, err := s.Update(ctx, c.ID, Patch{Title: str("ok"), IfVersion: c.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestSeqGapFreeAfterRollback(t *testing.T) {
	s := open(t)
	s.Create(ctx, nm("p", "1"))
	boom := errors.New("boom")
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.putTx(ctx, tx, memory.Memory{ID: "x", Title: "x", Body: "b", Applicability: "a", Kind: memory.KindGotcha}, "create"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	s.Create(ctx, nm("p", "2"))
	ops, _ := s.PendingOps(ctx, 0)
	if len(ops) != 2 || ops[1].Seq != 2 {
		t.Fatalf("ops %+v", ops)
	}
}

func TestUseRemote(t *testing.T) {
	s := open(t)
	s.Create(ctx, nm("p", "1"))
	s.MarkPushed(ctx, 1)
	pending := func() int {
		ops, _ := s.PendingOps(ctx, 0)
		return len(ops)
	}
	// First remote is only recorded: nothing to rewind.
	for _, url := range []string{"file:///a", "file:///a"} {
		if reset, err := s.UseRemote(ctx, url); err != nil || reset || pending() != 0 {
			t.Fatalf("%s: reset=%v err=%v pending=%d", url, reset, err, pending())
		}
	}
	if reset, err := s.UseRemote(ctx, "file:///b"); err != nil || !reset || pending() != 1 {
		t.Fatalf("switch: reset=%v err=%v pending=%d", reset, err, pending())
	}
}

func TestReidentify(t *testing.T) {
	a, b, _ := concurrentEdit(t)
	exchange(t, a, b)
	oneCopy(t, a, b)
	d, _ := a.Create(ctx, nm("p", "gone"))
	a.Delete(ctx, d.ID)
	ship(t, a, b)
	a.MarkPushed(ctx, 3)
	old := a.MachineID()
	if err := a.Reidentify(ctx); err != nil {
		t.Fatal(err)
	}
	if a.MachineID() == old || a.MachineID() == "" {
		t.Fatalf("id %q unchanged", a.MachineID())
	}
	var stored string
	a.db.QueryRow(`SELECT value FROM meta WHERE key='machine_id'`).Scan(&stored)
	if stored != a.MachineID() {
		t.Fatalf("stored id %q", stored)
	}
	ops, err := a.PendingOps(ctx, 0)
	if err != nil || len(ops) != len(rows(t, a)) {
		t.Fatalf("ops %d rows %d err %v", len(ops), len(rows(t, a)), err)
	}
	for i, o := range ops {
		if o.Seq != int64(i+1) {
			t.Fatalf("op %d has seq %d", i, o.Seq)
		}
	}
	cs := open(t)
	ship(t, a, cs)
	if !slices.Equal(rows(t, cs), rows(t, a)) {
		t.Fatalf("snapshot replay diverged:\n%v\n%v", rows(t, cs), rows(t, a))
	}
	if r := ship(t, a, b); r.Applied != 0 || r.Conflicts != 0 {
		t.Fatalf("peer changed by snapshot ops: %+v", r)
	}
}

func TestUseRemoteRepushesStats(t *testing.T) {
	s := open(t)
	s.UseRemote(ctx, "file:///a")
	if err := s.MarkStatsPushed(ctx, "1:2"); err != nil {
		t.Fatal(err)
	}
	s.UseRemote(ctx, "file:///b")
	if sig, err := s.StatsPushed(ctx); sig != "" || err != nil {
		t.Fatalf("stats_pushed = %q %v", sig, err)
	}
}
