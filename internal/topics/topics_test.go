package topics

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/condense"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newMemory(project, title string) store.NewMemory {
	return store.NewMemory{
		Project: project, Title: title, Body: title + " details", Applicability: "always",
		Kind: memory.KindGotcha, Source: memory.SourceAgent,
	}
}

func add(t *testing.T, st *store.Store, project, title string, tags ...string) string {
	t.Helper()
	n := newMemory(project, title)
	n.Tags = tags
	m, err := st.Create(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func groups(t *testing.T, st *store.Store, o Options) []Group {
	t.Helper()
	g, err := Groups(context.Background(), st, o)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGroupsAcrossProjects(t *testing.T) {
	st := open(t)
	add(t, st, "p1", "renovate custom manager regex")
	add(t, st, "p2", "renovate custom manager datasource")
	add(t, st, "", "renovate custom manager versioning")
	add(t, st, "p1", "terraform ruleset drift")
	g := groups(t, st, Options{})
	if len(g) != 1 || len(g[0].Memories) != 3 || g[0].Projects != 3 {
		t.Fatalf("got %+v", g)
	}
	if g[0].Label != "custom-manager-renovate" {
		t.Fatalf("label %q", g[0].Label)
	}
	if g[0].From != g[0].Memories[0].CreatedAt || g[0].To != g[0].Memories[2].CreatedAt {
		t.Fatalf("span %v %v", g[0].From, g[0].To)
	}
}

func TestGroupsRanking(t *testing.T) {
	st := open(t)
	add(t, st, "p", "alpha anchor one")
	add(t, st, "p", "alpha anchor two")
	add(t, st, "p", "alpha anchor six")
	add(t, st, "p", "bravo bridge red")
	add(t, st, "q", "bravo bridge tan")
	add(t, st, "p", "cargo castle sun")
	add(t, st, "p", "cargo castle sky")
	add(t, st, "q", "cargo castle sea")
	var got []string
	for _, g := range groups(t, st, Options{}) {
		got = append(got, strings.Split(g.Label, "-")[0])
	}
	if strings.Join(got, " ") != "cargo alpha bravo" {
		t.Fatalf("order %v", got)
	}
}

func TestGroupsHideOKFTagged(t *testing.T) {
	st := open(t)
	add(t, st, "p", "podman machine start fails", "okf:o/r/c")
	add(t, st, "p", "podman machine start hangs")
	add(t, st, "p", "podman machine start needs init")
	for _, c := range []struct {
		o    Options
		want int
	}{{Options{}, 2}, {Options{Repo: "o/r"}, 2}, {Options{Repo: "o/other"}, 3}, {Options{All: true}, 3}} {
		g := groups(t, st, c.o)
		if len(g) != 1 || len(g[0].Memories) != c.want {
			t.Errorf("%+v: got %+v, want %d memories", c.o, g, c.want)
		}
	}
}

func TestGroupsOnlyApproved(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	a := add(t, st, "p", "podman machine start fails")
	b := add(t, st, "p", "podman machine start hangs")
	c := add(t, st, "p", "podman machine start needs init")
	if _, err := st.Archive(ctx, c, "old"); err != nil {
		t.Fatal(err)
	}
	d := add(t, st, "p", "podman machine start stalls")
	e := add(t, st, "p", "podman machine start loops")
	if _, err := st.CreateCandidate(ctx, newMemory("p", "podman machine start merged"), []string{a, b}); err != nil {
		t.Fatal(err)
	}
	// pending merge members stay out, even with All: a tag on them would make Approve refuse
	for _, o := range []Options{{}, {All: true}} {
		g := groups(t, st, o)
		if len(g) != 1 || len(g[0].Memories) != 2 || g[0].Memories[0].ID != d || g[0].Memories[1].ID != e {
			t.Fatalf("%+v: got %+v, want %s %s", o, g, d, e)
		}
	}
}

func TestGroupsSkipConflictCopies(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	a := add(t, st, "p", "podman machine start fails")
	add(t, st, "p", "podman machine start hangs")
	m, err := st.Get(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	// a newer remote snapshot turns the local row into a conflict copy
	m.Version, m.UpdatedBy, m.BaseVersion, m.Title = m.Version+1, "other", 0, "podman machine start remote"
	if _, err := st.ApplyRemote(ctx, "other", 1, []store.Op{{Seq: 1, Memory: m}}); err != nil {
		t.Fatal(err)
	}
	cs, err := st.List(ctx, store.ListFilter{Conflicts: true})
	if err != nil || len(cs) != 1 {
		t.Fatalf("copies %+v %v", cs, err)
	}
	g := groups(t, st, Options{All: true})
	if len(g) != 1 || len(g[0].Memories) != 2 {
		t.Fatalf("got %+v", g)
	}
	for _, got := range g[0].Memories {
		if got.ID == cs[0].ID {
			t.Fatalf("conflict copy grouped: %+v", got)
		}
	}
}

func TestGroupsLimit(t *testing.T) {
	st := open(t)
	for _, w := range []string{"alpha anchor", "bravo bridge", "cargo castle"} {
		add(t, st, "p", w+" red")
		add(t, st, "p", w+" tan")
	}
	if g := groups(t, st, Options{Limit: 2}); len(g) != 2 {
		t.Fatalf("got %+v", g)
	}
}

func TestOKFTagWordsDoNotRelate(t *testing.T) {
	st := open(t)
	tag := "okf:pflege-de/curaducks-brain/x"
	add(t, st, "p", "terraform ruleset drift", tag)
	add(t, st, "p", "podman machine hangs", tag)
	if g := groups(t, st, Options{All: true}); len(g) != 0 {
		t.Fatalf("got %+v", g)
	}
	cl, err := condense.Clusters(context.Background(), st, 10)
	if err != nil || len(cl) != 0 {
		t.Fatalf("got %v, %v", cl, err)
	}
}

func TestLabelSkipsOKFTags(t *testing.T) {
	st := open(t)
	tag := "okf:pflege-de/curaducks-brain/x"
	add(t, st, "p", "podman machine fails", tag)
	add(t, st, "p", "podman machine hangs", tag)
	g := groups(t, st, Options{All: true})
	if len(g) != 1 || g[0].Label != "machine-podman-fails" {
		t.Fatalf("got %+v", g)
	}
}

func TestCheckRepo(t *testing.T) {
	for repo, ok := range map[string]bool{"": true, "o/r": true, "brain": false, "/x": false, "x/": false, "a/b/c": false} {
		if err := CheckRepo(repo); (err == nil) != ok {
			t.Errorf("%q: %v", repo, err)
		}
	}
}

func TestTopics(t *testing.T) {
	if got := Topics(nil); got == nil || len(got) != 0 {
		t.Fatalf("got %#v", got)
	}
	g := Group{Label: "l", Projects: 1, Memories: []memory.Memory{{ID: "a", Title: "t", Kind: memory.KindGotcha, Project: "p"}}}
	got := Topics([]Group{g})[0]
	if got.Count != 1 || got.Memories[0].ID != "a" || got.Memories[0].Kind != "gotcha" || got.Memories[0].Tags == nil {
		t.Fatalf("got %+v", got)
	}
}
