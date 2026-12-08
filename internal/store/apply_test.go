package store

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

// ship delivers every op of from that to has not applied yet; optional n caps the batch size.
func ship(t *testing.T, from, to *Store, n ...int) ApplyResult {
	t.Helper()
	applied, err := to.AppliedSeq(ctx, from.MachineID())
	if err != nil {
		t.Fatal(err)
	}
	all, err := from.PendingOps(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ops []Op
	for _, o := range all {
		if o.Seq > applied {
			ops = append(ops, o)
		}
	}
	if len(n) > 0 && len(ops) > n[0] {
		ops = ops[:n[0]]
	}
	if len(ops) == 0 {
		return ApplyResult{}
	}
	res, err := to.ApplyRemote(ctx, from.MachineID(), ops[len(ops)-1].Seq, ops)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func exchange(t *testing.T, a, b *Store) (ApplyResult, ApplyResult) {
	t.Helper()
	return ship(t, a, b), ship(t, b, a)
}

// clockAt pins s's wall clock so cross-store version order is deterministic.
func clockAt(s *Store, base time.Time) {
	n := base
	s.now = func() time.Time { n = n.Add(time.Microsecond); return n }
}

func pair(t *testing.T) (*Store, *Store) {
	a, b := open(t), open(t)
	t0 := time.Now()
	clockAt(a, t0)
	clockAt(b, t0)
	return a, b
}

func conflicts(t *testing.T, s *Store) []memory.Memory {
	t.Helper()
	c, err := s.List(ctx, ListFilter{Conflicts: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// rows renders every row incl. tombstones and copies as comparable strings.
func rows(t *testing.T, s *Store) []string {
	t.Helper()
	r, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM memories ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out []string
	for r.Next() {
		m, err := scan(r)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s v=%d by=%s del=%v st=%s of=%s title=%s", m.ID, m.Version, m.UpdatedBy, m.Deleted, m.Status, m.ConflictOf, m.Title))
	}
	return out
}

func copyRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE status='conflict'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// bootstrap checks that a fresh store fed all of a's and b's history, in either order, matches a with no open conflicts.
func bootstrap(t *testing.T, a, b *Store) {
	t.Helper()
	for _, order := range [][2]*Store{{a, b}, {b, a}} {
		cs := open(t)
		ship(t, order[0], cs)
		ship(t, order[1], cs)
		if n := len(conflicts(t, cs)); n != 0 {
			t.Fatalf("fresh store has %d conflicts", n)
		}
		if !slices.Equal(rows(t, cs), rows(t, a)) {
			t.Fatalf("diverged:\n%v\n%v", rows(t, cs), rows(t, a))
		}
	}
}

func str(s string) *string { return &s }

func TestApplyNewerWins(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t1"))
	ship(t, a, b)
	if _, err := a.Update(ctx, m.ID, Patch{Title: str("t2")}); err != nil {
		t.Fatal(err)
	}
	res := ship(t, a, b)
	if res.Applied != 1 || res.Conflicts != 0 {
		t.Fatalf("result %+v", res)
	}
	if g, _ := b.Get(ctx, m.ID); g.Title != "t2" {
		t.Fatalf("got %q", g.Title)
	}
	if ops, _ := b.PendingOps(ctx, 0); len(ops) != 0 {
		t.Fatalf("remote ops logged: %d", len(ops))
	}
	if seq, _ := b.AppliedSeq(ctx, a.MachineID()); seq != 2 {
		t.Fatalf("applied_seq %d", seq)
	}
}

func TestApplyStaleNoConflict(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "t1"))
	a.Update(ctx, m.ID, Patch{Title: str("a")})
	ship(t, a, b)
	b.Update(ctx, m.ID, Patch{Title: str("b")})
	res := ship(t, b, a)
	if res.Conflicts != 0 || len(conflicts(t, a)) != 0 {
		t.Fatalf("unexpected conflict %+v", res)
	}
	if g, _ := a.Get(ctx, m.ID); g.Title != "b" {
		t.Fatalf("got %q", g.Title)
	}
	// a's older ops re-delivered to b are stale, not concurrent.
	ops, _ := a.PendingOps(ctx, 0)
	if res, err := b.ApplyRemote(ctx, a.MachineID(), ops[len(ops)-1].Seq, ops); err != nil || res != (ApplyResult{}) {
		t.Fatalf("result %+v %v", res, err)
	}
}

func concurrentEdit(t *testing.T) (a, b *Store, id string) {
	a, b = pair(t)
	m, _ := a.Create(ctx, nm("p", "orig"))
	ship(t, a, b)
	if _, err := a.Update(ctx, m.ID, Patch{Title: str("from a")}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Update(ctx, m.ID, Patch{Title: str("from b")}); err != nil {
		t.Fatal(err)
	}
	return a, b, m.ID
}

func oneCopy(t *testing.T, a, b *Store) memory.Memory {
	t.Helper()
	ca, cb := conflicts(t, a), conflicts(t, b)
	if len(ca) != 1 || len(cb) != 1 {
		t.Fatalf("want 1 copy each, got %d/%d", len(ca), len(cb))
	}
	if ca[0].ID != cb[0].ID || ca[0].Version != cb[0].Version || ca[0].UpdatedBy != cb[0].UpdatedBy {
		t.Fatalf("copies differ: %+v vs %+v", ca[0], cb[0])
	}
	return ca[0]
}

func TestApplyConcurrentMakesOneCopy(t *testing.T) {
	a, b, id := concurrentEdit(t)
	ra, rb := exchange(t, a, b)
	if ra.Conflicts+rb.Conflicts != 2 {
		t.Fatalf("results %+v %+v", ra, rb)
	}
	c := oneCopy(t, a, b)
	ga, _ := a.Get(ctx, id)
	gb, _ := b.Get(ctx, id)
	if ga.Title != gb.Title || ga.Version != gb.Version {
		t.Fatalf("winners differ: %q vs %q", ga.Title, gb.Title)
	}
	loser := map[string]string{"from a": "from b", "from b": "from a"}[ga.Title]
	if c.Title != loser || c.ConflictOf != id || c.Status != memory.StatusConflict {
		t.Fatalf("bad copy %+v (winner %q)", c, ga.Title)
	}
	if c.ID != ConflictCopyID(id, c.Version, c.UpdatedBy) {
		t.Fatalf("copy id %s not deterministic", c.ID)
	}
	if !slices.Equal(rows(t, a), rows(t, b)) {
		t.Fatalf("diverged:\n%v\n%v", rows(t, a), rows(t, b))
	}
}

func TestConflictCopyStable(t *testing.T) {
	a, b, _ := concurrentEdit(t)
	exchange(t, a, b)
	for i := range 3 {
		ra, rb := exchange(t, a, b)
		if ra.Conflicts != 0 || rb.Conflicts != 0 {
			t.Fatalf("round %d: %+v %+v", i, ra, rb)
		}
		oneCopy(t, a, b)
	}
}

func TestResolvedConflictNoResurrection(t *testing.T) {
	a, b, id := concurrentEdit(t)
	exchange(t, a, b)
	c := oneCopy(t, a, b)
	r, err := a.Resolve(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != c.Title || r.ID != id || r.Status != memory.StatusApproved {
		t.Fatalf("bad resolve %+v", r)
	}
	exchange(t, a, b)
	if n := len(conflicts(t, b)); n != 0 {
		t.Fatalf("b still has %d conflicts", n)
	}
	if g, _ := b.Get(ctx, id); g.Title != c.Title {
		t.Fatalf("b title %q, want %q", g.Title, c.Title)
	}
	bootstrap(t, a, b)
}

// Removing the copy without touching the original leaves the concurrent pair re-detectable from history.
func TestRemovedCopyNoResurrection(t *testing.T) {
	a, b, _ := concurrentEdit(t)
	exchange(t, a, b)
	c := oneCopy(t, a, b)
	if err := a.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	if n := len(conflicts(t, b)); n != 0 {
		t.Fatalf("b still has %d conflicts", n)
	}
	bootstrap(t, a, b)
}

func TestNoCopyOfCopy(t *testing.T) {
	a, b, _ := concurrentEdit(t)
	exchange(t, a, b)
	c := oneCopy(t, a, b)
	if _, err := a.Update(ctx, c.ID, Patch{Title: str("copy a")}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Update(ctx, c.ID, Patch{Title: str("copy b")}); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	oneCopy(t, a, b)
	if copyRows(t, a) != 1 || !slices.Equal(rows(t, a), rows(t, b)) {
		t.Fatalf("copy of copy:\n%v\n%v", rows(t, a), rows(t, b))
	}
}

func TestDeleteBeatsConcurrentEdit(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "orig"))
	ship(t, a, b)
	b.Update(ctx, m.ID, Patch{Title: str("edit b")})
	clockAt(a, time.Now().Add(time.Hour))
	if err := a.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	for _, s := range []*Store{a, b} {
		if _, err := s.Get(ctx, m.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("original alive: %v", err)
		}
	}
	c := oneCopy(t, a, b)
	if c.Title != "edit b" {
		t.Fatalf("copy %+v", c)
	}
	r, err := b.Resolve(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	for _, s := range []*Store{a, b} {
		g, err := s.Get(ctx, m.ID)
		if err != nil || g.Title != "edit b" || g.Version != r.Version {
			t.Fatalf("not restored: %+v %v", g, err)
		}
		if n := len(conflicts(t, s)); n != 0 {
			t.Fatalf("%d conflicts left", n)
		}
	}
}

func TestEditBeatsDeleteNoCopy(t *testing.T) {
	a, b := pair(t)
	m, _ := a.Create(ctx, nm("p", "orig"))
	ship(t, a, b)
	if err := a.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	clockAt(b, time.Now().Add(time.Hour))
	if _, err := b.Update(ctx, m.ID, Patch{Title: str("edit b")}); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	for _, s := range []*Store{a, b} {
		if g, err := s.Get(ctx, m.ID); err != nil || g.Title != "edit b" {
			t.Fatalf("want edit alive: %+v %v", g, err)
		}
		if n := copyRows(t, s); n != 0 {
			t.Fatalf("%d copies", n)
		}
	}
}

func TestApplyIdempotent(t *testing.T) {
	a, b, _ := concurrentEdit(t)
	ops, _ := a.PendingOps(ctx, 0)
	last := ops[len(ops)-1].Seq
	if _, err := b.ApplyRemote(ctx, a.MachineID(), last, ops); err != nil {
		t.Fatal(err)
	}
	before := rows(t, b)
	opsB, _ := b.PendingOps(ctx, 0)
	res, err := b.ApplyRemote(ctx, a.MachineID(), last, ops)
	if err != nil {
		t.Fatal(err)
	}
	opsB2, _ := b.PendingOps(ctx, 0)
	if res != (ApplyResult{}) || !slices.Equal(before, rows(t, b)) || len(opsB) != len(opsB2) {
		t.Fatalf("not idempotent: %+v", res)
	}
}

func TestApplyAdvancesClock(t *testing.T) {
	a, b := pair(t)
	clockAt(a, time.Now().Add(24*time.Hour))
	m, _ := a.Create(ctx, nm("p", "t"))
	ship(t, a, b)
	u, err := b.Update(ctx, m.ID, Patch{Title: str("b")})
	if err != nil {
		t.Fatal(err)
	}
	if u.Version <= m.Version {
		t.Fatalf("local version %d not after remote %d", u.Version, m.Version)
	}
	n, _ := b.Create(ctx, nm("p", "x"))
	if n.Version <= u.Version {
		t.Fatal("clock went back")
	}
}

func TestApplyRejectsInvalid(t *testing.T) {
	a, b := pair(t)
	a.Create(ctx, nm("p", "t"))
	ops, _ := a.PendingOps(ctx, 0)
	ops[0].Memory.Title = ""
	if _, err := b.ApplyRemote(ctx, a.MachineID(), 1, ops); err == nil {
		t.Fatal("want error")
	}
	if seq, _ := b.AppliedSeq(ctx, a.MachineID()); seq != 0 {
		t.Fatalf("applied_seq advanced to %d", seq)
	}
}

func TestResolveRejectsNonConflict(t *testing.T) {
	a := open(t)
	m, _ := a.Create(ctx, nm("p", "t"))
	if _, err := a.Resolve(ctx, m.ID); err == nil {
		t.Fatal("want error")
	}
}

func TestConvergenceRandomOrder(t *testing.T) {
	for seed := range uint64(20) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { convergence(t, seed) })
	}
}

func convergence(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 42))
	stores := []*Store{open(t), open(t), open(t)}
	t0 := time.Now()
	for _, s := range stores {
		// Random skew makes version order independent of action order.
		clockAt(s, t0.Add(time.Duration(rng.IntN(1000))*time.Microsecond))
	}
	var ids []string
	for i := range 5 {
		m, err := stores[0].Create(ctx, nm("p", fmt.Sprint("m", i)))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	ship(t, stores[0], stores[1])
	ship(t, stores[0], stores[2])

	others := func(i int) []int {
		var o []int
		for j := range stores {
			if j != i {
				o = append(o, j)
			}
		}
		return o
	}
	for step := range 60 {
		i := rng.IntN(len(stores))
		s := stores[i]
		switch r := rng.IntN(10); {
		case r < 4:
			_, err := s.Update(ctx, ids[rng.IntN(len(ids))], Patch{Title: str(fmt.Sprint("s", i, "-", step))})
			if err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
		case r < 5:
			if err := s.Delete(ctx, ids[rng.IntN(len(ids))]); err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
		case r < 6:
			if c := conflicts(t, s); len(c) > 0 {
				if _, err := s.Resolve(ctx, c[rng.IntN(len(c))].ID); err != nil {
					t.Fatal(err)
				}
			}
		default:
			// Partial delivery from one source, in that source's seq order.
			o := others(i)
			ship(t, stores[o[rng.IntN(len(o))]], s, 1+rng.IntN(4))
		}
	}
	for round := 0; ; round++ {
		if round == 10 {
			t.Fatalf("seed %d: no quiescence after 10 rounds", seed)
		}
		progress := false
		for i := range stores {
			o := others(i)
			rng.Shuffle(len(o), func(x, y int) { o[x], o[y] = o[y], o[x] })
			for _, j := range o {
				before, _ := stores[i].AppliedSeq(ctx, stores[j].MachineID())
				ship(t, stores[j], stores[i])
				after, _ := stores[i].AppliedSeq(ctx, stores[j].MachineID())
				progress = progress || after != before
			}
		}
		if !progress {
			break
		}
	}
	want := rows(t, stores[0])
	for _, s := range stores[1:] {
		if got := rows(t, s); !slices.Equal(want, got) {
			t.Fatalf("seed %d diverged:\n%s\n---\n%s", seed, strings.Join(want, "\n"), strings.Join(got, "\n"))
		}
	}
}
