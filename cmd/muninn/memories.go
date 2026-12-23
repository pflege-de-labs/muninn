package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode"

	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
	"go.yaml.in/yaml/v3"
)

func (g *Globals) printJSON(r *rt, v any) error {
	enc := json.NewEncoder(r.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func line(m memory.Memory) string {
	scope := m.Project
	if scope == "" {
		scope = "global"
	}
	return fmt.Sprintf("%s  %-17s %s  [%s]", m.ID, m.Kind, plain(m.Title), scope)
}

// plain turns control and bidi characters into spaces, so synced text cannot drive the terminal or reorder what it shows.
func plain(s string) string { return scrub(s, "") }

// plainText is plain for multi-line text such as a body: it keeps newlines and tabs.
func plainText(s string) string { return scrub(s, "\n\t") }

func scrub(s, keep string) string {
	return strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) && !strings.ContainsRune(keep, r) {
			return ' '
		}
		return r
	}, s)
}

// scopes: current project plus global; outside a repo, global only.
func (g *Globals) scopes(r *rt) []string {
	if p := g.projectID(r); p != "" {
		return []string{p, ""}
	}
	return []string{""}
}

type SearchCmd struct {
	Terms []string `arg:"" help:"Search terms."`
	Limit int      `default:"5" help:"Max results (50)."`
}

func (c *SearchCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	hits, err := st.Search(r.ctx, store.SearchQuery{Text: strings.Join(c.Terms, " "), Projects: g.scopes(r), Limit: c.Limit})
	if err != nil {
		return err
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	_ = st.Recall(r.ctx, ids...) // best effort: a failed recall must not fail the search
	if g.JSON {
		return g.printJSON(r, hits)
	}
	for _, h := range hits {
		fmt.Fprintf(r.out, "%s\n    %s\n", line(h.Memory), h.Snippet)
	}
	return nil
}

type ListCmd struct {
	Scope     *string `enum:"project,global,all" help:"project (default), global or all; all by default with --conflicts."`
	Conflicts bool    `help:"Only open conflict copies."`
	Archived  bool    `help:"Only archived memories, with their reason."`
}

func (c *ListCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	f := store.ListFilter{Conflicts: c.Conflicts}
	if c.Archived {
		f.Status = memory.StatusArchived
	}
	scope := "project"
	if c.Conflicts {
		scope = "all" // conflicts need the user's attention wherever they are
	}
	if c.Scope != nil {
		scope = *c.Scope
	}
	switch scope {
	case "project":
		f.Projects = []string{g.projectID(r)} // outside a repo this lists global memories
	case "global":
		f.Projects = []string{""}
	}
	ms, err := st.List(r.ctx, f)
	if err != nil {
		return err
	}
	if g.JSON {
		return g.printJSON(r, ms)
	}
	for _, m := range ms {
		fmt.Fprintln(r.out, line(m))
		if c.Archived {
			fmt.Fprintln(r.out, "    "+plain(m.ArchiveReason))
		}
	}
	return nil
}

type ShowCmd struct {
	ID string `arg:""`
}

func (c *ShowCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Get(r.ctx, c.ID)
	if err != nil {
		return err
	}
	_ = st.Recall(r.ctx, m.ID) // best effort: a failed recall must not fail show
	conflicts, err := st.List(r.ctx, store.ListFilter{ConflictOf: m.ID})
	if err != nil {
		return err
	}
	if g.JSON {
		return g.printJSON(r, map[string]any{"memory": m, "conflicts": conflicts})
	}
	fmt.Fprintf(r.out, "%s\napplicability: %s\ntags: %s\nsource: %s  status: %s  updated: %s\n\n%s\n",
		line(m), plain(m.Applicability), plain(strings.Join(m.Tags, ", ")), m.Source, m.Status, m.UpdatedAt.Format("2006-01-02 15:04"), plainText(m.Body))
	for _, c := range conflicts {
		fmt.Fprintf(r.out, "\nOPEN CONFLICT %s (resolve with `muninn resolve %s`)\n%s\n", c.ID, c.ID, plainText(c.Body))
	}
	return nil
}

type AddCmd struct {
	Title         string   `required:""`
	Kind          string   `required:"" help:"workflow, correction, debugging_pattern, gotcha or convention."`
	Applicability string   `required:"" help:"When this memory applies."`
	Tag           []string `help:"Tag (repeatable)."`
	Global        bool     `help:"Not tied to the current project."`
	Body          string   `help:"Body; read from stdin if omitted."`
}

func (c *AddCmd) Run(g *Globals, r *rt) error {
	kind, err := memory.ParseKind(c.Kind)
	if err != nil {
		return err
	}
	proj := ""
	if !c.Global {
		proj = g.projectID(r) // empty outside a repo: falls back to global
	}
	body := c.Body
	if body == "" {
		b, err := io.ReadAll(r.in)
		if err != nil {
			return err
		}
		body = strings.TrimSpace(string(b))
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Create(r.ctx, store.NewMemory{Project: proj, Title: c.Title, Body: body, Applicability: c.Applicability,
		Kind: kind, Tags: c.Tag, Source: memory.SourceHuman})
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, m.ID)
	return nil
}

type RmCmd struct {
	ID string `arg:""`
}

func (c *RmCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Delete(r.ctx, c.ID)
}

type ResolveCmd struct {
	CopyID string `arg:"" help:"Conflict copy id."`
}

func (c *ResolveCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Resolve(r.ctx, c.CopyID)
	if err != nil {
		return err
	}
	fmt.Fprintf(r.out, "resolved: %s now has the copy's content\n", m.ID)
	return nil
}

type EditCmd struct {
	ID string `arg:""`
}

type frontMatter struct {
	Title         string   `yaml:"title"`
	Kind          string   `yaml:"kind"`
	Applicability string   `yaml:"applicability"`
	Tags          []string `yaml:"tags"`
}

func renderEdit(m memory.Memory) ([]byte, error) {
	fm, err := yaml.Marshal(frontMatter{m.Title, string(m.Kind), m.Applicability, m.Tags})
	if err != nil {
		return nil, err
	}
	return []byte("---\n" + string(fm) + "---\n" + m.Body + "\n"), nil
}

func parseEdit(b []byte) (frontMatter, string, error) {
	var fm frontMatter
	rest, ok := strings.CutPrefix(string(b), "---\n")
	if !ok {
		return fm, "", errors.New("missing front matter: file must start with ---")
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		head, ok = strings.CutSuffix(rest, "\n---")
		if !ok && !strings.HasPrefix(rest, "---\n") {
			return fm, "", errors.New("unterminated front matter: missing closing ---")
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader([]byte(head)))
	dec.KnownFields(true)
	if err := dec.Decode(&fm); err != nil && !errors.Is(err, io.EOF) {
		return fm, "", err
	}
	return fm, strings.TrimSpace(body), nil
}

func (c *EditCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	m, err := st.Get(r.ctx, c.ID)
	if err != nil {
		return err
	}
	orig, err := renderEdit(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "muninn-*.md")
	if err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	path := tmp.Name()
	if err := os.WriteFile(path, orig, 0o600); err != nil {
		return err
	}
	editor := r.env("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	// #nosec G204 -- running the user's own $EDITOR is the feature
	cmd := exec.CommandContext(r.ctx, "sh", "-c", editor+` "$@"`, "sh", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, r.err, r.err
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("editor: %w (draft kept at %s)", err, path)
	}
	edited, err := os.ReadFile(path) // #nosec G304 -- path is the temp file created above
	if err != nil {
		return err
	}
	if bytes.Equal(edited, orig) {
		_ = os.Remove(path) // best-effort temp cleanup
		fmt.Fprintln(r.out, "no changes")
		return nil
	}
	fm, body, err := parseEdit(edited)
	var kind memory.Kind
	if err == nil {
		kind, err = memory.ParseKind(fm.Kind)
	}
	if err == nil {
		_, err = st.Update(r.ctx, m.ID, store.Patch{Title: &fm.Title, Body: &body, Applicability: &fm.Applicability, Kind: &kind,
			Tags: &fm.Tags, IfVersion: m.Version})
	}
	if errors.Is(err, store.ErrStale) {
		err = errors.New("memory changed meanwhile; re-run edit")
	}
	if err != nil {
		fmt.Fprintf(r.err, "edit not saved, draft kept at %s\n", path)
		return err
	}
	_ = os.Remove(path) // best-effort temp cleanup
	fmt.Fprintf(r.out, "updated %s\n", m.ID)
	return nil
}
