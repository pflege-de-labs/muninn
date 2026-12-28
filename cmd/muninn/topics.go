package main

import (
	"fmt"
	"strings"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/topics"
)

type TopicsCmd struct {
	Limit int    `default:"20" help:"Max groups."`
	All   bool   `help:"Include memories already contributed, and show their okf tags."`
	Repo  string `help:"Only leave out memories contributed to <owner>/<repo>. No effect with --all."`
}

func (c *TopicsCmd) Run(g *Globals, r *rt) error {
	if err := topics.CheckRepo(c.Repo); err != nil {
		return err
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	groups, err := topics.Groups(r.ctx, st, topics.Options{Limit: c.Limit, All: c.All, Repo: c.Repo})
	if err != nil {
		return err
	}
	if g.JSON {
		return g.printJSON(r, map[string]any{"topics": topics.Topics(groups)})
	}
	if len(groups) == 0 {
		fmt.Fprintln(r.out, "no topics: no two visible memories share enough words (offered memories are hidden, see --all)")
		return nil
	}
	for _, gr := range groups {
		projects := "projects"
		if gr.Projects == 1 {
			projects = "project"
		}
		fmt.Fprintf(r.out, "%s  %d memories, %d %s, %s to %s\n",
			plain(gr.Label), len(gr.Memories), gr.Projects, projects, gr.From.Format("2006-01"), gr.To.Format("2006-01"))
		for _, m := range gr.Memories {
			proj := m.Project
			if proj == "" {
				proj = "global"
			}
			tags := ""
			if okf := memory.OKFTags(m.Tags); c.All && len(okf) > 0 {
				tags = "  " + plain(strings.Join(okf, ", "))
			}
			fmt.Fprintf(r.out, "  %s  %s  %s  %s%s\n", m.ID, m.Kind, plain(proj), plain(m.Title), tags)
		}
	}
	return nil
}
