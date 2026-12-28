package main

import (
	"fmt"

	"github.com/pflege-de-labs/muninn/internal/distill"
)

type DistillCmd struct {
	DryRun      bool `help:"Show the drafts. Changes nothing."`
	MaxSessions int  `default:"10" help:"Most sessions to send to the condense-agent."`
}

func (c *DistillCmd) Run(g *Globals, r *rt) error {
	if g.CondenseAgent == "" {
		fmt.Fprintln(r.out, "condense-agent is not configured; set it to run muninn distill")
		return nil
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := distill.Run(r.ctx, st, distill.Options{Agent: g.CondenseAgent, MaxSessions: c.MaxSessions, DryRun: c.DryRun})
	// the report covers what was committed before an error, so print it first
	for _, d := range rep.Drafts {
		if c.DryRun {
			printDraft(r.out, d, "")
		} else {
			fmt.Fprintf(r.out, "draft %s  %s\n", d.ID, plain(d.Title))
		}
	}
	for _, id := range rep.Lost {
		fmt.Fprintf(r.out, "lost session %s: the transcript is gone\n", plain(id))
	}
	for _, id := range rep.Cut {
		fmt.Fprintf(r.out, "cut session %s: the transcript was too long, so only a part was read\n", plain(id))
	}
	for _, e := range rep.Skipped {
		fmt.Fprintf(r.out, "skipped: %s\n", plain(e.Error()))
	}
	if rep.Running > 0 {
		fmt.Fprintf(r.out, "running sessions skipped: %d (distilled once they end or idle for 30 minutes)\n", rep.Running)
	}
	if err != nil {
		return err
	}
	verb := "created"
	if c.DryRun {
		verb = "would create"
	}
	fmt.Fprintf(r.out, "%s %d drafts from %d sessions\n", verb, len(rep.Drafts), len(rep.Done))
	if len(rep.Drafts) > 0 && !c.DryRun {
		fmt.Fprintln(r.out, "review drafts with: muninn review")
	}
	return nil
}
