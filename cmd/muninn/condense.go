package main

import (
	"errors"
	"fmt"
	"time"
)

type CondenseCmd struct {
	DryRun bool `help:"Show what would be archived. Syncs, but archives nothing."`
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
		return nil
	}
	fmt.Fprintf(r.out, "archived %d memories\n", n)
	if n > 0 {
		return sync()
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
