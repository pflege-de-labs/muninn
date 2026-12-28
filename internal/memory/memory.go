// Package memory defines the memory model shared by the store, sync and CLI layers.
package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Kind string

const (
	KindWorkflow         Kind = "workflow"
	KindCorrection       Kind = "correction"
	KindDebuggingPattern Kind = "debugging_pattern"
	KindGotcha           Kind = "gotcha"
	KindConvention       Kind = "convention"
)

var kinds = []Kind{KindWorkflow, KindCorrection, KindDebuggingPattern, KindGotcha, KindConvention}

type Status string

const (
	StatusApproved Status = "approved"
	StatusConflict Status = "conflict"
	StatusArchived Status = "archived"
	// Reserved; not produced yet.
	StatusCandidate Status = "candidate"
	StatusRejected  Status = "rejected"
)

type Source string

const (
	SourceAgent Source = "agent"
	SourceHuman Source = "human"
	// ApproveDraft produces it for distilled lessons.
	SourceDistilled Source = "distilled"
)

type Memory struct {
	ID            string
	Project       string
	Title         string
	Body          string
	Applicability string
	Kind          Kind
	Tags          []string
	Source        Source
	Status        Status
	ConflictOf    string   `json:",omitempty"`
	ArchiveReason string   `json:",omitempty"`
	Keep          bool     `json:",omitempty"`
	Replaces      []string `json:",omitempty"`
	// ReplacedVersions pins each replaced memory's version at proposal time for Approve.
	ReplacedVersions map[string]int64 `json:",omitempty"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Version          int64 // HLC, unix nanos
	BaseVersion      int64 // version this edit was made from, 0 on create
	UpdatedBy        string
	Deleted          bool
}

const (
	maxTitleRunes = 200
	maxBodyBytes  = 16384
)

// ParseKind returns an error listing valid kinds so CLI and MCP callers can show them.
func ParseKind(s string) (Kind, error) {
	for _, k := range kinds {
		if string(k) == s {
			return k, nil
		}
	}
	return "", fmt.Errorf("invalid kind %q: want one of %v", s, kinds)
}

// OKFTagPrefix marks a tag that records where a memory was contributed.
const OKFTagPrefix = "okf:"

func OKFTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if strings.HasPrefix(t, OKFTagPrefix) {
			out = append(out, t)
		}
	}
	return out
}

// HasOKFTag ignores repo case like GitHub and matches up to the slash, so "o/brain" skips "o/brain-old".
func HasOKFTag(tags []string, repo string) bool {
	prefix := ""
	if repo != "" {
		prefix = strings.ToLower(repo) + "/"
	}
	return slices.ContainsFunc(tags, func(t string) bool {
		rest, ok := strings.CutPrefix(t, OKFTagPrefix)
		return ok && strings.HasPrefix(strings.ToLower(rest), prefix)
	})
}

// Purged returns the content-free tombstone that replaces a purged memory in the op log.
func (m Memory) Purged() Memory {
	return Memory{ID: m.ID, ConflictOf: m.ConflictOf, Status: m.Status, CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt, Version: m.Version, BaseVersion: m.BaseVersion, UpdatedBy: m.UpdatedBy, Deleted: true}
}

// Validate checks content fields only; tombstones carry no content and always pass.
func (m Memory) Validate() error {
	if m.Deleted {
		return nil
	}
	if n := utf8.RuneCountInString(m.Title); n < 1 || n > maxTitleRunes {
		return fmt.Errorf("title: must be 1-%d characters, got %d", maxTitleRunes, n)
	}
	if n := len(m.Body); n < 1 || n > maxBodyBytes {
		return fmt.Errorf("body: must be 1-%d bytes, got %d", maxBodyBytes, n)
	}
	if m.Applicability == "" {
		return errors.New("applicability: must not be empty")
	}
	if _, err := ParseKind(string(m.Kind)); err != nil {
		return fmt.Errorf("kind: %w", err)
	}
	return nil
}
