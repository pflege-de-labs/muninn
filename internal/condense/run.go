package condense

import (
	"context"
	"fmt"
	"slices"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

type Options struct {
	Agent       string
	MaxClusters int
	DryRun      bool
}

type Report struct {
	Candidates []memory.Memory
	Archived   []Archive
	Skipped    []error
}

// Run asks the agent about each cluster and stores its merges as candidates and its archives as archived memories.
func Run(ctx context.Context, st *store.Store, o Options) (Report, error) {
	var rep Report
	rejected, err := st.RejectedSets(ctx)
	if err != nil {
		return rep, err
	}
	clusters, err := Clusters(ctx, st, o.MaxClusters)
	if err != nil {
		return rep, err
	}
	for _, cl := range clusters {
		p, err := Ask(ctx, o.Agent, cl)
		if err == nil {
			err = Check(p, cl)
		}
		if err != nil {
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			rep.Skipped = append(rep.Skipped, err)
			continue
		}
		byID := map[string]memory.Memory{}
		for _, m := range cl {
			byID[m.ID] = m
		}
		proposed := 0
		for _, mg := range p.Merge {
			if slices.ContainsFunc(rejected, func(r []string) bool { return slices.Equal(r, sorted(mg.Replaces)) }) {
				continue
			}
			proposed++
			kind, _ := memory.ParseKind(mg.Kind) // Check validated it
			// added here because the agent can drop them, which would offer the memory again
			tags := slices.Clone(mg.Tags)
			for _, id := range mg.Replaces {
				for _, t := range memory.OKFTags(byID[id].Tags) {
					if !slices.Contains(tags, t) {
						tags = append(tags, t)
					}
				}
			}
			n := store.NewMemory{Project: cl[0].Project, Title: mg.Title, Body: mg.Body, Applicability: mg.Applicability, Kind: kind, Tags: tags, Source: memory.SourceDistilled}
			var c memory.Memory
			if o.DryRun {
				c = memory.Memory{Project: n.Project, Title: n.Title, Body: n.Body, Applicability: n.Applicability, Kind: n.Kind, Tags: n.Tags, Source: n.Source, Status: memory.StatusCandidate, Replaces: mg.Replaces}
			} else if c, err = st.CreateCandidate(ctx, n, mg.Replaces); err != nil {
				if ctx.Err() != nil {
					return rep, ctx.Err()
				}
				rep.Skipped = append(rep.Skipped, fmt.Errorf("merge %q: %w", mg.Title, err))
				continue
			}
			rep.Candidates = append(rep.Candidates, c)
		}
		for _, a := range p.Archive {
			if byID[a.ID].Keep {
				continue
			}
			proposed++
			if !o.DryRun {
				_, ok, err := st.ArchiveUnlessKept(ctx, a.ID, a.Reason)
				if err != nil {
					rep.Skipped = append(rep.Skipped, fmt.Errorf("archive %s: %w", a.ID, err))
					continue
				}
				if !ok {
					proposed--
					continue
				}
			}
			rep.Archived = append(rep.Archived, a)
		}
		// a cluster that changed nothing is not sent again until one of its memories changes
		if !o.DryRun && proposed == 0 {
			if err := st.MarkUntouched(ctx, signature(cl)); err != nil {
				return rep, err
			}
		}
	}
	return rep, nil
}

func sorted(ids []string) []string {
	s := slices.Clone(ids)
	slices.Sort(s)
	return s
}
