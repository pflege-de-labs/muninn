package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// ageHome moves every memory's last-seen signals back by d.
func ageHome(t *testing.T, h *home, d time.Duration) {
	t.Helper()
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE memories SET updated_at = updated_at - ?`, d.Nanoseconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = CAST(CAST(value AS INTEGER) - ? AS TEXT) WHERE key = 'recall_since'`, d.Nanoseconds()); err != nil {
		t.Fatal(err)
	}
}

func addZebra(h *home) string {
	return strings.TrimSpace(h.run("add", "--global", "--title", "zebra lesson", "--kind", "gotcha", "--applicability", "x", "--body", "zebra"))
}

const days200 = 200 * 24 * time.Hour

func TestCondenseColdStartArchivesNothing(t *testing.T) {
	h := newHome(t)
	addZebra(h)
	if out := h.run("condense"); !strings.Contains(out, "archived 0") {
		t.Fatal(out)
	}
}

func TestCondenseArchivesStale(t *testing.T) {
	h := newHome(t)
	id := addZebra(h)
	ageHome(t, h, days200)
	out := h.run("condense")
	if !strings.Contains(out, "not recalled since") || !strings.Contains(out, "muninn restore "+id) || !strings.Contains(out, "archived 1") {
		t.Fatal(out)
	}
	if strings.Contains(h.run("search", "zebra"), id) {
		t.Fatal("still found")
	}
	if l := h.run("list", "--scope", "all", "--archived"); !strings.Contains(l, id) || !strings.Contains(l, "not recalled since") {
		t.Fatal(l)
	}
}

func TestCondenseDryRun(t *testing.T) {
	h := newHome(t)
	id := addZebra(h)
	ageHome(t, h, days200)
	if out := h.run("condense", "--dry-run"); !strings.Contains(out, "would archive") {
		t.Fatal(out)
	}
	if !strings.Contains(h.run("search", "zebra"), id) {
		t.Fatal("dry run archived")
	}
}

func TestCondenseRecalledStays(t *testing.T) {
	h := newHome(t)
	addZebra(h)
	ageHome(t, h, days200)
	h.run("search", "zebra")
	if out := h.run("condense"); !strings.Contains(out, "archived 0") {
		t.Fatal(out)
	}
}

func TestRestoreSticks(t *testing.T) {
	h := newHome(t)
	id := addZebra(h)
	ageHome(t, h, days200)
	h.run("condense")
	h.run("restore", id)
	ageHome(t, h, 2*days200)
	if out := h.run("condense"); !strings.Contains(out, "archived 0") {
		t.Fatal(out)
	}
	if !strings.Contains(h.run("search", "zebra"), id) {
		t.Fatal("restored memory not found")
	}
}

func TestTwoHomesCondense(t *testing.T) {
	a, b := newHome(t), newHome(t)
	remote := "file://" + t.TempDir()
	a.run("init")
	key, _ := os.ReadFile(a.keyPath())
	os.MkdirAll(filepath.Dir(b.keyPath()), 0o700)
	os.WriteFile(b.keyPath(), key, 0o600)
	id := addZebra(a)
	a.run("sync", "--remote", remote)
	b.run("sync", "--remote", remote)
	ageHome(t, a, days200)
	if out := a.run("condense", "--remote", remote); !strings.Contains(out, "archived 1") {
		t.Fatal(out)
	}
	b.run("sync", "--remote", remote)
	if strings.Contains(b.run("search", "zebra"), id) {
		t.Fatal("archive did not sync")
	}
}

func TestCondenseRejectsZeroArchiveAfter(t *testing.T) {
	h := newHome(t)
	id := addZebra(h)
	_, errOut, err := run([]string{"condense", "--archive-after", "0"}, h.env)
	if err == nil || !strings.Contains(err.Error()+errOut, "archive-after must be greater than 0") {
		t.Fatalf("err = %v %s", err, errOut)
	}
	if !strings.Contains(h.run("search", "zebra"), id) {
		t.Fatal("archived with archive-after 0")
	}
}

func addPodman(h *home) []string {
	var ids []string
	for _, w := range []string{"fails", "hangs", "stalls"} {
		ids = append(ids, strings.TrimSpace(h.run("add", "--project", "p", "--title", "podman machine start "+w, "--kind", "gotcha", "--applicability", "containers", "--body", "podman machine start "+w)))
	}
	return ids
}

func agentFlag(t *testing.T) string {
	t.Setenv("MUNINN_TEST_AGENT", "1")
	return "--condense-agent='" + os.Args[0] + "'"
}

func TestCondenseNoAgent(t *testing.T) {
	h := newHome(t)
	if out := h.run("condense"); !strings.Contains(out, "no condense-agent configured") {
		t.Fatal(out)
	}
}

func TestCondenseProposesMerge(t *testing.T) {
	h := newHome(t)
	addPodman(h)
	out := h.run("condense", agentFlag(t))
	if !strings.Contains(out, "muninn review") {
		t.Fatal(out)
	}
	rev := h.run("review")
	if strings.Count(rev, "merged synopsis") != 1 || strings.Count(rev, "podman machine start") != 2 {
		t.Fatal(rev)
	}
}

func candidateID(t *testing.T, h *home) string {
	t.Helper()
	f := strings.Fields(h.run("review"))
	if len(f) == 0 {
		t.Fatal("no proposals")
	}
	return f[0]
}

func TestApproveFlow(t *testing.T) {
	h := newHome(t)
	addPodman(h)
	h.run("condense", agentFlag(t))
	out := h.run("approve", candidateID(t, h))
	if !strings.Contains(out, "merged synopsis") {
		t.Fatal(out)
	}
	if s := h.run("search", "--project", "p", "synopsis"); !strings.Contains(s, "merged synopsis") {
		t.Fatal(s)
	}
	if strings.Contains(h.run("search", "--project", "p", "fails"), "podman machine start fails") {
		t.Fatal("replaced memory still found")
	}
	if !strings.Contains(h.run("list", "--project", "p", "--archived"), "merged into") {
		t.Fatal("replaced memories not archived")
	}
}

func TestRejectedNotProposedAgain(t *testing.T) {
	h := newHome(t)
	addPodman(h)
	flag := agentFlag(t)
	h.run("condense", flag)
	h.run("reject", candidateID(t, h))
	h.run("condense", flag)
	if out := h.run("review"); !strings.Contains(out, "no proposals") {
		t.Fatal(out)
	}
}

func TestCondenseDryRunProposal(t *testing.T) {
	h := newHome(t)
	addPodman(h)
	out := h.run("condense", "--dry-run", agentFlag(t))
	if !strings.Contains(out, "would propose merged synopsis\n") || strings.Contains(h.run("review"), "merged synopsis") {
		t.Fatal(out)
	}
}

func TestReviewListsDeletedReplaced(t *testing.T) {
	h := newHome(t)
	ids := addPodman(h)
	h.run("condense", agentFlag(t))
	h.run("rm", ids[0])
	if rev := h.run("review"); !strings.Contains(rev, "replaces "+ids[0]+" (deleted)") || strings.Count(rev, "podman machine start") != 1 {
		t.Fatal(rev)
	}
}

func TestApproveRejectUnknownID(t *testing.T) {
	h := newHome(t)
	for _, cmd := range []string{"approve", "reject"} {
		if _, _, err := run([]string{cmd, "nope"}, h.env); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Fatalf("%s: err = %v", cmd, err)
		}
	}
}

func TestReviewShowsInspectHint(t *testing.T) {
	h := newHome(t)
	addPodman(h)
	h.run("condense", agentFlag(t))
	cid := candidateID(t, h)
	if rev := h.run("review"); !strings.Contains(rev, "    inspect with: muninn show "+cid+"\n") {
		t.Fatal(rev)
	}
	if !strings.Contains(h.run("show", cid), "merged synopsis") {
		t.Fatal("show cannot read the proposal")
	}
}
