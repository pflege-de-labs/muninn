package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/store"
)

func addSecret(h *home) string {
	return strings.TrimSpace(h.run("add", "--global", "--title", "t", "--kind", "gotcha", "--applicability", "a", "--body", "hunter2secret"))
}

func TestPurgeDryRun(t *testing.T) {
	h := newHome(t)
	id := addSecret(h)
	out := h.run("purge", id)
	if !strings.Contains(out, id) || !strings.Contains(out, "rerun with --yes") {
		t.Fatal(out)
	}
	h.run("show", id)
}

func TestPurgeLocal(t *testing.T) {
	h := newHome(t)
	id := addSecret(h)
	if out := h.run("purge", "--yes", id); !strings.Contains(out, "no remote configured") {
		t.Fatal(out)
	}
	if _, _, err := run([]string{"show", id}, h.env); err == nil {
		t.Fatal("show succeeded after purge")
	}
	db, err := os.ReadFile(h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(db), "hunter2secret") {
		t.Fatal("secret left in db file")
	}
}

func TestPurgeAfterRm(t *testing.T) {
	h := newHome(t)
	id := addSecret(h)
	h.run("rm", id)
	if out := h.run("purge", id); !strings.Contains(out, "(deleted)") {
		t.Fatal(out)
	}
}

func TestPurgeUnknownID(t *testing.T) {
	h := newHome(t)
	_, _, err := run([]string{"purge", "nope"}, h.env)
	if err == nil || !strings.Contains(err.Error(), "muninn sync") {
		t.Fatal(err)
	}
}

func TestTwoHomesPurge(t *testing.T) {
	a, b := newHome(t), newHome(t)
	remote := "file://" + t.TempDir()
	a.run("init")
	key, _ := os.ReadFile(a.keyPath())
	os.MkdirAll(filepath.Dir(b.keyPath()), 0o700)
	os.WriteFile(b.keyPath(), key, 0o600)
	id := addSecret(a)
	a.run("sync", "--remote", remote)
	b.run("sync", "--remote", remote)
	if out := a.run("purge", "--yes", id, "--remote", remote); !strings.Contains(out, "rewrote 1 of") {
		t.Fatal(out)
	}
	b.run("sync", "--remote", remote)
	if _, _, err := run([]string{"show", id}, b.env); err == nil {
		t.Fatal("b still has the memory")
	}
}

func TestPurgeConflictCopyRefused(t *testing.T) {
	h := newHome(t)
	id := addSecret(h)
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
	cps, _ := st.List(context.Background(), store.ListFilter{ConflictOf: id})
	st.Close()
	if len(cps) != 1 {
		t.Fatalf("setup: %d copies", len(cps))
	}
	_, _, err = run([]string{"purge", "--yes", cps[0].ID}, h.env)
	if err == nil || !strings.Contains(err.Error(), "purge "+id) {
		t.Fatal(err)
	}
	h.run("show", id)
	h.run("show", cps[0].ID)
}
