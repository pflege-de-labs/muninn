package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/topics"
)

func (h *home) addTopic(project, title string, extra ...string) string {
	h.t.Helper()
	args := append([]string{"--project", project, "add", "--kind", "gotcha", "--title", title, "--applicability", "always", "--body", "details"}, extra...)
	return strings.TrimSpace(h.run(args...))
}

func TestTopicsPrintsGroup(t *testing.T) {
	h := newHome(t)
	ids := []string{
		h.addTopic("p1", "podman machine start fails"),
		h.addTopic("p2", "podman machine start hangs"),
		h.addTopic("p2", "podman machine start needs init"),
	}
	out := h.run("topics")
	for _, want := range append(ids, "3 memories, 2 projects, ", "  gotcha  p1  podman") {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestTopicsNone(t *testing.T) {
	h := newHome(t)
	h.addTopic("p", "terraform ruleset drift")
	h.addTopic("p", "podman machine hangs")
	if out := h.run("topics"); out != "no topics: no two visible memories share enough words (offered memories are hidden, see --all)\n" {
		t.Fatalf("got %q", out)
	}
}

func TestTopicsBadRepo(t *testing.T) {
	h := newHome(t)
	for _, repo := range []string{"brain", "/x", "x/"} {
		_, _, err := run([]string{"topics", "--repo", repo}, h.env)
		if err == nil || !strings.Contains(err.Error(), "<owner>/<repo>") {
			t.Errorf("%q: %v", repo, err)
		}
	}
	if _, err := os.Stat(h.dbPath()); !os.IsNotExist(err) {
		t.Errorf("database opened before the repo check: %v", err)
	}
}

func TestTopicsAllShowsTags(t *testing.T) {
	h := newHome(t)
	tagged := h.addTopic("p", "podman machine start fails", "--tag", "okf:o/r/c")
	h.addTopic("p", "podman machine start hangs")
	h.addTopic("p", "podman machine start needs init")
	if out := h.run("topics"); strings.Contains(out, tagged) || strings.Contains(out, "okf:") || !strings.Contains(out, "2 memories, 1 project, ") {
		t.Errorf("default:\n%s", out)
	}
	out := h.run("topics", "--all")
	if !strings.Contains(out, tagged) || !strings.Contains(out, "podman machine start fails  okf:o/r/c\n") || !strings.Contains(out, "podman machine start hangs\n") {
		t.Errorf("--all:\n%s", out)
	}
}

func TestTopicsPlainTitles(t *testing.T) {
	h := newHome(t)
	h.addTopic("p", "podman machine start \x1b[31mfails")
	h.addTopic("p", "podman machine start hangs", "--global")
	if out := h.run("topics"); strings.Contains(out, "\x1b") || !strings.Contains(out, "[31mfails") || !strings.Contains(out, "  gotcha  global  podman machine start hangs\n") {
		t.Fatalf("got %q", out)
	}
}

func TestTopicsJSON(t *testing.T) {
	h := newHome(t)
	if out := h.run("--json", "topics"); out != "{\n  \"topics\": []\n}\n" {
		t.Fatalf("empty: %q", out)
	}
	h.addTopic("p1", "podman machine start fails")
	id := h.addTopic("p2", "podman machine start hangs")
	var got struct{ Topics []topics.Topic }
	out := h.run("--json", "topics")
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Topics) != 1 || got.Topics[0].Count != 2 || got.Topics[0].Projects != 2 || got.Topics[0].Memories[1].ID != id || !strings.Contains(out, `"from": "`) {
		t.Fatalf("got %s", out)
	}
}

func TestTopicsRepoFilter(t *testing.T) {
	h := newHome(t)
	hidden := h.addTopic("p", "podman machine start fails", "--tag", "okf:o/r/c")
	kept := h.addTopic("p", "podman machine start hangs", "--tag", "okf:o/r-old/c")
	h.addTopic("p", "podman machine start needs init")
	if out := h.run("topics", "--repo", "o/r"); strings.Contains(out, hidden) || !strings.Contains(out, kept) {
		t.Fatalf("got:\n%s", out)
	}
}

func TestTopicsLimit(t *testing.T) {
	h := newHome(t)
	for _, w := range []string{"alpha anchor", "bravo bridge"} {
		h.addTopic("p", w+" red")
		h.addTopic("p", w+" tan")
	}
	if out := h.run("topics", "--limit", "1"); strings.Count(out, " memories, ") != 1 {
		t.Fatalf("got:\n%s", out)
	}
}
