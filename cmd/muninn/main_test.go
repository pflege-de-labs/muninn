package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

// With MUNINN_TEST_EDITOR=<db>|<id> the test binary acts as $EDITOR that races a concurrent update against the user's edit.
func TestMain(m *testing.M) {
	if spec := os.Getenv("MUNINN_TEST_EDITOR"); spec != "" {
		db, id, _ := strings.Cut(spec, "|")
		if err := racingEditor(db, id, os.Args[len(os.Args)-1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("MUNINN_TEST_AGENT") != "" {
		os.Exit(testAgent())
	}
	os.Exit(m.Run())
}

// testAgent answers one lesson for distill, else a merge of the first two ids of the cluster on stdin.
func testAgent() int {
	in, _ := io.ReadAll(os.Stdin)
	if os.Getenv("MUNINN_TEST_AGENT") == "distill" {
		fmt.Print(`{"lessons":[{"title":"Distilled lesson","body":"b","applicability":"a","kind":"gotcha","tags":[]}]}`)
		return 0
	}
	_, js, _ := strings.Cut(string(in), "CLUSTER (JSON):\n")
	var cl []struct{ ID string }
	if json.Unmarshal([]byte(js), &cl) != nil || len(cl) < 2 {
		return 1
	}
	fmt.Printf(`{"merge":[{"replaces":[%q,%q],"title":"merged synopsis","body":"b","applicability":"a","kind":"gotcha","tags":[]}],"archive":[]}`, cl[0].ID, cl[1].ID)
	return 0
}

func racingEditor(db, id, draft string) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	title := "synced meanwhile"
	if _, err := st.Update(context.Background(), id, store.Patch{Title: &title}); err != nil {
		return err
	}
	st.Close()
	b, err := os.ReadFile(draft)
	if err != nil {
		return err
	}
	return os.WriteFile(draft, []byte(strings.Replace(string(b), "title: old", "title: mine", 1)), 0o600)
}

func (h *home) dbPath() string { return filepath.Join(h.root, "data", "muninn", "muninn.db") }

type home struct {
	t    *testing.T
	root string
	env  map[string]string
}

func newHome(t *testing.T) *home {
	root := t.TempDir()
	return &home{t: t, root: root, env: map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(root, "config"),
		"XDG_DATA_HOME":   filepath.Join(root, "data"),
		"HOME":            root,
	}}
}

func (h *home) run(args ...string) string {
	h.t.Helper()
	out, errOut, err := run(args, h.env)
	if err != nil {
		h.t.Fatalf("muninn %v: %v\nstdout: %s\nstderr: %s", args, err, out, errOut)
	}
	return out
}

func (h *home) keyPath() string { return filepath.Join(h.root, "config", "muninn", "age.key") }

func TestInitCreatesKeyAndConfig(t *testing.T) {
	h := newHome(t)
	out := h.run("init")
	fi, err := os.Stat(h.keyPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key: %v mode %v", err, fi)
	}
	if _, err := os.Stat(filepath.Join(h.root, "config", "muninn", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "claude mcp add --scope user muninn -- muninn mcp") {
		t.Fatalf("missing next steps: %s", out)
	}
	k1, _ := os.ReadFile(h.keyPath())
	h.run("init")
	k2, _ := os.ReadFile(h.keyPath())
	if string(k1) != string(k2) {
		t.Fatal("second init overwrote the key")
	}
}

func TestAddListShowRm(t *testing.T) {
	h := newHome(t)
	h.run("init")
	out := h.run("add", "--global", "--title", "Use podman", "--kind", "convention", "--applicability", "containers", "--tag", "ops", "--body", "no docker here")
	id := strings.TrimSpace(out)
	if !strings.Contains(h.run("list", "--scope", "global"), "Use podman") {
		t.Fatal("list misses memory")
	}
	if s := h.run("show", id); !strings.Contains(s, "no docker here") {
		t.Fatalf("show: %s", s)
	}
	if s := h.run("--json", "list", "--scope", "global"); !strings.Contains(s, `"Title"`) {
		t.Fatalf("json: %s", s)
	}
	if s := h.run("search", "podman"); !strings.Contains(s, id) {
		t.Fatalf("search: %s", s)
	}
	h.run("rm", id)
	if strings.Contains(h.run("list", "--scope", "all"), "Use podman") {
		t.Fatal("still listed after rm")
	}
}

func TestListScope(t *testing.T) {
	h := newHome(t)
	h.run("add", "--project", "p1", "--title", "proj one", "--kind", "gotcha", "--applicability", "a", "--body", "b")
	h.run("add", "--global", "--title", "glob", "--kind", "gotcha", "--applicability", "a", "--body", "b")
	for scope, want := range map[string][2]bool{"global": {false, true}, "all": {true, true}} {
		out := h.run("list", "--scope", scope, "--project", "p1")
		if strings.Contains(out, "proj one") != want[0] || strings.Contains(out, "glob") != want[1] {
			t.Fatalf("%s: %s", scope, out)
		}
	}
	if out := h.run("list", "--project", "p1"); !strings.Contains(out, "proj one") || strings.Contains(out, "glob") {
		t.Fatalf("project scope: %s", out)
	}
}

func TestAddBodyFromStdin(t *testing.T) {
	h := newHome(t)
	_, _, err := runIO([]string{"add", "--global", "--title", "t", "--kind", "gotcha", "--applicability", "a"}, h.env, strings.NewReader("from stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.run("search", "stdin"), "t") {
		t.Fatal("not found")
	}
}

func TestConfigFileApplied(t *testing.T) {
	h := newHome(t)
	h.run("init")
	remoteDir := t.TempDir()
	cfg := "remote: file://" + remoteDir + "\nsync-interval: 1m\ns3:\n  region: eu-west-1\n  path-style: true\n"
	if err := os.WriteFile(filepath.Join(h.root, "config", "muninn", "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	g, err := parseGlobals([]string{"sync"}, h.env)
	if err != nil {
		t.Fatal(err)
	}
	if g.Remote != "file://"+remoteDir || g.SyncInterval.String() != "1m0s" || g.S3.Region != "eu-west-1" || !g.S3.PathStyle {
		t.Fatalf("%+v", g)
	}
}

func TestSyncNoRemote(t *testing.T) {
	h := newHome(t)
	if out := h.run("sync"); !strings.Contains(out, "no remote configured") {
		t.Fatal(out)
	}
}

func TestSyncNoKey(t *testing.T) {
	h := newHome(t)
	_, _, err := run([]string{"sync", "--remote", "file://" + t.TempDir()}, h.env)
	if err == nil || !strings.Contains(err.Error(), "no age key") {
		t.Fatalf("got %v", err)
	}
}

func TestTwoHomesSync(t *testing.T) {
	a, b := newHome(t), newHome(t)
	remote := "file://" + t.TempDir()
	a.run("init")
	key, _ := os.ReadFile(a.keyPath())
	os.MkdirAll(filepath.Dir(b.keyPath()), 0o700)
	os.WriteFile(b.keyPath(), key, 0o600)
	a.run("add", "--global", "--title", "shared lesson", "--kind", "gotcha", "--applicability", "x", "--body", "zebra")
	a.run("sync", "--remote", remote)
	if out := b.run("sync", "--remote", remote); !strings.Contains(out, "pulled") {
		t.Fatal(out)
	}
	if !strings.Contains(b.run("search", "zebra"), "shared lesson") {
		t.Fatal("not synced")
	}
}

func TestEditRoundTrip(t *testing.T) {
	h := newHome(t)
	id := strings.TrimSpace(h.run("add", "--global", "--title", "old", "--kind", "gotcha", "--applicability", "a", "--body", "b"))
	script := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsed -i.bak 's/^title: old/title: newer/' \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.env["EDITOR"] = script
	h.run("edit", id)
	if !strings.Contains(h.run("show", id), "newer") {
		t.Fatal("title not updated")
	}
	h.env["EDITOR"] = "true"
	if out := h.run("edit", id); !strings.Contains(out, "no changes") {
		t.Fatal(out)
	}
}

func TestManAndCompletion(t *testing.T) {
	h := newHome(t)
	if h.run("man") == "" {
		t.Fatal("empty man")
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		if h.run("completion", sh) == "" {
			t.Fatalf("empty %s", sh)
		}
	}
}

func TestOutsideRepoDefaultsGlobal(t *testing.T) {
	h := newHome(t)
	t.Chdir(t.TempDir())
	h.run("add", "--title", "nogit", "--kind", "gotcha", "--applicability", "a", "--body", "quokka")
	if !strings.Contains(h.run("list", "--scope", "global"), "nogit") {
		t.Fatal("add outside a repo should be global")
	}
	h.run("add", "--project", "other", "--title", "scoped", "--kind", "gotcha", "--applicability", "a", "--body", "quokka")
	out := h.run("search", "quokka")
	if !strings.Contains(out, "nogit") || strings.Contains(out, "scoped") {
		t.Fatalf("search outside a repo must be global only: %s", out)
	}
}

func TestMCPSyncerFailuresAreNotFatal(t *testing.T) {
	h := newHome(t)
	h.run("init")
	os.WriteFile(h.keyPath(), []byte("garbage\n"), 0o600)
	for _, remote := range []string{"file://" + t.TempDir(), "bogus://x"} {
		g, err := parseGlobals([]string{"mcp", "--remote", remote}, h.env)
		if err != nil {
			t.Fatal(err)
		}
		st, err := g.openStore()
		if err != nil {
			t.Fatal(err)
		}
		if sy := g.mcpSyncer(&rt{ctx: t.Context()}, st, slog.New(slog.DiscardHandler)); sy != nil {
			t.Fatalf("%s: want nil syncer", remote)
		}
		st.Close()
	}
}

func TestEditStaleKeepsDraft(t *testing.T) {
	h := newHome(t)
	id := strings.TrimSpace(h.run("add", "--global", "--title", "old", "--kind", "gotcha", "--applicability", "a", "--body", "b"))
	t.Setenv("MUNINN_TEST_EDITOR", h.dbPath()+"|"+id)
	h.env["EDITOR"] = os.Args[0]
	_, errOut, err := run([]string{"edit", id}, h.env)
	if err == nil || !strings.Contains(err.Error(), "memory changed meanwhile; re-run edit") {
		t.Fatalf("want stale error, got %v (stderr %s)", err, errOut)
	}
	_, draft, ok := strings.Cut(strings.TrimSpace(errOut), "draft kept at ")
	if !ok {
		t.Fatalf("no draft path: %s", errOut)
	}
	defer os.Remove(draft)
	if b, err := os.ReadFile(draft); err != nil || !strings.Contains(string(b), "title: mine") {
		t.Fatalf("draft lost: %s %v", b, err)
	}
	if s := h.run("show", id); !strings.Contains(s, "synced meanwhile") {
		t.Fatalf("concurrent update overwritten: %s", s)
	}
}

func TestReidentify(t *testing.T) {
	h := newHome(t)
	first := h.run("reidentify")
	second := h.run("reidentify")
	var a, b, b2, c string
	if _, err := fmt.Sscanf(first, "machine id %s -> %s", &a, &b); err != nil {
		t.Fatalf("%q: %v", first, err)
	}
	if _, err := fmt.Sscanf(second, "machine id %s -> %s", &b2, &c); err != nil {
		t.Fatalf("%q: %v", second, err)
	}
	if a == b || b != b2 || b == c {
		t.Fatalf("ids %s %s %s %s", a, b, b2, c)
	}
}

func TestListConflictsDefaultsToAllScopes(t *testing.T) {
	h := newHome(t)
	h.run("add", "--project", "p1", "--title", "orig", "--kind", "gotcha", "--applicability", "a", "--body", "b")
	st, err := store.Open(h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := st.List(context.Background(), store.ListFilter{})
	m := ms[0]
	m.Version, m.UpdatedBy, m.BaseVersion, m.Title = m.Version+1, "other", 0, "remote edit"
	if _, err := st.ApplyRemote(context.Background(), "other", 1, []store.Op{{Seq: 1, Memory: m}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if out := h.run("list", "--conflicts", "--project", "p2"); !strings.Contains(out, "orig") {
		t.Fatalf("conflict in another project not listed: %q", out)
	}
	if out := h.run("list", "--conflicts", "--scope", "project", "--project", "p2"); strings.Contains(out, "orig") {
		t.Fatalf("explicit scope ignored: %q", out)
	}
}

func TestSyncPrintsCountsOnError(t *testing.T) {
	h := newHome(t)
	h.run("init")
	rd := t.TempDir()
	// Claim first: an unclaimed remote whose only segment is unreadable is refused before pull.
	h.run("sync", "--remote", "file://"+rd)
	h.run("add", "--global", "--title", "t", "--kind", "gotcha", "--applicability", "a", "--body", "b")
	bad := filepath.Join(rd, "ops", "other", fmt.Sprintf("%020d-%020d.jsonl.gz.age", 1, 1))
	os.MkdirAll(filepath.Dir(bad), 0o755)
	os.WriteFile(bad, []byte("garbage"), 0o644)
	out, _, err := run([]string{"sync", "--remote", "file://" + rd}, h.env)
	if err == nil || !strings.Contains(out, "pushed 1") {
		t.Fatalf("want counts and error, got %q, %v", out, err)
	}
}

func TestVersionFlag(t *testing.T) {
	out, _, err := run([]string{"--version"}, map[string]string{"HOME": t.TempDir()})
	if err != nil || strings.TrimSpace(out) != version {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestShowRecords(t *testing.T) {
	h := newHome(t)
	h.run("init")
	id := strings.TrimSpace(h.run("add", "--global", "--title", "T", "--kind", "convention", "--applicability", "a", "--body", "b"))
	h.run("show", id)
	st, err := store.Open(h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if r, _ := st.OwnRecalls(context.Background()); r[id] == 0 {
		t.Fatalf("show not recorded: %v", r)
	}
}

func TestMCPDisabledInsideCondenseAgent(t *testing.T) {
	h := newHome(t)
	h.env["MUNINN_CONDENSE_AGENT"] = "1"
	if _, _, err := run([]string{"mcp"}, h.env); err == nil || err.Error() != "muninn mcp is disabled inside the condense agent" {
		t.Fatalf("err = %v", err)
	}
}

func TestTitleControlCharsNotPrinted(t *testing.T) {
	m := memory.Memory{ID: "id", Kind: memory.KindGotcha, Title: "red\x1b[31m title\nnext\x07"}
	for name, s := range map[string]string{"line": line(m), "plain": plain(m.Title), "oneLine": oneLine(m.Title)} {
		if strings.IndexFunc(s, unicode.IsControl) >= 0 {
			t.Errorf("%s keeps control characters: %q", name, s)
		}
	}
	if got := plain(m.Title); got != "red [31m title next " {
		t.Errorf("plain = %q", got)
	}
}

func TestPlainTextKeepsLayoutDropsEscapes(t *testing.T) {
	got := plainText("line one\n\tindent \x1b[2Jcleared\r\u202eevil\u2066")
	if want := "line one\n\tindent  [2Jcleared  evil "; got != want {
		t.Errorf("plainText = %q, want %q", got, want)
	}
	if got := plain("a\u202eb\u200fc"); got != "a b c" {
		t.Errorf("plain keeps bidi controls: %q", got)
	}
}
