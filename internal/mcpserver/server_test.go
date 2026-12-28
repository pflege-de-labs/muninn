package mcpserver

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var ctx = context.Background()

func setup(t *testing.T, project string) (*mcp.ClientSession, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ct, stp := mcp.NewInMemoryTransports()
	if _, err := New(st, project, "test").Connect(ctx, stp, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, st
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s protocol error: %v", name, err)
	}
	out, _ := res.StructuredContent.(map[string]any)
	return res, out
}

func save(t *testing.T, cs *mcp.ClientSession, extra map[string]any) string {
	t.Helper()
	args := map[string]any{"title": "podman gotcha", "body": "run podman machine start", "kind": "gotcha", "applicability": "macos"}
	for k, v := range extra {
		args[k] = v
	}
	res, out := call(t, cs, "memory_save", args)
	if res.IsError {
		t.Fatalf("save: %+v", res.Content)
	}
	return out["id"].(string)
}

func count(t *testing.T, cs *mcp.ClientSession) int {
	_, out := call(t, cs, "memory_search", map[string]any{"query": "podman"})
	return len(out["results"].([]any))
}

func TestToolsListed(t *testing.T) {
	cs, _ := setup(t, "p")
	r, err := cs.ListTools(ctx, nil)
	if err != nil || len(r.Tools) != 6 {
		t.Fatalf("%v %v", r, err)
	}
	want := map[string]bool{"memory_search": true, "memory_get": true, "memory_save": true, "memory_update": true, "memory_delete": true, "memory_topics": true}
	for _, tl := range r.Tools {
		delete(want, tl.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing %v", want)
	}
}

func TestSaveSearchGet(t *testing.T) {
	csP, st := setup(t, "p")
	id := save(t, csP, nil)
	if count(t, csP) != 1 {
		t.Fatal("project p should find it")
	}
	m, _ := st.Get(ctx, id)
	if m.Project != "p" || m.Source != memory.SourceAgent {
		t.Fatalf("%+v", m)
	}
	_, out := call(t, csP, "memory_get", map[string]any{"id": id})
	if out["title"] != "podman gotcha" || len(out["open_conflicts"].([]any)) != 0 {
		t.Fatalf("%v", out)
	}
	if _, err := st.Create(ctx, store.NewMemory{Project: "q", Title: "podman q", Body: "b", Applicability: "a", Kind: memory.KindGotcha}); err != nil {
		t.Fatal(err)
	}
	csG, _ := setup(t, "q")
	if count(t, csG) != 0 {
		t.Fatal("project q should not see p")
	}
	gid := save(t, csP, map[string]any{"global": true, "title": "global podman"})
	if g, _ := st.Get(ctx, gid); g.Project != "" {
		t.Fatalf("global saved in %q", g.Project)
	}
	if count(t, csP) != 2 {
		t.Fatal("global missing from p")
	}
}

func TestGlobalVisibleFromOtherProject(t *testing.T) {
	cs, st := setup(t, "q")
	if _, err := st.Create(ctx, store.NewMemory{Title: "podman g", Body: "b", Applicability: "a", Kind: memory.KindGotcha}); err != nil {
		t.Fatal(err)
	}
	if count(t, cs) != 1 {
		t.Fatal("global not found from q")
	}
}

func TestSaveInvalidKind(t *testing.T) {
	cs, _ := setup(t, "p")
	res, _ := call(t, cs, "memory_save", map[string]any{"title": "t", "body": "b", "kind": "nope", "applicability": "a"})
	if !res.IsError {
		t.Fatal("want IsError")
	}
}

func TestUpdatePatch(t *testing.T) {
	cs, _ := setup(t, "p")
	id := save(t, cs, nil)
	if res, _ := call(t, cs, "memory_update", map[string]any{"id": id, "title": "new"}); res.IsError {
		t.Fatal("update failed")
	}
	_, out := call(t, cs, "memory_get", map[string]any{"id": id})
	if out["title"] != "new" || out["body"] != "run podman machine start" {
		t.Fatalf("%v", out)
	}
}

func TestGetShowsConflicts(t *testing.T) {
	cs, st := setup(t, "p")
	id := save(t, cs, nil)
	m, _ := st.Get(ctx, id)
	m.Version, m.UpdatedBy, m.BaseVersion, m.Title = m.Version+1, "other", 0, "remote edit"
	if _, err := st.ApplyRemote(ctx, "other", 1, []store.Op{{Seq: 1, Memory: m}}); err != nil {
		t.Fatal(err)
	}
	_, out := call(t, cs, "memory_get", map[string]any{"id": id})
	if c, _ := out["open_conflicts"].([]any); len(c) != 1 {
		t.Fatalf("%v", out)
	}
}

func TestDeleteThenGet(t *testing.T) {
	cs, _ := setup(t, "p")
	id := save(t, cs, nil)
	if res, _ := call(t, cs, "memory_delete", map[string]any{"id": id}); res.IsError {
		t.Fatal("delete failed")
	}
	if res, _ := call(t, cs, "memory_get", map[string]any{"id": id}); !res.IsError {
		t.Fatal("want IsError")
	}
}

func TestConflictCopyReadOnly(t *testing.T) {
	cs, st := setup(t, "p")
	id := save(t, cs, nil)
	m, _ := st.Get(ctx, id)
	m.Version, m.UpdatedBy, m.BaseVersion, m.Title = m.Version+1, "other", 0, "remote edit"
	if _, err := st.ApplyRemote(ctx, "other", 1, []store.Op{{Seq: 1, Memory: m}}); err != nil {
		t.Fatal(err)
	}
	_, out := call(t, cs, "memory_get", map[string]any{"id": id})
	if out["status"] != "approved" || out["conflict_of"] != "" {
		t.Fatalf("original %v", out)
	}
	copyID := out["open_conflicts"].([]any)[0].(string)
	if _, out = call(t, cs, "memory_get", map[string]any{"id": copyID}); out["status"] != "conflict" || out["conflict_of"] != id {
		t.Fatalf("copy %v", out)
	}
	for name, args := range map[string]map[string]any{
		"memory_update": {"id": copyID, "title": "agent fix"},
		"memory_delete": {"id": copyID},
	} {
		res, _ := call(t, cs, name, args)
		if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "muninn resolve") {
			t.Fatalf("%s on conflict copy: %+v", name, res.Content)
		}
	}
	if c, err := st.Get(ctx, copyID); err != nil || c.Title == "agent fix" {
		t.Fatalf("copy changed: %+v %v", c, err)
	}
	if !strings.Contains(Instructions, "open_conflicts") {
		t.Fatal("instructions miss conflict guidance")
	}
	// MCP prompts are user-started, so the model must ask
	if !strings.Contains(Instructions, "ask the user to run the okf_contribute prompt") {
		t.Fatal("instructions tell the model to start the prompt itself")
	}
}

func TestSearchAndGetRecord(t *testing.T) {
	cs, st := setup(t, "p")
	id := save(t, cs, nil)
	if count(t, cs) != 1 {
		t.Fatal("no hit")
	}
	if r, _ := st.OwnRecalls(ctx); r[id] == 0 {
		t.Fatal("search not recorded")
	}
	other := save(t, cs, map[string]any{"title": "other", "body": "unrelated"})
	if r, _ := st.OwnRecalls(ctx); r[other] != 0 {
		t.Fatal("non-hit recorded")
	}
	call(t, cs, "memory_get", map[string]any{"id": other})
	if r, _ := st.OwnRecalls(ctx); r[other] == 0 {
		t.Fatal("get not recorded")
	}
}

func TestSearchSurvivesRecallFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	ct, stp := mcp.NewInMemoryTransports()
	if _, err := New(st, "p", "test").Connect(ctx, stp, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	save(t, cs, nil)
	if _, err := raw.Exec(`DROP TABLE recalls`); err != nil {
		t.Fatal(err)
	}
	res, out := call(t, cs, "memory_search", map[string]any{"query": "podman"})
	if res.IsError || len(out["results"].([]any)) != 1 {
		t.Fatalf("%+v %v", res, out)
	}
}

func TestTopicsTool(t *testing.T) {
	cs, _ := setup(t, "p")
	for i, title := range []string{"renovate custom manager regex", "renovate custom manager datasource", "renovate custom manager versioning"} {
		save(t, cs, map[string]any{"title": title, "body": title + " details", "project": []string{"p", "q", "p"}[i]})
	}
	res, out := call(t, cs, "memory_topics", map[string]any{})
	if res.IsError {
		t.Fatalf("%+v", res.Content)
	}
	ts := out["topics"].([]any)
	if len(ts) != 1 {
		t.Fatalf("%v", out)
	}
	if g := ts[0].(map[string]any); fmt.Sprintf("%v %v", g["count"], g["projects"]) != "3 2" {
		t.Fatalf("%v", g)
	}
}

func TestTopicsToolBadRepo(t *testing.T) {
	cs, _ := setup(t, "p")
	res, _ := call(t, cs, "memory_topics", map[string]any{"repo": "brain"})
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "<owner>/<repo>") {
		t.Fatalf("%+v", res)
	}
}

func TestContributePrompt(t *testing.T) {
	cs, _ := setup(t, "p")
	l, err := cs.ListPrompts(ctx, nil)
	if err != nil || len(l.Prompts) != 1 || l.Prompts[0].Name != "okf_contribute" {
		t.Fatalf("%+v %v", l, err)
	}
	get := func(args map[string]string) string {
		r, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "okf_contribute", Arguments: args})
		if err != nil || len(r.Messages) != 1 || r.Messages[0].Role != "user" {
			t.Fatalf("%+v %v", r, err)
		}
		return r.Messages[0].Content.(*mcp.TextContent).Text
	}
	text := get(map[string]string{"memories": "abc"})
	for _, want := range []string{"AGENTS.md", "status: draft", "muninn lessons from", "okf:", "memory_get", "memory_update", "memory_topics"} {
		if !strings.Contains(text, want) {
			t.Errorf("guide misses %q", want)
		}
	}
	if !strings.HasSuffix(text, "\n\nMemories or topic: abc") {
		t.Errorf("argument not appended: %q", text)
	}
	if strings.Contains(get(nil), "Memories or topic:") {
		t.Error("suffix without argument")
	}
}
