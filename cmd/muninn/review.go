package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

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
	drafts, err := st.Drafts(r.ctx, store.DraftPending)
	if err != nil {
		return err
	}
	if len(cs) == 0 && len(drafts) == 0 {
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
	for _, d := range drafts {
		from := "unknown"
		s, err := st.Session(r.ctx, d.SessionID)
		switch {
		case err == nil:
			from = s.FirstSeen.Format("2006-01-02")
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
		printDraft(r.out, d, from)
	}
	fmt.Fprintln(r.out, "approve with: muninn approve <id>, reject with: muninn reject <id>")
	return nil
}

// printDraft prints every field approve stores; from is empty for an unsaved draft.
func printDraft(w io.Writer, d store.Draft, from string) {
	id := d.ID
	if id == "" {
		id = "would create"
	}
	fmt.Fprintln(w, line(memory.Memory{ID: id, Kind: d.Kind, Title: d.Title, Project: d.Project}))
	if from != "" {
		fmt.Fprintf(w, "    from session %s\n", from)
	}
	fmt.Fprintf(w, "    applies: %s\n", plain(d.Applicability))
	if len(d.Tags) > 0 {
		fmt.Fprintf(w, "    tags: %s\n", plain(strings.Join(d.Tags, ", ")))
	}
	// show cannot read drafts, so the body is printed here
	fmt.Fprintf(w, "    %s\n", strings.ReplaceAll(plainText(d.Body), "\n", "\n    "))
}

// isDraft picks between the draft and the merge proposal path of approve and reject.
func isDraft(r *rt, st *store.Store, id string) (bool, error) {
	d, err := st.GetDraft(r.ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err == nil && d.State != store.DraftPending {
		err = fmt.Errorf("draft %s is already %s", id, d.State)
	}
	return err == nil, err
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
	draft, err := isDraft(r, st, c.ID)
	if err != nil {
		return err
	}
	approve := st.Approve
	if draft {
		approve = st.ApproveDraft
	}
	m, err := approve(r.ctx, c.ID)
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
	draft, err := isDraft(r, st, c.ID)
	if err != nil {
		return err
	}
	reject := st.Reject
	if draft {
		reject = st.RejectDraft
	}
	if err := reject(r.ctx, c.ID); err != nil {
		return err
	}
	fmt.Fprintln(r.out, "rejected "+c.ID)
	return nil
}
