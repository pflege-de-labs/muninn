package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/pflege-de-labs/muninn/internal/condense"
	"github.com/pflege-de-labs/muninn/internal/store"
)

type CondenseCmd struct {
	DryRun      bool `help:"Show what would be archived or merged. Syncs, but changes nothing."`
	MaxClusters int  `default:"20" help:"Most groups of overlapping memories to send to the condense-agent."`
}

func (c *CondenseCmd) Run(g *Globals, r *rt) error {
	if g.ArchiveAfter <= 0 {
		return errors.New("archive-after must be greater than 0")
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	sync := func() error {
		if g.Remote == "" {
			return nil
		}
		sy, err := g.newSyncer(r, st)
		if err != nil {
			return err
		}
		res, err := sy.Sync(r.ctx)
		if res.Skipped {
			return errors.New("a sync is running; retry when it is done")
		}
		return err
	}
	if err := sync(); err != nil {
		return err
	}
	before := time.Now().Add(-g.ArchiveAfter)
	stale, err := st.Stale(r.ctx, before)
	if err != nil {
		return err
	}
	n := 0
	for _, m := range stale {
		seen, err := st.LastSeen(r.ctx, m.ID)
		if err != nil {
			return err
		}
		reason := "not recalled since " + seen.UTC().Format("2006-01-02")
		prefix := "would archive "
		if !c.DryRun {
			_, archived, err := st.ArchiveStale(r.ctx, m.ID, reason, before)
			if err != nil {
				return err
			}
			if !archived {
				continue
			}
			prefix = ""
		}
		n++
		fmt.Fprintf(r.out, "%s%s\n    %s\n    restore with: muninn restore %s\n", prefix, line(m), reason, m.ID)
	}
	if c.DryRun {
		fmt.Fprintf(r.out, "would archive %d memories\n", n)
	} else {
		fmt.Fprintf(r.out, "archived %d memories\n", n)
	}
	if g.CondenseAgent == "" {
		fmt.Fprintln(r.out, "no condense-agent configured: only stale memories were archived")
	} else {
		rep, err := condense.Run(r.ctx, st, condense.Options{Agent: g.CondenseAgent, MaxClusters: c.MaxClusters, DryRun: c.DryRun})
		if err != nil {
			return err
		}
		if err := c.report(r, st, rep); err != nil {
			return err
		}
		n += len(rep.Archived)
		if !c.DryRun {
			n += len(rep.Candidates)
		}
	}
	if n > 0 && !c.DryRun {
		return sync()
	}
	return nil
}

func (c *CondenseCmd) report(r *rt, st *store.Store, rep condense.Report) error {
	verb := ""
	if c.DryRun {
		verb = "would "
	}
	for _, m := range rep.Candidates {
		id := ""
		if m.ID != "" { // dry-run proposals are unsaved
			id = m.ID + "  "
		}
		fmt.Fprintf(r.out, "%spropose %s%s\n", verb, id, plain(m.Title))
		for _, id := range m.Replaces {
			title := id // a replaced row can vanish to a concurrent sync; the report must still print
			if o, err := st.Get(r.ctx, id); err == nil {
				title = o.Title
			}
			fmt.Fprintf(r.out, "    replaces %s\n", plain(title))
		}
	}
	for _, a := range rep.Archived {
		fmt.Fprintf(r.out, "%sarchive %s\n    %s\n    restore with: muninn restore %s\n", verb, a.ID, plain(a.Reason), a.ID)
	}
	for _, err := range rep.Skipped {
		fmt.Fprintf(r.out, "skipped a group: %v\n", err)
	}
	if len(rep.Candidates) > 0 && !c.DryRun {
		fmt.Fprintln(r.out, "review proposals with: muninn review")
	}
	return nil
}

type RestoreCmd struct {
	ID string `arg:""`
}

func (c *RestoreCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Restore(r.ctx, c.ID)
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, "restored "+line(m))
	return nil
}
