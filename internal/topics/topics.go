// Package topics groups related memories across projects.
package topics

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pflege-de-labs/muninn/internal/condense"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const (
	defaultLimit = 20
	maxRelated   = 11
)

type Options struct {
	Limit int // 0 means 20
	All   bool
	Repo  string
}

type Group struct {
	Label    string
	Memories []memory.Memory
	Projects int
	From, To time.Time
}

// Topic is the JSON form of a Group, shared by the CLI and the MCP tool.
type Topic struct {
	Label    string        `json:"label"`
	Count    int           `json:"count"`
	Projects int           `json:"projects"`
	From     time.Time     `json:"from"`
	To       time.Time     `json:"to"`
	Memories []TopicMemory `json:"memories"`
}

type TopicMemory struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Kind    string   `json:"kind"`
	Project string   `json:"project"`
	Tags    []string `json:"tags"`
}

// Topics never returns nil slices, so JSON shows [] and not null.
func Topics(groups []Group) []Topic {
	out := make([]Topic, len(groups))
	for i, g := range groups {
		ms := make([]TopicMemory, len(g.Memories))
		for j, m := range g.Memories {
			ms[j] = TopicMemory{ID: m.ID, Title: m.Title, Kind: string(m.Kind), Project: m.Project, Tags: append([]string{}, m.Tags...)}
		}
		out[i] = Topic{Label: g.Label, Count: len(ms), Projects: g.Projects, From: g.From, To: g.To, Memories: ms}
	}
	return out
}

// CheckRepo rejects a malformed filter, which would otherwise silently hide nothing.
func CheckRepo(repo string) error {
	owner, name, ok := strings.Cut(repo, "/")
	if repo == "" || ok && owner != "" && name != "" && !strings.Contains(name, "/") {
		return nil
	}
	return fmt.Errorf("invalid repo %q: want <owner>/<repo>", repo)
}

// Groups ranks topics by memory count, then projects, then time span.
func Groups(ctx context.Context, st *store.Store, o Options) ([]Group, error) {
	all, err := st.List(ctx, store.ListFilter{})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all, func(a, b memory.Memory) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	// tagging a member of a pending merge would make Approve refuse it for good
	skip, err := st.PendingReplaced(ctx)
	if err != nil {
		return nil, err
	}
	// hidden memories are neither seeds nor members
	for _, m := range all {
		if !o.All && memory.HasOKFTag(m.Tags, o.Repo) {
			skip[m.ID] = true
		}
	}
	var out []Group
	for _, m := range all {
		if skip[m.ID] {
			continue
		}
		hits, err := condense.Related(ctx, st, m, true, func(id string) bool { return skip[id] }, maxRelated)
		if err != nil {
			return nil, err
		}
		if len(hits) == 0 {
			continue
		}
		ms := append([]memory.Memory{m}, hits...)
		for _, c := range ms {
			skip[c.ID] = true
		}
		out = append(out, group(ms))
	}
	slices.SortFunc(out, func(a, b Group) int {
		return cmp.Or(
			cmp.Compare(len(b.Memories), len(a.Memories)),
			cmp.Compare(b.Projects, a.Projects),
			cmp.Compare(b.To.Sub(b.From), a.To.Sub(a.From)),
			strings.Compare(a.Label, b.Label),
		)
	})
	limit := o.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	return out[:min(len(out), limit)], nil
}

func group(ms []memory.Memory) Group {
	g := Group{Label: label(ms), Memories: ms, From: ms[0].CreatedAt, To: ms[0].CreatedAt}
	projects := map[string]bool{}
	for _, m := range ms {
		projects[m.Project] = true
		if m.CreatedAt.Before(g.From) {
			g.From = m.CreatedAt
		}
		if m.CreatedAt.After(g.To) {
			g.To = m.CreatedAt
		}
	}
	g.Projects = len(projects)
	return g
}

// label joins with "-" because Claude Code splits prompt arguments at spaces.
func label(ms []memory.Memory) string {
	count := map[string]int{}
	for _, m := range ms {
		text := m.Title
		for _, t := range m.Tags {
			// repo names would dominate the label of contributed memories
			if !strings.HasPrefix(t, memory.OKFTagPrefix) {
				text += " " + t
			}
		}
		for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if utf8.RuneCountInString(w) >= 3 && !condense.IsStopword(w) {
				count[w]++
			}
		}
	}
	words := make([]string, 0, len(count))
	for w := range count {
		words = append(words, w)
	}
	slices.SortFunc(words, func(a, b string) int {
		return cmp.Or(cmp.Compare(count[b], count[a]), strings.Compare(a, b))
	})
	return strings.Join(words[:min(len(words), 3)], "-")
}
