// Package mcpserver exposes the memory store as MCP tools for agents.
package mcpserver

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
	"github.com/pflege-de-labs/muninn/internal/topics"
)

//go:embed okf_contribute.md
var contributeGuide string

type searchIn struct {
	Query   string `json:"query" jsonschema:"search terms"`
	Kind    string `json:"kind,omitempty" jsonschema:"filter: workflow, correction, debugging_pattern, gotcha or convention"`
	Project string `json:"project,omitempty" jsonschema:"project to search (default: current project); global memories are always included"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max results (default 5, max 50)"`
}

type hit struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Kind          string `json:"kind"`
	Project       string `json:"project"`
	Applicability string `json:"applicability"`
	Snippet       string `json:"snippet"`
}

type searchOut struct {
	Results []hit `json:"results"`
}

type idIn struct {
	ID string `json:"id" jsonschema:"memory id"`
}

type fullMemory struct {
	ID            string    `json:"id"`
	Project       string    `json:"project"`
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	Kind          string    `json:"kind"`
	Applicability string    `json:"applicability"`
	Tags          []string  `json:"tags"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	ConflictOf    string    `json:"conflict_of"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	OpenConflicts []string  `json:"open_conflicts"`
}

type saveIn struct {
	Title         string   `json:"title" jsonschema:"short title, 1-200 chars"`
	Body          string   `json:"body" jsonschema:"the lesson, up to 16 KiB"`
	Kind          string   `json:"kind" jsonschema:"workflow, correction, debugging_pattern, gotcha or convention"`
	Applicability string   `json:"applicability" jsonschema:"when this lesson applies"`
	Tags          []string `json:"tags,omitempty" jsonschema:"optional tags"`
	Global        bool     `json:"global,omitempty" jsonschema:"save for all projects"`
	Project       string   `json:"project,omitempty" jsonschema:"project (default: current project)"`
}

type updateIn struct {
	ID            string    `json:"id" jsonschema:"memory id"`
	Title         *string   `json:"title,omitempty" jsonschema:"new title"`
	Body          *string   `json:"body,omitempty" jsonschema:"new body"`
	Kind          *string   `json:"kind,omitempty" jsonschema:"new kind"`
	Applicability *string   `json:"applicability,omitempty" jsonschema:"new applicability"`
	Tags          *[]string `json:"tags,omitempty" jsonschema:"new tags (replaces existing)"`
}

type idOut struct {
	ID string `json:"id"`
}

type okOut struct {
	OK bool `json:"ok"`
}

type topicsIn struct {
	Limit int    `json:"limit,omitempty" jsonschema:"max topics (default 20)"`
	All   bool   `json:"all,omitempty" jsonschema:"include memories already contributed"`
	Repo  string `json:"repo,omitempty" jsonschema:"only leave out memories contributed to <owner>/<repo>"`
}

type topicsOut struct {
	Topics []topics.Topic `json:"topics"`
}

// New builds the server; project is the default scope for search and save.
func New(st *store.Store, project, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "muninn", Version: version}, &mcp.ServerOptions{Instructions: Instructions})

	// Returned errors become IsError tool results, not protocol errors.
	mcp.AddTool(s, &mcp.Tool{Name: "memory_search", Description: "Search saved memories for the current project and global ones."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, searchOut, error) {
			q := store.SearchQuery{Text: in.Query, Limit: in.Limit, Projects: []string{""}}
			if p := first(in.Project, project); p != "" {
				q.Projects = []string{p, ""}
			}
			if in.Kind != "" {
				k, err := memory.ParseKind(in.Kind)
				if err != nil {
					return nil, searchOut{}, err
				}
				q.Kind = k
			}
			hits, err := st.Search(ctx, q)
			out := searchOut{Results: []hit{}}
			ids := make([]string, 0, len(hits))
			for _, h := range hits {
				ids = append(ids, h.ID)
				out.Results = append(out.Results, hit{h.ID, h.Title, string(h.Kind), h.Project, h.Applicability, h.Snippet})
			}
			// Recall is a write tx: it can wait up to busy_timeout while another process holds the write lock.
			_ = st.Recall(ctx, ids...) // best effort: a failed recall must not fail the search
			return nil, out, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "memory_get", Description: "Get a full memory by id."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, fullMemory, error) {
			m, err := st.Get(ctx, in.ID)
			if err != nil {
				return nil, fullMemory{}, err
			}
			// Recall is a write tx: it can wait up to busy_timeout while another process holds the write lock.
			_ = st.Recall(ctx, m.ID) // best effort: a failed recall must not fail the get
			cs, err := st.List(ctx, store.ListFilter{Conflicts: true, ConflictOf: in.ID})
			if err != nil {
				return nil, fullMemory{}, err
			}
			out := fullMemory{m.ID, m.Project, m.Title, m.Body, string(m.Kind), m.Applicability, append([]string{}, m.Tags...),
				string(m.Source), string(m.Status), m.ConflictOf, m.CreatedAt, m.UpdatedAt, []string{}}
			for _, c := range cs {
				out.OpenConflicts = append(out.OpenConflicts, c.ID)
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "memory_save", Description: "Save a new memory (lesson learned)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, idOut, error) {
			p := ""
			if !in.Global {
				p = first(in.Project, project)
			}
			m, err := st.Create(ctx, store.NewMemory{Project: p, Title: in.Title, Body: in.Body, Applicability: in.Applicability,
				Kind: memory.Kind(in.Kind), Tags: in.Tags, Source: memory.SourceAgent})
			return nil, idOut{m.ID}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "memory_update", Description: "Update fields of an existing memory; omitted fields are unchanged."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, idOut, error) {
			p := store.Patch{Title: in.Title, Body: in.Body, Applicability: in.Applicability, Tags: in.Tags}
			if in.Kind != nil {
				k, err := memory.ParseKind(*in.Kind)
				if err != nil {
					return nil, idOut{}, err
				}
				p.Kind = &k
			}
			if err := writable(ctx, st, in.ID); err != nil {
				return nil, idOut{}, err
			}
			m, err := st.Update(ctx, in.ID, p)
			return nil, idOut{m.ID}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "memory_delete", Description: "Delete a memory by id."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, okOut, error) {
			if err := writable(ctx, st, in.ID); err != nil {
				return nil, okOut{}, err
			}
			return nil, okOut{true}, st.Delete(ctx, in.ID)
		})

	mcp.AddTool(s, &mcp.Tool{Name: "memory_topics", Description: "Group related memories across projects, largest topic first."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in topicsIn) (*mcp.CallToolResult, topicsOut, error) {
			if err := topics.CheckRepo(in.Repo); err != nil {
				return nil, topicsOut{}, err
			}
			groups, err := topics.Groups(ctx, st, topics.Options{Limit: in.Limit, All: in.All, Repo: in.Repo})
			return nil, topicsOut{topics.Topics(groups)}, err
		})

	s.AddPrompt(&mcp.Prompt{Name: "okf_contribute", Description: "Offer memories to an OKF bundle repository as a pull request.",
		Arguments: []*mcp.PromptArgument{{Name: "memories", Description: "memory ids separated by commas without spaces, or one topic label"}}}, contribute)
	return s
}

func contribute(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	text := strings.TrimSpace(contributeGuide)
	if a := req.Params.Arguments["memories"]; a != "" {
		text += "\n\nMemories or topic: " + a
	}
	return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}}}, nil
}

var errConflictCopy = errors.New("conflict copies are resolved by the user with `muninn resolve`")

// writable keeps agents off conflict copies: editing or deleting one would silently settle the user's conflict.
func writable(ctx context.Context, st *store.Store, id string) error {
	m, err := st.Get(ctx, id)
	if err != nil {
		return err
	}
	if m.Status == memory.StatusConflict {
		return errConflictCopy
	}
	return nil
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
