package condense

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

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
	in, _ := io.ReadAll(os.Stdin)
	_, js, _ := strings.Cut(string(in), clusterMarker)
	var cl []struct{ ID, Title string }
	_ = json.Unmarshal([]byte(js), &cl)
	merge := func(a, b string) string {
		return fmt.Sprintf(`{"merge":[{"replaces":[%q,%q],"title":"t","body":"b","applicability":"a","kind":"gotcha","tags":["x"]}],"archive":[]}`, a, b)
	}
	switch mode {
	case "merge-first-two":
		fmt.Println(merge(cl[0].ID, cl[1].ID))
	case "archive-first":
		fmt.Printf(`{"merge":[],"archive":[{"id":%q,"reason":"dup"}]}`, cl[0].ID)
	case "race":
		// archive a replaced row after clustering so CreateCandidate fails
		if strings.HasPrefix(cl[0].Title, "podman") {
			st, err := store.Open(os.Getenv("MUNINN_TEST_DB"))
			if err != nil {
				return 1
			}
			_, _ = st.Archive(context.Background(), cl[0].ID, "raced")
			_ = st.Close()
		}
		fmt.Println(merge(cl[0].ID, cl[1].ID))
	case "bad-id":
		fmt.Println(merge(cl[0].ID, "nope"))
	case "prose":
		fmt.Println("Here you go:\n" + merge(cl[0].ID, cl[1].ID) + "\nDone.")
	case "unknown-field":
		fmt.Println(`{"merge":[],"archive":[],"extra":1}`)
	case "hang":
		c := exec.Command("sleep", "30")
		c.Stdout = os.Stdout
		_ = c.Run()
	case "nobraces":
		fmt.Println("no json here")
	case "reversed":
		fmt.Println("} then {")
	case "big":
		fmt.Print("{" + strings.Repeat("x", maxStdout) + "}")
	case "noisy":
		fmt.Fprint(os.Stderr, strings.Repeat("e", 2*maxStderr))
		fmt.Println(`{"merge":[],"archive":[]}`)
	case "fail":
		fmt.Fprintln(os.Stderr, "boom")
		return 1
	case "ansi":
		fmt.Fprint(os.Stderr, "\x1b[2Jbo\x07om\n")
		return 1
	case "env":
		wd, _ := os.Getwd()
		fmt.Printf(`{"merge":[],"archive":[{"id":%q,"reason":%q}]}`, wd, os.Getenv("MUNINN_CONDENSE_AGENT"))
	case "none":
		fmt.Println(`{"merge":[],"archive":[]}`)
	case "keep-first":
		// restore sets keep after clustering, so only a write-time check sees it
		st, err := store.Open(os.Getenv("MUNINN_TEST_DB"))
		if err != nil {
			return 1
		}
		_, _ = st.Archive(context.Background(), cl[0].ID, "x")
		_, _ = st.Restore(context.Background(), cl[0].ID)
		_ = st.Close()
		fmt.Printf(`{"merge":[],"archive":[{"id":%q,"reason":"dup"}]}`, cl[0].ID)
	}
	return 0
}

func agentCmd(t *testing.T, mode string) string {
	t.Helper()
	t.Setenv("MUNINN_TEST_AGENT", mode)
	return "'" + os.Args[0] + "'"
}

func testCluster() []memory.Memory {
	return []memory.Memory{
		{ID: "a", Title: "A", Body: "x", Applicability: "y", Kind: memory.KindGotcha},
		{ID: "b", Title: "B", Body: "x", Applicability: "y", Kind: memory.KindGotcha},
		{ID: "c", Title: "C", Body: "x", Applicability: "y", Kind: memory.KindGotcha},
	}
}

func TestAskMerge(t *testing.T) {
	cl := testCluster()
	p, err := Ask(context.Background(), agentCmd(t, "merge-first-two"), cl)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Merge) != 1 || p.Merge[0].Replaces[0] != "a" || p.Merge[0].Replaces[1] != "b" {
		t.Fatalf("proposal = %+v", p)
	}
	if err := Check(p, cl); err != nil {
		t.Fatal(err)
	}
}

func TestAskParsesWrappedJSON(t *testing.T) {
	p, err := Ask(context.Background(), agentCmd(t, "prose"), testCluster())
	if err != nil || len(p.Merge) != 1 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

func TestAskFailure(t *testing.T) {
	_, err := Ask(context.Background(), agentCmd(t, "fail"), testCluster())
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestAskRejectsUnknownField(t *testing.T) {
	if _, err := Ask(context.Background(), agentCmd(t, "unknown-field"), testCluster()); err == nil {
		t.Fatal("want error")
	}
}

func TestAskBadID(t *testing.T) {
	cl := testCluster()
	p, err := Ask(context.Background(), agentCmd(t, "bad-id"), cl)
	if err != nil {
		t.Fatal(err)
	}
	if Check(p, cl) == nil {
		t.Fatal("want error")
	}
}

func TestValidateRejects(t *testing.T) {
	ok := func() Merge {
		return Merge{Replaces: []string{"a", "b"}, Title: "t", Body: "b", Applicability: "a", Kind: "gotcha"}
	}
	with := func(f func(*Merge)) Proposal { m := ok(); f(&m); return Proposal{Merge: []Merge{m}} }
	cases := map[string]Proposal{
		"unknown id":      with(func(m *Merge) { m.Replaces = []string{"a", "zzz"} }),
		"single id":       with(func(m *Merge) { m.Replaces = []string{"a"} }),
		"duplicate id":    with(func(m *Merge) { m.Replaces = []string{"a", "a"} }),
		"empty body":      with(func(m *Merge) { m.Body = "" }),
		"bad kind":        with(func(m *Merge) { m.Kind = "nonsense" }),
		"merge+archive":   {Merge: []Merge{ok()}, Archive: []Archive{{ID: "a", Reason: "old"}}},
		"no reason":       {Archive: []Archive{{ID: "c"}}},
		"blank reason":    {Archive: []Archive{{ID: "c", Reason: " \t"}}},
		"archive twice":   {Archive: []Archive{{ID: "c", Reason: "r"}, {ID: "c", Reason: "r"}}},
		"archive unknown": {Archive: []Archive{{ID: "q", Reason: "r"}}},
		"long reason":     {Archive: []Archive{{ID: "c", Reason: strings.Repeat("é", 201)}}},
		"control reason":  {Archive: []Archive{{ID: "c", Reason: "old\x1b[31m"}}},
		"newline reason":  {Archive: []Archive{{ID: "c", Reason: "old\nnew"}}},
	}
	for name, p := range cases {
		if err := Check(p, testCluster()); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if err := Check(Proposal{Merge: []Merge{ok()}, Archive: []Archive{{ID: "c", Reason: strings.Repeat("é", 200)}}}, testCluster()); err != nil {
		t.Errorf("valid: %v", err)
	}
}

func TestAskTimeoutKillsChildren(t *testing.T) {
	old := agentTimeout
	agentTimeout = 300 * time.Millisecond
	t.Cleanup(func() { agentTimeout = old })
	start := time.Now()
	_, err := Ask(context.Background(), agentCmd(t, "hang"), testCluster())
	if err == nil {
		t.Fatal("want error")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestAskNoisyStderrOK(t *testing.T) {
	if _, err := Ask(context.Background(), agentCmd(t, "noisy"), testCluster()); err != nil {
		t.Fatal(err)
	}
}

func TestAskOversizeStdout(t *testing.T) {
	_, err := Ask(context.Background(), agentCmd(t, "big"), testCluster())
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v", err)
	}
}

func TestAskBadAnswers(t *testing.T) {
	for _, mode := range []string{"nobraces", "reversed"} {
		if _, err := Ask(context.Background(), agentCmd(t, mode), testCluster()); err == nil {
			t.Errorf("%s: want error", mode)
		}
	}
}

func TestAskStripsControlCharsFromStderr(t *testing.T) {
	_, err := Ask(context.Background(), agentCmd(t, "ansi"), testCluster())
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) || !strings.Contains(err.Error(), "[2Jbo om") {
		t.Fatalf("err = %q", err)
	}
}

func TestAskNeutralDirAndMarker(t *testing.T) {
	p, err := Ask(context.Background(), agentCmd(t, "env"), testCluster())
	if err != nil || len(p.Archive) != 1 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
	want, _ := filepath.EvalSymlinks(os.TempDir())
	got, _ := filepath.EvalSymlinks(p.Archive[0].ID)
	if got != want || p.Archive[0].Reason != "1" {
		t.Fatalf("dir %q want %q, MUNINN_CONDENSE_AGENT=%q", got, want, p.Archive[0].Reason)
	}
}
