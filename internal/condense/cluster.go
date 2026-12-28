// Package condense finds overlapping memories and merges them via an external agent.
package condense

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const clusterSize = 6

// stopwords carry no topic, so a shared one must not count as overlap.
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for not with from this that are was use when into via does has have its can will all any but you your our out set`) {
		stopwords[w] = true
	}
}

// IsStopword lets topic labels skip the same words.
func IsStopword(w string) bool { return stopwords[w] }

// signature changes when any member changes, so an edited cluster is proposed again.
func signature(cl []memory.Memory) string {
	s := make([]string, len(cl))
	for i, m := range cl {
		s[i] = m.ID + ":" + strconv.FormatInt(m.Version, 10)
	}
	slices.Sort(s)
	return strings.Join(s, ",")
}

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
	untouched, err := st.UntouchedClusters(ctx)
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
		hits, err := Related(ctx, st, m, false, func(id string) bool { return assigned[id] || pending[id] }, clusterSize-1)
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
		if slices.ContainsFunc(rejected, func(r []string) bool { return slices.Equal(r, set) }) || slices.Contains(untouched, signature(cl)) {
			continue
		}
		for _, c := range cl {
			assigned[c.ID] = true
		}
		out = append(out, cl)
	}
	return out, nil
}

// Related ranks memories (same project unless crossProject) by how many of m's distinct title and tag words match them (needs 2+); matches come from title, tags and body.
// Search ANDs all words and only falls back to OR when nothing matches, so a full title finds just itself.
func Related(ctx context.Context, st *store.Store, m memory.Memory, crossProject bool, skip func(id string) bool, max int) ([]memory.Memory, error) {
	projects := []string{m.Project}
	if crossProject {
		projects = nil
	}
	// okf tags name a repo, so their words would relate everything offered to it
	tags := slices.DeleteFunc(slices.Clone(m.Tags), func(t string) bool { return strings.HasPrefix(t, memory.OKFTagPrefix) })
	words := strings.FieldsFunc(strings.ToLower(m.Title+" "+strings.Join(tags, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	slices.Sort(words)
	words = slices.Compact(words)
	score := map[string]int{}
	byID := map[string]memory.Memory{}
	for _, w := range words {
		if len(w) < 3 || stopwords[w] {
			continue
		}
		// shortcut: one search per word with Search's 50-hit cap, a common word can miss rows, switch to a token index if clusters look wrong
		hits, err := st.Search(ctx, store.SearchQuery{Text: w, Projects: projects, Limit: 50})
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if (crossProject || h.Project == m.Project) && h.ID != m.ID && !skip(h.ID) {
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
	return out[:min(len(out), max)], nil
}
