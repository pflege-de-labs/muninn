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
	"github.com/pflege-de-labs/muninn/internal/remote/remotetest"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var ctx = context.Background()

func newMachine(t *testing.T, remoteDir string, id *age.X25519Identity) (*store.Store, *Syncer) {
	t.Helper()
	return machineAt(t, filepath.Join(t.TempDir(), "muninn.db"), remoteDir, id)
}

func machineAt(t *testing.T, dbPath, remoteDir string, id *age.X25519Identity) (*store.Store, *Syncer) {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Syncer{Store: st, Identity: id, LockPath: filepath.Join(filepath.Dir(dbPath), "data", "sync.lock")}
	useRemote(t, s, remoteDir)
	return st, s
}

func useRemote(t *testing.T, s *Syncer, remoteDir string) {
	t.Helper()
	var err error
	s.URL = "file://" + remoteDir
	if s.Remote, err = remote.Open(ctx, s.URL, remote.S3Config{}); err != nil {
		t.Fatal(err)
	}
}

func titles(t *testing.T, st *store.Store) []string {
	t.Helper()
	ms, err := st.List(ctx, store.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range ms {
		out = append(out, m.Title)
	}
	slices.Sort(out)
	return out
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

func TestWrongKeyRefused(t *testing.T) {
	rd, idA := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, idA)
	b, sb := newMachine(t, rd, newIdentity(t))
	create(t, a, "one")
	create(t, b, "mine")
	sync(t, sa)
	if got, _ := sa.Remote.Get(ctx, "recipient"); strings.TrimSpace(string(got)) != idA.Recipient().String() {
		t.Fatalf("first sync did not claim the remote: %q", got)
	}
	_, err := sb.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "age.key does not match this remote") || !strings.Contains(err.Error(), idA.Recipient().String()) {
		t.Fatalf("want key mismatch error, got %v", err)
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d", got)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 1 {
		t.Fatalf("B pushed or marked pushed: %d pending", len(pending))
	}
	if keys, _ := sb.Remote.List(ctx, "ops/"+b.MachineID()+"/"); len(keys) != 0 {
		t.Fatalf("B segments %v", keys)
	}
	sb.Identity = idA
	sync(t, sb)
	sync(t, sa)
	if want := []string{"mine", "one"}; !slices.Equal(titles(t, a), want) || !slices.Equal(state(t, a), state(t, b)) {
		t.Fatalf("not converged:\n%v\n%v", state(t, a), state(t, b))
	}
}

// Without the recipient object (e.g. not yet folder-synced) a wrong key must not claim the remote, pull or push.
func TestPullWrongKeyDoesNotAdvance(t *testing.T) {
	rd, idA := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, idA)
	b, sb := newMachine(t, rd, newIdentity(t))
	create(t, a, "one")
	create(t, b, "mine")
	sync(t, sa)
	recipient := filepath.Join(rd, "recipient")
	if err := os.Remove(recipient); err != nil {
		t.Fatal(err)
	}
	_, err := sb.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "different age.key") || !strings.Contains(err.Error(), a.MachineID()) {
		t.Fatalf("want wrong-key refusal naming %s, got %v", a.MachineID(), err)
	}
	if _, err := os.Stat(recipient); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("B claimed the remote: %v", err)
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d", got)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 1 {
		t.Fatalf("B pushed or marked pushed: %d pending", len(pending))
	}
	if keys, _ := sb.Remote.List(ctx, "ops/"+b.MachineID()+"/"); len(keys) != 0 {
		t.Fatalf("B segments %v", keys)
	}
	create(t, a, "two")
	if r := sync(t, sa); r.Pushed != 1 {
		t.Fatalf("A result %+v", r)
	}
	if got, _ := os.ReadFile(recipient); strings.TrimSpace(string(got)) != idA.Recipient().String() {
		t.Fatalf("A did not re-claim the remote: %q", got)
	}
	sb.Identity = idA
	if r := sync(t, sb); r.Pushed != 1 || r.Pulled != 2 {
		t.Fatalf("B result %+v", r)
	}
	sync(t, sa)
	if !slices.Equal(state(t, a), state(t, b)) {
		t.Fatalf("not converged:\n%v\n%v", state(t, a), state(t, b))
	}
}

// If a wrong key ever claimed the remote, a segment it cannot decrypt still stops its push.
func TestUndecryptableSegmentSkipsPush(t *testing.T) {
	rd, idB := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, newIdentity(t))
	b, sb := newMachine(t, rd, idB)
	create(t, a, "one")
	create(t, b, "mine")
	sync(t, sa)
	if err := os.WriteFile(filepath.Join(rd, "recipient"), []byte(idB.Recipient().String()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Sync(ctx); err == nil || !strings.Contains(err.Error(), a.MachineID()) {
		t.Fatalf("want error naming %s, got %v", a.MachineID(), err)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 1 {
		t.Fatalf("B pushed or marked pushed: %d pending", len(pending))
	}
	if keys, _ := sb.Remote.List(ctx, "ops/"+b.MachineID()+"/"); len(keys) != 0 {
		t.Fatalf("B segments %v", keys)
	}
}

// putForeign stores a segment under machine encrypted to id.
func putForeign(t *testing.T, s *Syncer, machine string, id *age.X25519Identity) {
	t.Helper()
	o, _ := newMachine(t, t.TempDir(), id)
	create(t, o, "foreign")
	ops, _ := o.PendingOps(ctx, 0)
	data, err := encodeSegment(ops, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Remote.Put(ctx, SegmentKey(machine, 1, 1), data); err != nil {
		t.Fatal(err)
	}
}

// A wrong-key machine whose own old segment it can read must still not claim beside segments it cannot.
func TestWrongKeyWithOwnSegmentRefused(t *testing.T) {
	rd, idA, idB := t.TempDir(), newIdentity(t), newIdentity(t)
	a, sa := newMachine(t, rd, idA)
	b, sb := newMachine(t, rd, idB)
	create(t, a, "one")
	sync(t, sa)
	putForeign(t, sb, b.MachineID(), idB)
	recipient := filepath.Join(rd, "recipient")
	if err := os.Remove(recipient); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Sync(ctx); err == nil || !strings.Contains(err.Error(), "different age.key") || !strings.Contains(err.Error(), a.MachineID()) {
		t.Fatalf("want wrong-key refusal naming %s, got %v", a.MachineID(), err)
	}
	if _, err := os.Stat(recipient); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("B claimed the remote: %v", err)
	}
	// A cannot tell B's leftover from a legitimate peer either; recovery removes that folder.
	if _, err := sa.Sync(ctx); err == nil || !strings.Contains(err.Error(), "ops/"+b.MachineID()+"/") {
		t.Fatalf("want A refused naming B's folder, got %v", err)
	}
}

// Recovery from a wrong-key claim: the refusal names the foreign folder; once it is removed, a correct machine re-claims.
func TestClaimRefusedUntilForeignSegmentsRemoved(t *testing.T) {
	rd, idA := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, idA)
	create(t, a, "one")
	sync(t, sa)
	putForeign(t, sa, "00000000-foreign", newIdentity(t))
	recipient := filepath.Join(rd, "recipient")
	if err := os.Remove(recipient); err != nil {
		t.Fatal(err)
	}
	create(t, a, "two")
	if _, err := sa.Sync(ctx); err == nil || !strings.Contains(err.Error(), "ops/00000000-foreign/") {
		t.Fatalf("want refusal naming the foreign folder, got %v", err)
	}
	if _, err := os.Stat(recipient); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claimed beside foreign segments: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(rd, "ops", "00000000-foreign")); err != nil {
		t.Fatal(err)
	}
	if r := sync(t, sa); r.Pushed != 1 {
		t.Fatalf("A result %+v", r)
	}
	if got, _ := os.ReadFile(recipient); strings.TrimSpace(string(got)) != idA.Recipient().String() {
		t.Fatalf("A did not re-claim: %q", got)
	}
}

// An unreadable own segment blocks the push; the error must say how to recover.
func TestUnreadableOwnSegmentHint(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	create(t, a, "one")
	sync(t, sa)
	seg := filepath.Join(rd, filepath.FromSlash(SegmentKey(a.MachineID(), 1, 1)))
	if err := os.WriteFile(seg, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkPushed(ctx, 0); err != nil {
		t.Fatal(err)
	}
	_, err := sa.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "copy the correct age.key") || !strings.Contains(err.Error(), "muninn reidentify") {
		t.Fatalf("want recovery hint, got %v", err)
	}
}

func TestCopiedDatabaseRefusedThenReidentified(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	pathA := filepath.Join(t.TempDir(), "muninn.db")
	a, sa := machineAt(t, pathA, rd, id)
	create(t, a, "base")
	sync(t, sa)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	pathB := filepath.Join(t.TempDir(), "muninn.db")
	data, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a, sa = machineAt(t, pathA, rd, id)
	b, sb := machineAt(t, pathB, rd, id)
	if a.MachineID() != b.MachineID() {
		t.Fatal("copy should share the machine id")
	}
	create(t, a, "from a")
	create(t, b, "from b")
	sync(t, sa)
	_, err = sb.Sync(ctx)
	want := "machine id " + b.MachineID() + " already used by other history (database copied or restored); run `muninn reidentify`"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want %q, got %v", want, err)
	}
	if pending, _ := b.PendingOps(ctx, 0); len(pending) != 1 {
		t.Fatalf("refused push marked pushed: %d pending", len(pending))
	}
	if err := b.Reidentify(ctx); err != nil {
		t.Fatal(err)
	}
	sync(t, sb)
	sync(t, sa)
	c, sc := newMachine(t, rd, id)
	sync(t, sc)
	all := []string{"base", "from a", "from b"}
	for name, st := range map[string]*store.Store{"A": a, "B": b, "C": c} {
		if got := titles(t, st); !slices.Equal(got, all) {
			t.Errorf("%s has %v", name, got)
		}
		if n := conflictCount(t, st); n != 0 {
			t.Errorf("%s has %d conflicts", name, n)
		}
	}
}

// Switching remotes re-pushes the whole log to the new one; switching back re-pushes identical ops without refusal.
func TestSwitchRemote(t *testing.T) {
	rd1, rd2, id := t.TempDir(), t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd1, id)
	create(t, a, "one")
	create(t, a, "two")
	sync(t, sa)
	useRemote(t, sa, rd2)
	if r := sync(t, sa); r.Pushed != 2 {
		t.Fatalf("new remote got %+v", r)
	}
	b, sb := newMachine(t, rd2, id)
	sync(t, sb)
	if got := titles(t, b); len(got) != 2 {
		t.Fatalf("B on new remote has %v", got)
	}
	create(t, a, "three")
	useRemote(t, sa, rd1)
	if r := sync(t, sa); r.Pushed != 3 {
		t.Fatalf("back on old remote got %+v", r)
	}
	c, sc := newMachine(t, rd1, id)
	sync(t, sc)
	if got := applied(t, c, a.MachineID()); got != 3 {
		t.Fatalf("applied %d", got)
	}
}

func TestPullRejectsSeqGap(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, _ := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	create(t, a, "one")
	create(t, a, "two")
	create(t, a, "three")
	ops, _ := a.PendingOps(ctx, 0)
	data, err := encodeSegment([]store.Op{ops[0], ops[2]}, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Remote.Put(ctx, SegmentKey(a.MachineID(), 1, 3), data); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Sync(ctx); err == nil {
		t.Fatal("want error for segment with a seq gap")
	}
	if got := applied(t, b, a.MachineID()); got != 0 {
		t.Fatalf("applied %d", got)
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

// A process that opened the store before `muninn reidentify` must not push under the old id.
func TestStaleMachineIDRefused(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	path := filepath.Join(t.TempDir(), "muninn.db")
	a, sa := machineAt(t, path, rd, id)
	create(t, a, "one")
	sync(t, sa)
	create(t, a, "two")
	other, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Reidentify(ctx); err != nil {
		t.Fatal(err)
	}
	before, _ := sa.Remote.List(ctx, "ops/")
	if _, err := sa.Sync(ctx); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Fatalf("want restart error, got %v", err)
	}
	if after, _ := sa.Remote.List(ctx, "ops/"); !slices.Equal(before, after) {
		t.Fatalf("stale process pushed: %v", after)
	}
	if pending, _ := a.PendingOps(ctx, 0); len(pending) != 2 {
		t.Fatalf("pending %d, want the 2 snapshot ops", len(pending))
	}
}

func TestTwoMachinesSyncOverS3(t *testing.T) {
	endpoint := remotetest.FakeS3(t, "b")
	id := newIdentity(t)
	a, sa := newMachine(t, t.TempDir(), id)
	b, sb := newMachine(t, t.TempDir(), id)
	for _, s := range []*Syncer{sa, sb} {
		s.URL = "s3://b/mem"
		var err error
		if s.Remote, err = remote.Open(ctx, s.URL, remote.S3Config{Region: "us-east-1", Endpoint: endpoint, PathStyle: true}); err != nil {
			t.Fatal(err)
		}
	}
	create(t, a, "one")
	create(t, a, "two")
	if r := sync(t, sa); r.Pushed != 2 {
		t.Fatalf("A result %+v", r)
	}
	if r := sync(t, sb); r.Pulled != 2 {
		t.Fatalf("B result %+v", r)
	}
	if !slices.Equal(state(t, a), state(t, b)) {
		t.Fatalf("diverged:\n%v\n%v", state(t, a), state(t, b))
	}
}
