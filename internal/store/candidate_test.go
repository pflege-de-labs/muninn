package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

func two(t *testing.T, s *Store, p string) (memory.Memory, memory.Memory) {
	t.Helper()
	a, err := s.Create(ctx, nm(p, "a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create(ctx, nm(p, "b"))
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestMigrateV2(t *testing.T) {
	path := t.TempDir() + "/m.db"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if v := metaVal(t, s, "schema_version"); v != "3" {
		t.Fatalf("schema_version = %s", v)
	}
	// Downgrade to a Plan A database, then reopen.
	for _, q := range []string{`ALTER TABLE memories DROP COLUMN replaces`, `ALTER TABLE memories DROP COLUMN replaced_versions`, `DROP TABLE sessions`, `DROP TABLE drafts`, `UPDATE meta SET value='1' WHERE key='schema_version'`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := metaVal(t, s, "schema_version"); v != "3" {
		t.Fatalf("schema_version = %s", v)
	}
	if _, err := s.List(ctx, ListFilter{}); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateLifecycle(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, err := s.CreateCandidate(ctx, nm("p", "merged"), []string{b.ID, a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != memory.StatusCandidate || c.Source != memory.SourceDistilled || !slices.Equal(c.Replaces, []string{a.ID, b.ID}) {
		t.Fatalf("%+v", c)
	}
	l, _ := s.List(ctx, ListFilter{Status: memory.StatusCandidate})
	if len(l) != 1 || l[0].ID != c.ID {
		t.Fatalf("list = %+v", l)
	}
	if r, _ := s.Search(ctx, SearchQuery{Text: "merged"}); len(r) != 0 {
		t.Fatalf("search found candidate")
	}
	if p, _ := s.PendingReplaced(ctx); !p[a.ID] || !p[b.ID] || len(p) != 2 {
		t.Fatalf("pending = %v", p)
	}
}

func TestCandidateRefusesMixedProjects(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	g, _ := s.Create(ctx, nm("", "g"))
	o, _ := s.Create(ctx, nm("q", "o"))
	arch, _ := s.Create(ctx, nm("p", "arch"))
	if _, err := s.Archive(ctx, arch.ID, "x"); err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][]string{
		"global": {a.ID, g.ID}, "other project": {a.ID, o.ID}, "one": {a.ID},
		"dup": {a.ID, a.ID}, "archived": {a.ID, arch.ID}, "unknown": {a.ID, b.ID + "x"},
	} {
		if _, err := s.CreateCandidate(ctx, nm("p", "m"), ids); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestApproveArchivesReplaced(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	// Keep only blocks automatic archiving.
	if _, err := s.Archive(ctx, b.ID, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	got, err := s.Approve(ctx, c.ID)
	if err != nil || got.Status != memory.StatusApproved {
		t.Fatalf("%+v %v", got, err)
	}
	for _, id := range []string{a.ID, b.ID} {
		r, _ := s.Get(ctx, id)
		if r.Status != memory.StatusArchived || r.ArchiveReason != "merged into "+c.ID {
			t.Fatalf("%+v", r)
		}
	}
	if _, err := s.Approve(ctx, c.ID); err == nil {
		t.Fatal("second approve must fail")
	}
}

func TestApproveRefusesChanged(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	x := "new"
	if _, err := s.Update(ctx, a.ID, Patch{Body: &x}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(ctx, c.ID); err == nil || !strings.Contains(err.Error(), "reject") {
		t.Fatalf("err = %v", err)
	}
	for id, st := range map[string]memory.Status{a.ID: memory.StatusApproved, b.ID: memory.StatusApproved, c.ID: memory.StatusCandidate} {
		if r, _ := s.Get(ctx, id); r.Status != st {
			t.Fatalf("%s is %s", id, r.Status)
		}
	}
}

func TestRejectAndSets(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{b.ID, a.ID})
	if err := s.Reject(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Get(ctx, c.ID); r.Status != memory.StatusRejected {
		t.Fatal(r.Status)
	}
	sets, _ := s.RejectedSets(ctx)
	want := []string{a.ID, b.ID}
	if len(sets) != 1 || !slices.Equal(sets[0], want) {
		t.Fatalf("sets = %v", sets)
	}
	if p, _ := s.PendingReplaced(ctx); len(p) != 0 {
		t.Fatalf("pending = %v", p)
	}
	if err := s.Reject(ctx, c.ID); err == nil {
		t.Fatal("reject twice must fail")
	}
}

func TestPurgeRefusesDerived(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	if _, _, err := s.PurgeTargets(ctx, []string{a.ID}); err == nil || !strings.Contains(err.Error(), a.ID+" is named by "+c.ID+": purge "+c.ID+" too") {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := s.PurgeTargets(ctx, []string{a.ID, c.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestReplacesSyncs(t *testing.T) {
	a, b := pair(t)
	x, y := two(t, a, "p")
	c, _ := a.CreateCandidate(ctx, nm("p", "m"), []string{x.ID, y.ID})
	ship(t, a, b)
	got, err := b.Get(ctx, c.ID)
	if err != nil || !slices.Equal(got.Replaces, c.Replaces) {
		t.Fatalf("%+v %v", got, err)
	}
	if !sameContent(c, got) || sameContent(c, memory.Memory{Title: c.Title, Body: c.Body, Applicability: c.Applicability, Kind: c.Kind, Tags: c.Tags, Status: c.Status}) {
		t.Fatal("sameContent must compare Replaces")
	}
}

// remoteWins applies a newer remote snapshot of m so the local row becomes a conflict copy.
func remoteWins(t *testing.T, s *Store, m memory.Memory) memory.Memory {
	t.Helper()
	m.Version, m.UpdatedBy, m.BaseVersion, m.Title = m.Version+1, "other", 0, "remote edit"
	if _, err := s.ApplyRemote(ctx, "other", 1, []Op{{Seq: 1, Memory: m}}); err != nil {
		t.Fatal(err)
	}
	cs := conflicts(t, s)
	if len(cs) != 1 || cs[0].ConflictOf != m.ID {
		t.Fatalf("copies = %+v", cs)
	}
	return cs[0]
}

func TestPurgeSynopsisWithConflictCopy(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	cp := remoteWins(t, s, c)
	rows, _, err := s.PurgeTargets(ctx, []string{a.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rows, func(m memory.Memory) bool { return m.ID == cp.ID }) {
		t.Fatalf("copy %s not a target: %+v", cp.ID, rows)
	}
}

func TestApproveRefusesPeerEditAppliedLater(t *testing.T) {
	a, b := pair(t)
	x, y := two(t, a, "p")
	exchange(t, a, b)
	if _, err := b.Update(ctx, x.ID, Patch{Body: str("peer")}); err != nil {
		t.Fatal(err)
	}
	// a's clock runs ahead, so the candidate's version exceeds b's edit.
	clockAt(a, time.Now().Add(time.Hour))
	c, err := a.CreateCandidate(ctx, nm("p", "m"), []string{x.ID, y.ID})
	if err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	if g, _ := a.Get(ctx, x.ID); g.Body != "peer" {
		t.Fatalf("peer edit not applied: %+v", g)
	}
	if _, err := a.Approve(ctx, c.ID); err == nil || !strings.Contains(err.Error(), "reject") {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdateCandidateRefused(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	want := c.ID + " is a merge proposal: approve or reject it"
	if _, err := s.Update(ctx, c.ID, Patch{Title: str("x")}); err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
	if err := s.Reject(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, c.ID, Patch{Title: str("x")}); err == nil || err.Error() != want {
		t.Fatalf("rejected: err = %v", err)
	}
}

func TestResolveKeepsCandidateStatus(t *testing.T) {
	s := open(t)
	a, b := two(t, s, "p")
	c, _ := s.CreateCandidate(ctx, nm("p", "m"), []string{a.ID, b.ID})
	cp := remoteWins(t, s, c)
	m, err := s.Resolve(ctx, cp.ID)
	if err != nil || m.Status != memory.StatusCandidate {
		t.Fatalf("%+v %v", m, err)
	}
}

// approveVsReject: a approves c while b rejects it, then they sync; the later clock wins.
func approveVsReject(t *testing.T, rejectWins bool) {
	a, b := pair(t)
	x, y := two(t, a, "p")
	c, _ := a.CreateCandidate(ctx, nm("p", "m"), []string{x.ID, y.ID})
	exchange(t, a, b)
	later := a
	if rejectWins {
		later = b
	}
	clockAt(later, time.Now().Add(time.Hour))
	if _, err := a.Approve(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.Reject(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	exchange(t, a, b)
	exchange(t, a, b) // ships the restores the first exchange made
	if !slices.Equal(rows(t, a), rows(t, b)) {
		t.Fatalf("diverged:\n%v\n%v", rows(t, a), rows(t, b))
	}
	win, replaced, reason := memory.StatusApproved, memory.StatusArchived, "merged into "+c.ID
	if rejectWins {
		win, replaced, reason = memory.StatusRejected, memory.StatusApproved, ""
	}
	for _, s := range []*Store{a, b} {
		if g, _ := s.Get(ctx, c.ID); g.Status != win {
			t.Fatalf("c is %s, want %s", g.Status, win)
		}
		for _, id := range []string{x.ID, y.ID} {
			if g, _ := s.Get(ctx, id); g.Status != replaced || g.ArchiveReason != reason || g.Keep {
				t.Fatalf("replaced %+v", g)
			}
		}
		cs := conflicts(t, s)
		if len(cs) != 1 || cs[0].ConflictOf != c.ID {
			t.Fatalf("copies = %+v", cs)
		}
	}
	if m, err := a.Resolve(ctx, conflicts(t, a)[0].ID); err != nil || m.Status != win {
		t.Fatalf("resolved %+v %v", m, err)
	}
}

func TestApproveVsRejectApproveWins(t *testing.T) { approveVsReject(t, false) }
func TestApproveVsRejectRejectWins(t *testing.T)  { approveVsReject(t, true) }
