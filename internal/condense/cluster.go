// Package condense finds overlapping memories and merges them via an external agent.
package condense

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const clusterSize = 6

// Clusters groups overlapping approved memories, never across projects, at most max clusters.
func Clusters(ctx context.Context, st *store.Store, max int) ([][]memory.Memory, error) {
	all, err := st.List(ctx, store.ListFilter{})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all, func(a, b memory.Memory) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	pending, err := st.PendingReplaced(ctx)
	if err != nil {
		return nil, err
	}
	rejected, err := st.RejectedSets(ctx)
	if err != nil {
		return nil, err
	}
	assigned := map[string]bool{}
	var out [][]memory.Memory
	for _, m := range all {
		if len(out) >= max {
			break
		}
		if assigned[m.ID] || pending[m.ID] {
			continue
		}
		hits, err := related(ctx, st, m, func(id string) bool { return assigned[id] || pending[id] })
		if err != nil {
			return nil, err
		}
		cl := append([]memory.Memory{m}, hits...)
		if len(cl) < 2 {
			continue
		}
		set := make([]string, len(cl))
		for i, c := range cl {
			set[i] = c.ID
		}
		slices.Sort(set)
		if slices.ContainsFunc(rejected, func(r []string) bool { return slices.Equal(r, set) }) {
			continue
		}
		for _, c := range cl {
			assigned[c.ID] = true
		}
		out = append(out, cl)
	}
	return out, nil
}

// related ranks same-project memories by distinct title/tag words shared with m (needs 2+).
// Search ANDs all words and only falls back to OR when nothing matches, so a full title finds just itself.
func related(ctx context.Context, st *store.Store, m memory.Memory, skip func(string) bool) ([]memory.Memory, error) {
	words := strings.FieldsFunc(strings.ToLower(m.Title+" "+strings.Join(m.Tags, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	slices.Sort(words)
	words = slices.Compact(words)
	score := map[string]int{}
	byID := map[string]memory.Memory{}
	for _, w := range words {
		if len(w) < 3 {
			continue
		}
		hits, err := st.Search(ctx, store.SearchQuery{Text: w, Projects: []string{m.Project}, Limit: 50})
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if h.Project == m.Project && h.ID != m.ID && !skip(h.ID) {
				score[h.ID]++
				byID[h.ID] = h.Memory
			}
		}
	}
	var out []memory.Memory
	for id, n := range score {
		if n >= 2 {
			out = append(out, byID[id])
		}
	}
	slices.SortFunc(out, func(a, b memory.Memory) int {
		if c := score[b.ID] - score[a.ID]; c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out[:min(len(out), clusterSize-1)], nil
}
