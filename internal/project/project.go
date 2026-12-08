// Package project derives the project id that scopes memories to a git repository.
package project

import (
	"context"
	"net/url"
	"os/exec"
	"strings"
)

// Normalize maps a git remote URL to host/path so all clones of a repo share one id.
// It returns "" when the URL has no host or path.
func Normalize(remoteURL string) string {
	s := strings.TrimSpace(remoteURL)
	var host, path string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else {
		// scp-style: [user@]host:path
		rest := s[strings.LastIndex(s, "@")+1:]
		var ok bool
		if host, path, ok = strings.Cut(rest, ":"); !ok {
			return ""
		}
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || path == "" {
		return ""
	}
	return strings.ToLower(host) + "/" + path
}

// Detect returns the normalized origin of the repo containing dir, falling back to
// the repo toplevel without origin, and "" outside a repo (or without git).
func Detect(ctx context.Context, dir string) string {
	top := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if top == "" {
		return ""
	}
	if id := Normalize(gitOutput(ctx, dir, "remote", "get-url", "origin")); id != "" {
		return id
	}
	return top
}

func gitOutput(ctx context.Context, dir string, args ...string) string {
	// #nosec G204 -- fixed git binary; args come from callers inside this package
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
