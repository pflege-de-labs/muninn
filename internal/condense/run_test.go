package condense

import (
	"context"
	"slices"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

func TestRunCreatesCandidate(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "merge-first-two"), MaxClusters: 5})
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := st.List(context.Background(), store.ListFilter{Status: memory.StatusCandidate})
	if len(rep.Candidates) != 1 || len(cs) != 1 || len(cs[0].Replaces) != 2 || len(rep.Archived) != 0 {
		t.Fatalf("%+v %+v", rep, cs)
	}
	if cs[0].Source != memory.SourceDistilled || cs[0].Project != "p" {
		t.Fatalf("%+v", cs[0])
	}
}

func TestRunDryRun(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "merge-first-two"), MaxClusters: 5, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := st.List(context.Background(), store.ListFilter{Status: memory.StatusCandidate})
	if len(rep.Candidates) != 1 || len(rep.Candidates[0].Replaces) != 2 || len(cs) != 0 {
		t.Fatalf("%+v %+v", rep, cs)
	}
}

func TestRunSkipsBadCluster(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "bad-id"), MaxClusters: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skipped) != 1 || len(rep.Candidates) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestRunKeepsKeep(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	for _, id := range podman(t, st, "p") {
		if _, err := st.Archive(ctx, id, "x"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Restore(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := Run(ctx, st, Options{Agent: agentCmd(t, "archive-first"), MaxClusters: 5})
	if err != nil {
		t.Fatal(err)
	}
	ar, _ := st.List(ctx, store.ListFilter{Status: memory.StatusArchived})
	if len(rep.Archived) != 0 || len(ar) != 0 {
		t.Fatalf("%+v %+v", rep, ar)
	}
}

func TestRunArchives(t *testing.T) {
	st := open(t)
	ids := podman(t, st, "p")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "archive-first"), MaxClusters: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Archived) != 1 || !slices.Contains(ids, rep.Archived[0].ID) {
		t.Fatalf("%+v", rep)
	}
}

func TestRunSkipsFailingCandidate(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir + "/m.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	podman(t, st, "p")
	for _, w := range []string{"terraform ruleset drift", "terraform ruleset import", "terraform ruleset plan"} {
		add(t, st, "q", w)
	}
	t.Setenv("MUNINN_TEST_DB", dir+"/m.db")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "race"), MaxClusters: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skipped) != 1 || len(rep.Candidates) != 1 || rep.Candidates[0].Project != "q" {
		t.Fatalf("%+v", rep)
	}
}

func TestRunDryRunArchivesNothing(t *testing.T) {
	st := open(t)
	podman(t, st, "p")
	rep, err := Run(context.Background(), st, Options{Agent: agentCmd(t, "archive-first"), MaxClusters: 5, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	ar, _ := st.List(context.Background(), store.ListFilter{Status: memory.StatusArchived})
	if len(rep.Archived) != 1 || len(ar) != 0 {
		t.Fatalf("%+v %+v", rep, ar)
	}
}
