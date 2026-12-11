package condense

import (
	"context"
	"path/filepath"
	"testing"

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

func add(t *testing.T, st *store.Store, project, title string) string {
	t.Helper()
	m, err := st.Create(context.Background(), store.NewMemory{
		Project: project, Title: title, Body: title + " details", Applicability: "always",
		Kind: memory.KindGotcha, Source: memory.SourceAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func ids(cl [][]memory.Memory) [][]string {
	var out [][]string
	for _, c := range cl {
		var r []string
		for _, m := range c {
			r = append(r, m.ID)
		}
		out = append(out, r)
	}
	return out
}

func podman(t *testing.T, st *store.Store, project string) []string {
	return []string{
		add(t, st, project, "podman machine start fails"),
		add(t, st, project, "podman machine start hangs"),
		add(t, st, project, "podman machine start needs init"),
	}
}

func TestClustersGroupsOverlap(t *testing.T) {
	st := open(t)
	want := podman(t, st, "p")
	add(t, st, "p", "terraform ruleset drift")
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cl) != 1 || len(cl[0]) != 3 {
		t.Fatalf("got %v, want one cluster of %v", ids(cl), want)
	}
}

func TestClustersNeverMixProjects(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	add(t, st, "", "podman machine start global")
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cl {
		for _, m := range c {
			if m.Project != "p" {
				t.Fatalf("mixed project in %v", ids(cl))
			}
		}
	}
}

func TestClustersPunctuatedTitles(t *testing.T) {
	st := open(t)
	add(t, st, "p", `cosign: Rekor v1 HTTP 500 "retry"`)
	add(t, st, "p", "cosign: Rekor v1 HTTP 500 don't panic")
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil || len(cl) != 1 {
		t.Fatalf("got %v, %v", ids(cl), err)
	}
}

func TestClustersSkipRejected(t *testing.T) {
	st := open(t)
	all := podman(t, st, "p")
	c, err := st.CreateCandidate(context.Background(), store.NewMemory{
		Project: "p", Title: "podman merged", Body: "b", Applicability: "a", Kind: memory.KindGotcha,
	}, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Reject(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil || len(cl) != 0 {
		t.Fatalf("got %v, %v", ids(cl), err)
	}
}

func TestClustersSkipPendingReplaced(t *testing.T) {
	st := open(t)
	all := podman(t, st, "p")
	if _, err := st.CreateCandidate(context.Background(), store.NewMemory{
		Project: "p", Title: "podman merged", Body: "b", Applicability: "a", Kind: memory.KindGotcha,
	}, all[:2]); err != nil {
		t.Fatal(err)
	}
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil || len(cl) != 0 {
		t.Fatalf("got %v, %v", ids(cl), err)
	}
}

func TestClustersMax(t *testing.T) {
	st := open(t)
	for _, w := range []string{"alpha", "bravo", "charlie", "delta"} {
		add(t, st, "p", w+" "+w+"x one")
		add(t, st, "p", w+" "+w+"x two")
	}
	cl, err := Clusters(context.Background(), st, 2)
	if err != nil || len(cl) != 2 {
		t.Fatalf("got %v, %v", ids(cl), err)
	}
}

func TestClustersDeterministic(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	podman(t, st, "q")
	a, err := Clusters(context.Background(), st, 10)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Clusters(context.Background(), st, 10)
	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("got %v %v", ids(a), ids(b))
	}
	for i := range a {
		for j := range a[i] {
			if a[i][j].ID != b[i][j].ID {
				t.Fatalf("differ: %v vs %v", ids(a), ids(b))
			}
		}
	}
}

func TestClustersIgnoreStopwords(t *testing.T) {
	st := open(t)
	add(t, st, "p", "use the cache for builds")
	add(t, st, "p", "use the lock for deploys")
	cl, err := Clusters(context.Background(), st, 10)
	if err != nil || len(cl) != 0 {
		t.Fatalf("got %v, %v", ids(cl), err)
	}
}
