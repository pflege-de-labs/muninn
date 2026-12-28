package distill

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("MUNINN_TEST_AGENT"); mode != "" {
		os.Exit(fakeAgent(mode))
	}
	os.Exit(m.Run())
}

// fakeAgent lets the test binary stand in for the configured condense-agent.
func fakeAgent(mode string) int {
	raw, _ := io.ReadAll(os.Stdin)
	in := string(raw)
	if s := os.Getenv("MUNINN_TEST_NEED"); s != "" && !strings.Contains(in, s) {
		fmt.Fprintln(os.Stderr, "input lacks "+s)
		return 1
	}
	if s := os.Getenv("MUNINN_TEST_FORBID"); s != "" && strings.Contains(in, s) {
		fmt.Fprintln(os.Stderr, "input holds "+s)
		return 1
	}
	lesson := func(title, kind string, global bool) Lesson {
		return Lesson{Title: title, Body: "body", Applicability: "when testing", Kind: kind, Tags: []string{"x"}, Global: global}
	}
	answer := func(ls ...Lesson) {
		js, _ := json.Marshal(map[string]any{"lessons": append([]Lesson{}, ls...)})
		fmt.Println(string(js))
	}
	one := lesson("lesson one", "gotcha", false)
	switch mode {
	case "lesson":
		answer(one)
	case "global":
		answer(lesson("lesson one", "gotcha", true))
	case "none":
		answer()
	case "six":
		answer(one, one, one, one, one, one)
	case "badkind":
		answer(one, lesson("lesson two", "nope", false))
	case "empty-object":
		fmt.Println(`{}`)
	case "echo-known":
		_, js, _ := strings.Cut(in, knownMarker)
		js, _, _ = strings.Cut(js, sessionMarker)
		if !strings.Contains(js, "approved title") {
			fmt.Fprintln(os.Stderr, "approved title unknown")
			return 1
		}
		if strings.Contains(js, "lesson one") {
			answer(lesson("lesson two", "gotcha", false))
		} else {
			answer(one)
		}
	default:
		fmt.Fprintln(os.Stderr, "boom")
		return 1
	}
	return 0
}

type env struct {
	t    *testing.T
	st   *store.Store
	db   *sql.DB
	path string
}

func newEnv(t *testing.T) env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return env{t, st, db, path}
}

func userLine(text string) string {
	return fmt.Sprintf(`{"type":"user","message":{"content":%q}}`, text) + "\n"
}

const toolLine = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}` + "\n"

func (e env) session(id, content string, ended bool) string {
	e.t.Helper()
	p := filepath.Join(filepath.Dir(e.path), id+".jsonl")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.record(id, p, int64(len(content)), ended)
	return p
}

func (e env) record(id, path string, size int64, ended bool) {
	e.t.Helper()
	if err := e.st.RecordSession(context.Background(), id, path, "proj", size, ended); err != nil {
		e.t.Fatal(err)
	}
}

func (e env) state(id string) (state string, size int64) {
	e.t.Helper()
	if err := e.db.QueryRow(`SELECT state, distilled_size FROM sessions WHERE id=?`, id).Scan(&state, &size); err != nil {
		e.t.Fatal(err)
	}
	return state, size
}

func (e env) drafts() []store.Draft {
	e.t.Helper()
	ds, err := e.st.Drafts(context.Background(), store.DraftPending)
	if err != nil {
		e.t.Fatal(err)
	}
	return ds
}

func (e env) run(mode string, o Options) Report {
	e.t.Helper()
	e.t.Setenv("MUNINN_TEST_AGENT", mode)
	o.Agent = "'" + os.Args[0] + "'"
	rep, err := Run(context.Background(), e.st, o)
	if err != nil {
		e.t.Fatal(err)
	}
	return rep
}

var session = userLine("first prompt") + toolLine

func TestRunCreatesDraft(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	rep := e.run("lesson", Options{})
	ds := e.drafts()
	if len(ds) != 1 || ds[0].Project != "proj" || ds[0].SessionID != "s1" || ds[0].Kind != memory.KindGotcha || ds[0].Tags[0] != "x" {
		t.Fatalf("drafts = %+v, report = %+v", ds, rep)
	}
	if len(rep.Drafts) != 1 || rep.Drafts[0].ID != ds[0].ID || !slices.Equal(rep.Done, []string{"s1"}) {
		t.Fatalf("report = %+v", rep)
	}
	if st, size := e.state("s1"); st != store.SessionDone || size != int64(len(session)) {
		t.Fatalf("state = %s %d", st, size)
	}
}

func TestRunGlobalLesson(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	e.run("global", Options{})
	if ds := e.drafts(); len(ds) != 1 || ds[0].Project != "" {
		t.Fatalf("drafts = %+v", ds)
	}
}

func TestRunNoLessonStillDone(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	rep := e.run("none", Options{})
	if st, _ := e.state("s1"); st != store.SessionDone || len(e.drafts()) != 0 || len(rep.Skipped) != 0 {
		t.Fatalf("state = %s, report = %+v", st, rep)
	}
}

func TestRunNoToolCallSkipsAgent(t *testing.T) {
	e := newEnv(t)
	e.session("s1", userLine("only talk"), true)
	rep := e.run("fail", Options{})
	if st, _ := e.state("s1"); st != store.SessionDone || len(rep.Skipped) != 0 {
		t.Fatalf("state = %s, report = %+v", st, rep)
	}
}

func TestRunRejectsWholeAnswer(t *testing.T) {
	for _, mode := range []string{"six", "badkind", "empty-object", "fail"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			e.session("s1", session, true)
			rep := e.run(mode, Options{})
			st, size := e.state("s1")
			if st != store.SessionPending || size != 0 || len(e.drafts()) != 0 || len(rep.Drafts) != 0 {
				t.Fatalf("state = %s %d, report = %+v", st, size, rep)
			}
			if len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0].Error(), "s1") {
				t.Fatalf("skipped = %v", rep.Skipped)
			}
		})
	}
}

func TestRunLost(t *testing.T) {
	e := newEnv(t)
	e.record("s1", filepath.Join(t.TempDir(), "gone.jsonl"), 1, true)
	rep := e.run("fail", Options{})
	if st, _ := e.state("s1"); st != store.SessionLost || !slices.Equal(rep.Lost, []string{"s1"}) {
		t.Fatalf("state = %s, report = %+v", st, rep)
	}
}

func TestRunUnreadableTranscriptStaysPending(t *testing.T) {
	e := newEnv(t)
	e.record("s1", t.TempDir(), 1, true) // a directory opens but cannot be read
	rep := e.run("fail", Options{})
	if st, _ := e.state("s1"); st != store.SessionPending || len(rep.Skipped) != 1 || len(rep.Lost) != 0 {
		t.Fatalf("state = %s, report = %+v", st, rep)
	}
}

func TestRunSkipsRunningSession(t *testing.T) {
	e := newEnv(t)
	seen := func(id string, ago time.Duration) {
		t.Helper()
		if _, err := e.db.Exec(`UPDATE sessions SET last_seen=? WHERE id=?`, time.Now().Add(-ago).UnixNano(), id); err != nil {
			t.Fatal(err)
		}
	}
	p := e.session("running", session, false)
	seen("running", 10*time.Minute)
	e.session("idle", session, false)
	seen("idle", 31*time.Minute)

	rep := e.run("none", Options{MaxSessions: 1}) // a running session must not use up the limit
	if st, _ := e.state("running"); st != store.SessionPending || !slices.Equal(rep.Done, []string{"idle"}) || rep.Running != 1 {
		t.Fatalf("state = %s, report = %+v", st, rep)
	}
	e.record("running", p, int64(len(session)), true)
	if rep = e.run("none", Options{}); !slices.Equal(rep.Done, []string{"running"}) {
		t.Fatalf("report = %+v", rep)
	}
}

func TestRunSkipsResumedSession(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	now := time.Now()
	if _, err := e.db.Exec(`UPDATE sessions SET ended_at=?, last_seen=?`,
		now.Add(-time.Hour).UnixNano(), now.Add(-time.Minute).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if rep := e.run("none", Options{}); len(rep.Done) != 0 || rep.Running != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestRunSkipsSessionChangedByAnotherRun(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	// stands in for a second run that commits while the agent works
	if _, err := e.db.Exec(`CREATE TRIGGER t BEFORE INSERT ON drafts BEGIN UPDATE sessions SET distilled_size=1; END`); err != nil {
		t.Fatal(err)
	}
	rep := e.run("lesson", Options{})
	if len(rep.Drafts) != 0 || len(rep.Done) != 0 || len(rep.Skipped) != 1 || !errors.Is(rep.Skipped[0], store.ErrSessionChanged) || len(e.drafts()) != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestRunReadsOnlyNewPart(t *testing.T) {
	e := newEnv(t)
	p := e.session("s1", session, true)
	e.run("none", Options{})

	// the unfinished last line must wait for the next run
	grown := session + userLine("second prompt") + toolLine
	full := grown + `{"type":"user","message":{"content":"half`
	if err := os.WriteFile(p, []byte(full), 0o600); err != nil {
		t.Fatal(err)
	}
	e.record("s1", p, int64(len(full)), true)
	t.Setenv("MUNINN_TEST_NEED", "second prompt")
	t.Setenv("MUNINN_TEST_FORBID", "first prompt")
	rep := e.run("lesson", Options{})
	if len(rep.Drafts) != 1 || len(rep.Skipped) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if _, size := e.state("s1"); size != int64(len(grown)) {
		t.Fatalf("size = %d, want %d", size, len(grown))
	}
}

func TestRunShrunkTranscript(t *testing.T) {
	e := newEnv(t)
	p := e.session("s1", session, true)
	if err := e.st.MarkSessionDone(context.Background(), "s1", 1<<20); err != nil {
		t.Fatal(err)
	}
	e.record("s1", p, 1<<20+1, true)
	t.Setenv("MUNINN_TEST_NEED", "first prompt")
	rep := e.run("lesson", Options{})
	if _, size := e.state("s1"); len(rep.Drafts) != 1 || size != int64(len(session)) {
		t.Fatalf("size = %d, report = %+v", size, rep)
	}
}

func TestRunSendsKnownLessons(t *testing.T) {
	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprint("dry=", dry), func(t *testing.T) {
			e := newEnv(t)
			_, err := e.st.Create(context.Background(), store.NewMemory{Project: "proj", Title: "approved title",
				Body: "b", Applicability: "a", Kind: memory.KindGotcha, Source: memory.SourceHuman})
			if err != nil {
				t.Fatal(err)
			}
			e.session("s1", session, true)
			e.session("s2", session, true)
			rep := e.run("echo-known", Options{DryRun: dry})
			if len(rep.Drafts) != 2 || rep.Drafts[0].Title != "lesson one" || rep.Drafts[1].Title != "lesson two" {
				t.Fatalf("report = %+v", rep)
			}
		})
	}
}

func TestRunDryRun(t *testing.T) {
	e := newEnv(t)
	e.session("s1", session, true)
	e.session("talk", userLine("only talk"), true)
	e.record("gone", filepath.Join(t.TempDir(), "gone.jsonl"), 1, true)
	rep := e.run("lesson", Options{DryRun: true})
	if len(rep.Drafts) != 1 || rep.Drafts[0].SessionID != "s1" || rep.Drafts[0].ID != "" || len(e.drafts()) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if !slices.Equal(rep.Done, []string{"s1", "talk"}) || !slices.Equal(rep.Lost, []string{"gone"}) {
		t.Fatalf("report = %+v", rep)
	}
	for _, id := range []string{"s1", "talk", "gone"} {
		if st, size := e.state(id); st != store.SessionPending || size != 0 {
			t.Fatalf("%s: state = %s %d", id, st, size)
		}
	}
}

func TestRunMaxSessions(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"c", "a", "b"} {
		e.session(id, session, true)
	}
	if rep := e.run("none", Options{MaxSessions: 2}); !slices.Equal(rep.Done, []string{"c", "a"}) {
		t.Fatalf("report = %+v", rep)
	}
	if st, _ := e.state("b"); st != store.SessionPending {
		t.Fatalf("state = %s", st)
	}
}

func TestRunReportsCutExtract(t *testing.T) {
	e := newEnv(t)
	e.session("s1", userLine("first prompt")+userLine(strings.Repeat("x", maxTotal))+toolLine, true)
	if rep := e.run("none", Options{}); !slices.Equal(rep.Cut, []string{"s1"}) {
		t.Fatalf("report = %+v", rep)
	}
}
