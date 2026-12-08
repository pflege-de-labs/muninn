package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	if !strings.Contains(out, "claude mcp add muninn -- muninn mcp") {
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
