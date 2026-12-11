package main

import (
	"errors"
	"fmt"
)

type PurgeCmd struct {
	IDs []string `arg:"" name:"id" help:"Memory ids."`
	Yes bool     `help:"Purge now. Without it, only list what goes."`
}

const purgeWarnings = "other machines remove it at their next sync; upgrade muninn on every machine first\n" +
	"S3 object versions, folder-sync history and backups keep old copies: delete them there\n"

func (c *PurgeCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	rows, unknown, err := st.PurgeTargets(r.ctx, c.IDs)
	if err != nil {
		return err
	}
	if len(unknown) > 0 {
		return fmt.Errorf("unknown id %s: run muninn sync first", unknown[0])
	}
	if !c.Yes {
		for _, m := range rows {
			suffix := ""
			if m.Deleted {
				suffix = " (deleted)"
			}
			fmt.Fprintln(r.out, line(m)+suffix)
		}
		fmt.Fprint(r.out, purgeWarnings)
		fmt.Fprintln(r.out, "rerun with --yes to purge")
		return nil
	}
	if g.Remote == "" {
		res, err := st.Purge(r.ctx, c.IDs)
		if err != nil {
			return err
		}
		fmt.Fprintf(r.out, "purged %d rows; no remote configured\n", res.Rows)
		fmt.Fprint(r.out, purgeWarnings)
		return nil
	}
	sy, err := g.newSyncer(r, st)
	if err != nil {
		return err
	}
	res, err := sy.Purge(r.ctx, c.IDs)
	if res.Skipped {
		return errors.New("a sync is running; retry when it is done")
	}
	fmt.Fprintf(r.out, "purged %d rows; rewrote %d of %d segments\n", res.Rows, res.Rewritten, res.Scanned)
	if err != nil {
		return fmt.Errorf("rerun muninn purge --yes to finish: %w", err)
	}
	fmt.Fprint(r.out, purgeWarnings)
	return nil
}
