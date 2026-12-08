package syncer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var ctx = context.Background()

func newMachine(t *testing.T, remoteDir string, id *age.X25519Identity) (*store.Store, *Syncer) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "muninn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	rem, err := remote.Open(ctx, "file://"+remoteDir, remote.S3Config{})
	if err != nil {
		t.Fatal(err)
	}
	return st, &Syncer{Store: st, Remote: rem, Identity: id, LockPath: filepath.Join(dir, "data", "sync.lock")}
}

func sync(t *testing.T, s *Syncer) Result {
	t.Helper()
	res, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func create(t *testing.T, st *store.Store, title string) memory.Memory {
	t.Helper()
	m, err := st.Create(ctx, store.NewMemory{Title: title, Body: "body", Applicability: "when", Kind: memory.KindGotcha,
		Source: memory.SourceHuman})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func edit(t *testing.T, st *store.Store, id, title string) {
	t.Helper()
	if _, err := st.Update(ctx, id, store.Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
}

// state renders every live row (conflict copies included) for cross-machine comparison.
func state(t *testing.T, st *store.Store) []string {
	t.Helper()
	var out []string
	for _, c := range []bool{false, true} {
		ms, err := st.List(ctx, store.ListFilter{Conflicts: c})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			out = append(out, fmt.Sprintf("%s %s %q v%d %s", m.ID, m.Status, m.Title, m.Version, m.UpdatedBy))
		}
	}
	slices.Sort(out)
	return out
}

func conflictCount(t *testing.T, st *store.Store) int {
	t.Helper()
	ms, err := st.List(ctx, store.ListFilter{Conflicts: true})
	if err != nil {
		t.Fatal(err)
	}
	return len(ms)
}

func applied(t *testing.T, st *store.Store, machine string) int64 {
	t.Helper()
	seq, err := st.AppliedSeq(ctx, machine)
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestTwoMachinesSync(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, "one")
	create(t, a, "two")
	create(t, a, "three")
	if r := sync(t, sa); r.Pushed != 3 {
		t.Fatalf("A result %+v", r)
	}
	if r := sync(t, sb); r.Pulled != 3 {
		t.Fatalf("B result %+v", r)
	}
	if got, _ := b.List(ctx, store.ListFilter{}); len(got) != 3 {
		t.Fatalf("B has %d memories", len(got))
	}
	edit(t, b, m.ID, "one edited")
	sync(t, sb)
	sync(t, sa)
	if got, err := a.Get(ctx, m.ID); err != nil || got.Title != "one edited" {
		t.Fatalf("A sees %q, %v", got.Title, err)
	}
	if !slices.Equal(state(t, a), state(t, b)) {
		t.Fatalf("diverged:\n%v\n%v", state(t, a), state(t, b))
	}
}

func TestThreeMachinesConflict(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, "orig")
	sync(t, sa)
	sync(t, sb)
	edit(t, a, m.ID, "from a")
	edit(t, b, m.ID, "from b")
	sync(t, sa)
	sync(t, sb)
	sync(t, sa)
	c, sc := newMachine(t, rd, id)
	sync(t, sc)
	for name, st := range map[string]*store.Store{"A": a, "B": b, "C": c} {
		if n := conflictCount(t, st); n != 1 {
			t.Errorf("%s has %d conflict copies", name, n)
		}
	}
	if !slices.Equal(state(t, a), state(t, b)) || !slices.Equal(state(t, a), state(t, c)) {
		t.Fatalf("diverged:\nA %v\nB %v\nC %v", state(t, a), state(t, b), state(t, c))
	}
}

func TestRepushIdempotent(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	create(t, a, "one")
	create(t, a, "two")
	sync(t, sa)
	sync(t, sb)
	create(t, a, "three")
	if err := a.MarkPushed(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if r := sync(t, sa); r.Pushed != 3 {
		t.Fatalf("repush result %+v", r)
	}
	keys, _ := sa.Remote.List(ctx, "ops/"+a.MachineID()+"/")
	if len(keys) != 2 {
		t.Fatalf("want overlapping segments 1-2 and 1-3, got %v", keys)
	}
	sync(t, sb)
	c, sc := newMachine(t, rd, id)
	sync(t, sc)
	for _, st := range []*store.Store{b, c} {
		if !slices.Equal(state(t, a), state(t, st)) || conflictCount(t, st) != 0 {
			t.Fatalf("diverged:\n%v\n%v", state(t, a), state(t, st))
		}
		if got := applied(t, st, a.MachineID()); got != 3 {
			t.Fatalf("applied %d", got)
		}
	}
}

// Segments 1-6 and 3-4 sort as (1,6),(3,4); applying 3-4 after 1-6 must not rewind applied_seq.
func TestOverlapDoesNotLowerApplied(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	mark := func(seq int64) {
		if err := a.MarkPushed(ctx, seq); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 4 {
		create(t, a, fmt.Sprint("m", i))
	}
	mark(2)
	sync(t, sa)
	create(t, a, "m4")
	create(t, a, "m5")
	mark(0)
	sync(t, sa)
	sync(t, sb)
	if got := applied(t, b, a.MachineID()); got != 6 {
		t.Fatalf("applied %d, want 6", got)
	}
}

func TestPullWrongKeyDoesNotAdvance(t *testing.T) {
	rd := t.TempDir()
	a, sa := newMachine(t, rd, newIdentity(t))
	b, sb := newMachine(t, rd, newIdentity(t))
	create(t, a, "one")
	create(t, b, "mine")
	sync(t, sa)
	_, err := sb.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), a.MachineID()) {
		t.Fatalf("want error naming %s, got %v", a.MachineID(), err)
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d", got)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 0 {
		t.Fatalf("B did not push: %d pending", len(pending))
	}
	if keys, _ := sb.Remote.List(ctx, "ops/"+b.MachineID()+"/"); len(keys) != 1 {
		t.Fatalf("B segments %v", keys)
	}
}

func TestPullCorruptSegmentRetries(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	sa.Batch = 2
	for i := range 5 {
		create(t, a, fmt.Sprint("m", i))
	}
	sync(t, sa)
	first := filepath.Join(rd, filepath.FromSlash(SegmentKey(a.MachineID(), 1, 2)))
	orig, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Sync(ctx); err == nil || !strings.Contains(err.Error(), a.MachineID()) {
		t.Fatalf("want error naming %s, got %v", a.MachineID(), err)
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d after corrupt segment", got)
	}
	if err := os.WriteFile(first, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := sync(t, sb); r.Pulled != 5 {
		t.Fatalf("result %+v", r)
	}
	if got := applied(t, b, a.MachineID()); got != 5 {
		t.Fatalf("applied %d", got)
	}
}

func TestPullWaitsForMissingSegment(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	sa.Batch = 2
	for i := range 4 {
		create(t, a, fmt.Sprint("m", i))
	}
	create(t, b, "mine")
	sync(t, sa)
	first := filepath.Join(rd, filepath.FromSlash(SegmentKey(a.MachineID(), 1, 2)))
	hidden := filepath.Join(t.TempDir(), "seg")
	if err := os.Rename(first, hidden); err != nil {
		t.Fatal(err)
	}
	_, err := sb.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), a.MachineID()) || !strings.Contains(err.Error(), "ops 1-2") {
		t.Fatalf("want missing-ops error for %s, got %v", a.MachineID(), err)
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d with segment 1-2 missing", got)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 0 {
		t.Fatalf("B did not push: %d pending", len(pending))
	}
	if err := os.Rename(hidden, first); err != nil {
		t.Fatal(err)
	}
	if r := sync(t, sb); r.Pulled != 4 {
		t.Fatalf("result %+v", r)
	}
	if got := applied(t, b, a.MachineID()); got != 4 {
		t.Fatalf("applied %d", got)
	}
}

func TestSyncSkippedWhenLocked(t *testing.T) {
	_, s := newMachine(t, t.TempDir(), newIdentity(t))
	if err := os.MkdirAll(filepath.Dir(s.LockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.LockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Sync(ctx); err != nil || !r.Skipped {
		t.Fatalf("result %+v %v", r, err)
	}
}

func TestNoKey(t *testing.T) {
	// nil Store and Remote prove the remote is never touched.
	if _, err := (&Syncer{}).Sync(ctx); !errors.Is(err, ErrNoKey) {
		t.Fatalf("got %v", err)
	}
}
