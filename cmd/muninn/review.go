package main

import (
	"errors"
	"fmt"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

type ReviewCmd struct{}

func (c *ReviewCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cs, err := st.List(r.ctx, store.ListFilter{Status: memory.StatusCandidate})
	if err != nil {
		return err
	}
	if len(cs) == 0 {
		fmt.Fprintln(r.out, "no proposals")
		return nil
	}
	for _, m := range cs {
		fmt.Fprintln(r.out, line(m))
		for _, id := range m.Replaces {
			o, err := st.Get(r.ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				fmt.Fprintf(r.out, "    replaces %s (deleted)\n", id)
				continue
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(r.out, "    replaces %s\n", line(o))
		}
		fmt.Fprintf(r.out, "    inspect with: muninn show %s\n", m.ID)
	}
	fmt.Fprintln(r.out, "approve with: muninn approve <id>, reject with: muninn reject <id>")
	return nil
}

type ApproveCmd struct {
	ID string `arg:""`
}

func (c *ApproveCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Approve(r.ctx, c.ID)
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, "approved "+line(m))
	return nil
}

type RejectCmd struct {
	ID string `arg:""`
}

func (c *RejectCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Reject(r.ctx, c.ID); err != nil {
		return err
	}
	fmt.Fprintln(r.out, "rejected "+c.ID)
	return nil
}
