package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

func distillFlag(t *testing.T) string {
	t.Setenv("MUNINN_TEST_AGENT", "distill")
	return "--condense-agent='" + os.Args[0] + "'"
}

// endedSession records a finished session through the hook and returns its transcript path.
func endedSession(t *testing.T, h *home, id string) string {
	t.Helper()
	openDB(t, h) // hooks never create the database
	p := stopPayload(t, id, t.TempDir())
	if _, err := hookRun(t, h, "session-end", p); err != nil {
		t.Fatal(err)
	}
	return p["transcript_path"]
}

func distilled(t *testing.T) (*home, string) {
	t.Helper()
	h := newHome(t)
	endedSession(t, h, "s1")
	h.run("distill", distillFlag(t))
	return h, candidateID(t, h)
}

func TestDistillNoAgent(t *testing.T) {
	h := newHome(t)
	if out := h.run("distill"); !strings.Contains(out, "condense-agent is not configured") {
		t.Fatal(out)
	}
}

func TestDistillCreatesDraft(t *testing.T) {
	h := newHome(t)
	endedSession(t, h, "s1")
	day := time.Now().UTC().Format("2006-01-02")
	out := h.run("distill", distillFlag(t))
	if !strings.Contains(out, "Distilled lesson") || !strings.Contains(out, "muninn review") {
		t.Fatal(out)
	}
	rev := h.run("review")
	for _, want := range []string{"Distilled lesson  [", "    from session " + day + "\n", "    applies: a\n    b\n", "muninn approve <id>"} {
		if !strings.Contains(rev, want) {
			t.Errorf("missing %q in\n%s", want, rev)
		}
	}
	if strings.Contains(rev, "tags:") {
		t.Errorf("empty tags printed:\n%s", rev)
	}
}

func TestDistillDryRunDraft(t *testing.T) {
	h := newHome(t)
	endedSession(t, h, "s1")
	if out := h.run("distill", "--dry-run", distillFlag(t)); !strings.Contains(out, "would create  gotcha") ||
		!strings.Contains(out, "Distilled lesson  [") || !strings.Contains(out, "    applies: a\n    b\n") {
		t.Fatal(out)
	}
	if rev := h.run("review"); !strings.Contains(rev, "no proposals") {
		t.Fatal(rev)
	}
}

func TestApproveDraft(t *testing.T) {
	h, id := distilled(t)
	out := h.run("approve", id)
	if !strings.HasPrefix(out, "approved ") || !strings.Contains(out, "Distilled lesson") {
		t.Fatal(out)
	}
	if l := h.run("list", "--scope", "all"); !strings.Contains(l, "Distilled lesson") {
		t.Fatal(l)
	}
	if rev := h.run("review"); !strings.Contains(rev, "no proposals") {
		t.Fatal(rev)
	}
}

func TestRejectDraft(t *testing.T) {
	h, id := distilled(t)
	if out := h.run("reject", id); out != "rejected "+id+"\n" {
		t.Fatal(out)
	}
	if rev := h.run("review"); !strings.Contains(rev, "no proposals") {
		t.Fatal(rev)
	}
	for _, cmd := range []string{"approve", "reject"} {
		if _, _, err := run([]string{cmd, id}, h.env); err == nil || !strings.Contains(err.Error(), id) {
			t.Fatalf("%s a rejected draft: %v", cmd, err)
		}
	}
}

func TestDistillReportsLost(t *testing.T) {
	h := newHome(t)
	if err := os.Remove(endedSession(t, h, "gone-session")); err != nil {
		t.Fatal(err)
	}
	if out := h.run("distill", distillFlag(t)); !strings.Contains(out, "lost session gone-session") {
		t.Fatal(out)
	}
}

func TestDistillReportsSkipped(t *testing.T) {
	h := newHome(t)
	endedSession(t, h, "s1")
	if out := h.run("distill", "--condense-agent=false"); !strings.Contains(out, "skipped: session s1") {
		t.Fatal(out)
	}
}

func TestDistillReportsRunning(t *testing.T) {
	h := newHome(t)
	openDB(t, h)
	if _, err := hookRun(t, h, "stop", stopPayload(t, "s1", t.TempDir())); err != nil {
		t.Fatal(err)
	}
	if out := h.run("distill", distillFlag(t)); !strings.Contains(out, "running sessions skipped: 1 (distilled once they end or idle for 30 minutes)") {
		t.Fatal(out)
	}
}

func TestDistillReportsCut(t *testing.T) {
	h := newHome(t)
	f, err := os.OpenFile(endedSession(t, h, "s1"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(`{"type":"user","message":{"content":"` + strings.Repeat("x", 201<<10) + `"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if out := h.run("distill", distillFlag(t)); !strings.Contains(out, "cut session s1") {
		t.Fatal(out)
	}
}

func TestReviewDraftIsPlainAndSessionMayBeGone(t *testing.T) {
	h := newHome(t)
	st := openDB(t, h)
	if _, err := st.AddDraft(context.Background(), store.Draft{SessionID: "nope", Title: "t\x1b[2J", Body: "one\ntwo\x1b[31m",
		Applicability: "a\x07", Tags: []string{"x", "y\x1b"}, Kind: memory.KindGotcha}); err != nil {
		t.Fatal(err)
	}
	rev := h.run("review")
	if strings.ContainsAny(rev, "\x1b\x07") || !strings.Contains(rev, "    applies: a \n    tags: x, y \n") || !strings.Contains(rev, "    from session unknown\n") || !strings.Contains(rev, "    one\n    two [31m\n") {
		t.Fatalf("%q", rev)
	}
}
