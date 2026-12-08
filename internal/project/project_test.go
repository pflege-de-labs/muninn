package project

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNormalize(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://github.com/Org/Repo.git", "github.com/Org/Repo"},
		{"git@GitHub.com:org/repo.git", "github.com/org/repo"},
		{"ssh://git@host:2222/org/repo", "host/org/repo"},
		{"https://user:tok@host/org/repo", "host/org/repo"},
		{"https://github.com/org/repo/", "github.com/org/repo"},
		{"/srv/git/repo.git", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := Normalize(tt.in); got != tt.want {
			t.Errorf("Normalize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func newRepo(t *testing.T, origin string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	if origin != "" {
		git(t, dir, "remote", "add", "origin", origin)
	}
	return dir
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDetectSubdir(t *testing.T) {
	dir := newRepo(t, "https://github.com/Org/Repo.git")
	sub := filepath.Join(dir, "sub", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Detect(context.Background(), sub); got != "github.com/Org/Repo" {
		t.Errorf("Detect = %q, want github.com/Org/Repo", got)
	}
}

func TestDetectNoOrigin(t *testing.T) {
	dir := newRepo(t, "")
	if got := Detect(context.Background(), dir); got != realPath(t, dir) {
		t.Errorf("Detect = %q, want toplevel %q", got, realPath(t, dir))
	}
}

func TestDetectNoGit(t *testing.T) {
	// Ceiling stops git from finding an enclosing repo above the temp dir.
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	if got := Detect(context.Background(), dir); got != "" {
		t.Errorf("Detect outside repo = %q, want empty", got)
	}
	t.Run("git missing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if got := Detect(context.Background(), dir); got != "" {
			t.Errorf("Detect without git = %q, want empty", got)
		}
	})
}
