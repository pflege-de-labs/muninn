# OKF Contribution Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let a user offer muninn memories to OKF bundle repositories through an agent session: rank topics, guide the agent, and record what went where.

**Architecture:** A new package `internal/topics` groups approved memories across projects. It reuses the term overlap of condense, which this plan exports as `condense.Related`. `muninn topics` and the MCP tool `memory_topics` print the groups. An MCP prompt `okf_contribute` gives the agent the contribution guide. Memories record contributions as `okf:` tags, and condense keeps those tags on merges.

**Tech Stack:** Go, kong, modernc SQLite with FTS5, github.com/modelcontextprotocol/go-sdk v1.9.1 (`Server.AddPrompt`).

**Spec:** docs/superpowers/specs/2026-12-28-okf-contribution-design.md

## Global Constraints

- Tag form: `okf:<owner>/<repo>/<concept path without .md>`, for example `okf:pflege-de/curaducks-brain/engineering/branch-naming`.
- `muninn topics [--limit 20] [--all] [--repo <owner>/<repo>]`. Groups of two or more memories only. Rank: memory count, then distinct projects, then time span, from the largest down.
- Default: leave out memories with any `okf:` tag. With `--repo`, leave out only memories tagged for that repository. `--all` includes every memory and shows its tags.
- If no group exists, print a short message and exit 0.
- A merged memory from condense gets the union of the `okf:` tags of the memories it replaces. muninn adds them and does not rely on the agent.
- muninn makes no GitHub API calls and holds no GitHub token.
- Never tighten `memory.Validate` (`applyTx` applies the same rules to every remote op, so stricter rules break sync).
- Every printed memory text goes through `plain()` (cmd/muninn/memories.go).
- Go comments: one line, why not what.
- CI bar: `go vet ./...`, `CGO_ENABLED=0 go build ./...`, `go test -race -count=1 ./...`, coverage at least 75% with `-coverpkg=./...`, `go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 ./...` with 0 issues.
- Commit with `agent-commit` only. Docs follow the simple-english rules: no semicolons, no em-dashes, modal verbs only can, will, must.

## Review Focus

- A repo filter that is a prefix of another repo name: `--repo pflege-de/brain` must not hide a memory tagged `okf:pflege-de/brain-old/x`. Task 1 pins it.
- Archived, candidate and conflict-copy memories must not show up in topics, because people offer only approved lessons. Task 2 pins it.
- A malformed `--repo` (no slash, or an empty owner or repo) must fail with a clear error, not silently hide nothing. Task 3 pins it.
- Titles with control characters must print safely in `muninn topics`. Task 3 pins it.
- A store with memories but no overlap prints the "no topics" message and exits 0. Task 3 pins it.

---

### Task 1: `okf:` tag helpers, and condense keeps the tags

**Files:**
- Modify: `internal/memory/memory.go`
- Test: `internal/memory/memory_test.go`
- Modify: `internal/condense/run.go`
- Test: `internal/condense/run_test.go`

**Interfaces:**
- Produces: `memory.OKFTagPrefix = "okf:"`, `func OKFTags(tags []string) []string` (the `okf:` tags in input order), `func HasOKFTag(tags []string, repo string) bool` (repo "" means any repository).

- [ ] **Step 1: Write the failing tests**

```go
func TestOKFTags(t *testing.T) {
	got := memory.OKFTags([]string{"go", "okf:a/b/c", "okf:x/y/z"})
	if !slices.Equal(got, []string{"okf:a/b/c", "okf:x/y/z"}) {
		t.Fatal(got)
	}
}

func TestHasOKFTag(t *testing.T) {
	tags := []string{"okf:pflege-de/brain-old/x"}
	if !memory.HasOKFTag(tags, "") || memory.HasOKFTag(tags, "pflege-de/brain") || !memory.HasOKFTag(tags, "pflege-de/brain-old") {
		t.Fatal("repo match must be exact on owner/repo")
	}
	if memory.HasOKFTag([]string{"go"}, "") {
		t.Fatal("no okf tag")
	}
}
```

In `internal/condense/run_test.go`: `TestRunKeepsOKFTags` creates the three `podman(t, st, "p")` memories. It sets tags `["okf:o/r/a"]` on the first and `["okf:o/r/b", "okf:o/r/a"]` on the second with `st.Update(ctx, id, store.Patch{Tags: &tags})`. It runs `Run` with `agentCmd(t, "merge-first-two")`, whose merge returns tags `["x"]`. It asserts that the candidate's tags equal `["x", "okf:o/r/a", "okf:o/r/b"]`: the agent's tags first, then the union of `okf:` tags without duplicates, in the order first seen across `mg.Replaces`. Add the same assertion for `DryRun: true` on `rep.Candidates[0].Tags`.

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/memory/ ./internal/condense/ -run 'OKF'`
Expected: FAIL (undefined `memory.OKFTags`, wrong candidate tags).

- [ ] **Step 3: Implement the helpers and the union**

`HasOKFTag` with a repo matches the prefix `okf:<repo>/`. In `run.go`, start the merge's tags with the agent's tags. Then add each `okf:` tag of the replaced memories (`byID[id].Tags`) that is not present yet. Use the result for both the dry-run memory and `store.NewMemory`.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/memory/ ./internal/condense/`
Expected: PASS

- [ ] **Step 5: Commit**

`agent-commit -m "feat(condense): keep okf tags when memories are merged"`

---

### Task 2: Topic grouping across projects

**Files:**
- Modify: `internal/condense/cluster.go`
- Create: `internal/topics/topics.go`
- Test: `internal/topics/topics_test.go`

**Interfaces:**
- Consumes: `memory.HasOKFTag` (Task 1).
- Produces:
  - `func condense.Related(ctx context.Context, st *store.Store, m memory.Memory, crossProject bool, skip func(id string) bool, max int) ([]memory.Memory, error)`. The current unexported `related` becomes this function. `Clusters` calls it with `crossProject=false, max=clusterSize-1`, so condense behavior stays the same.
  - `type topics.Options struct { Limit int; All bool; Repo string }` (Limit 0 means 20).
  - `type topics.Group struct { Label string; Memories []memory.Memory; Projects int; From, To time.Time }`. Projects counts distinct project values, and global (`""`) counts as one. From and To are the oldest and newest `CreatedAt`.
  - `func topics.Groups(ctx context.Context, st *store.Store, o Options) ([]Group, error)`.

- [ ] **Step 1: Write the failing tests**

Use a local `add(t, st, project, title string, tags ...string) string` helper like the one in `internal/condense/cluster_test.go`.

```go
func TestGroupsAcrossProjects(t *testing.T) {
	// three "renovate custom manager" memories in p1, p2 and global, one unrelated
	// expect one group with 3 memories, Projects == 3, Label non-empty
}

func TestGroupsRanking(t *testing.T) {
	// group A: 3 memories in one project; group B: 2 memories in two projects; group C: 3 memories in two projects
	// expect order C, A, B
}

func TestGroupsHideOKFTagged(t *testing.T) {
	// three overlapping memories, one tagged "okf:o/r/c"
	// default: the group has 2 memories; Repo "o/other": 3 memories; All: 3 memories
}

func TestGroupsOnlyApproved(t *testing.T) {
	// three overlapping memories; archive one (st.Archive), and create a candidate
	// with st.CreateCandidate that replaces nothing new; expect 2 approved memories in the group
}

func TestGroupsLimit(t *testing.T) {
	// three disjoint overlapping pairs, Limit 2: expect 2 groups
}

```

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/topics/`
Expected: FAIL (package does not exist).

- [ ] **Step 3: Implement `condense.Related` and `topics.Groups`**

`Related` with `crossProject=true` searches with `Projects: nil` and drops the same-project check. `Groups` lists approved memories (`st.List(ctx, store.ListFilter{})`), sorted oldest first and then by id, like `Clusters`. It skips hidden memories as seeds and through `skip`. For each unassigned seed it calls `Related(..., true, skip, 11)`, and keeps groups of two or more. It ranks as in Global Constraints, with the label as the last tie-breaker, and cuts to Limit. The label holds the most frequent words across the members' titles and tags, at most three. Count only words of 3 or more characters that are not stopwords. Sort ties alphabetically and join the words with a space. If `!o.All && memory.HasOKFTag(m.Tags, o.Repo)`, the memory is hidden.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/topics/ ./internal/condense/`
Expected: PASS

- [ ] **Step 5: Commit**

`agent-commit -m "feat(topics): group related memories across projects"`

---

### Task 3: `muninn topics`

**Files:**
- Create: `cmd/muninn/topics.go`
- Modify: `cmd/muninn/main.go` (add `Topics TopicsCmd` with help `Rank groups of related memories to offer to an OKF bundle.`)
- Test: `cmd/muninn/topics_test.go`

**Interfaces:**
- Consumes: `topics.Groups`, `topics.Options`, `topics.Group` (Task 2).
- Produces: `type TopicsCmd struct { Limit int; All bool; Repo string }` with kong tags `default:"20"` on Limit.

Output, one block per group:

```
<label>  <n> memories, <m> projects, <YYYY-MM> to <YYYY-MM>
  <id>  <kind>  <project or "global">  <title>[  <okf tags joined by ", ">]
```

The okf tags column appears only with `--all`. With no group, print `no topics: no two memories share enough words` and exit 0.

- [ ] **Step 1: Write the failing tests**

Use the existing `newHome(t)` and `h.run(...)` helpers.

```go
func TestTopicsPrintsGroup(t *testing.T)       // three overlapping memories in two projects: output has "3 memories, 2 projects" and each id
func TestTopicsNone(t *testing.T)              // two unrelated memories: output contains "no topics", no error
func TestTopicsBadRepo(t *testing.T)           // --repo brain, --repo /x and --repo x/ each fail with an error that names the form <owner>/<repo>
func TestTopicsAllShowsTags(t *testing.T)      // one memory tagged okf:o/r/c: hidden by default, shown with its tag under --all
func TestTopicsPlainTitles(t *testing.T)       // a title with "\x1b[31m" prints without the escape byte
```

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./cmd/muninn/ -run Topics`
Expected: FAIL

- [ ] **Step 3: Implement `(*TopicsCmd).Run(g *Globals, r *rt) error`**

Validate `--repo` before opening the store: exactly one slash, with a non-empty owner and repo. Print through `plain()`.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./cmd/muninn/`
Expected: PASS

- [ ] **Step 5: Commit**

`agent-commit -m "feat(cli): muninn topics"`

---

### Task 4: MCP tool `memory_topics` and prompt `okf_contribute`

**Files:**
- Modify: `internal/mcpserver/server.go`
- Create: `internal/mcpserver/okf_contribute.md` (embedded with `//go:embed`)
- Modify: `internal/mcpserver/instructions.go` (one line: to offer memories to an OKF bundle, use the `okf_contribute` prompt)
- Test: `internal/mcpserver/server_test.go`

**Interfaces:**
- Consumes: `topics.Groups`, `topics.Options` (Task 2).
- Produces:
  - Tool `memory_topics`. Input `{limit int, all bool, repo string}`. Output `{topics: [{label, count, projects, from, to, memories: [{id, title, kind, project, tags}]}]}` with RFC 3339 dates. A malformed repo is a tool error, with the same check as Task 3.
  - Prompt `okf_contribute`, with the optional argument `memories` ("memory ids or a topic label"). The result is one user message with the guide text. If the argument is given, the message ends with `Memories or topic: <argument>`.

- [ ] **Step 1: Write the failing tests**

```go
func TestToolsListed(t *testing.T)  // update: 6 tools, memory_topics included
func TestTopicsTool(t *testing.T)   // save three overlapping memories in two projects, call memory_topics: one topic, count 3, projects 2
func TestTopicsToolBadRepo(t *testing.T) // repo "brain": res.IsError
func TestContributePrompt(t *testing.T) {
	// cs.ListPrompts lists okf_contribute; cs.GetPrompt with memories "abc" returns text that contains
	// "AGENTS.md", "status: draft", "muninn lessons from", "okf:", "memory_update", "memory_topics" and "Memories or topic: abc"
}
```

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/mcpserver/`
Expected: FAIL

- [ ] **Step 3: Implement the tool, the prompt and the guide**

The guide in `okf_contribute.md` states the ten rules of the spec's "Contribution guide" section, plus the conflict rule after them. Write it in English as instructions to an agent. Register the prompt with `s.AddPrompt(&mcp.Prompt{Name: "okf_contribute", Description: ..., Arguments: []*mcp.PromptArgument{{Name: "memories", Description: ...}}}, handler)`.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/mcpserver/`
Expected: PASS

- [ ] **Step 5: Commit**

`agent-commit -m "feat(mcp): memory_topics tool and okf_contribute prompt"`

---

### Task 5: ADR 0009, README and roadmap

**Files:**
- Create: `docs/adr/0009-contribute-to-okf-in-an-agent-session.md`
- Modify: `README.md`
- Modify: `docs/roadmap.md`

- [ ] **Step 1: Write ADR 0009**

Same layout as `docs/adr/0008-hooks-record-sessions-for-distilling.md`. Decision: contributions run in an agent session with muninn support (approach B). Rejected: the headless pipeline `muninn okf draft` (approach A), with the reasons from the spec's Approaches section. Consequences: no GitHub token in muninn, results depend on the session, and the `okf:` tag records contributions.

- [ ] **Step 2: Add the README section "Sharing lessons with an OKF bundle"**

It covers `muninn topics` and its flags, the `okf_contribute` prompt (in Claude Code: `/mcp__muninn__okf_contribute`), the `okf:` tag and how to offer a memory again, the requirement of an `AGENTS.md` in the target repository, and the privacy rule: memory text leaves the machine only in a pull request that the user reviewed. For agents without MCP prompts, it lists the guide's steps in short form.

- [ ] **Step 3: Update the roadmap**

Remove what this feature delivers from "Recurring topics and OKF bundles for org reuse". Keep a short item for "memories point at the merged concept" and the open questions about bundle layout and review ownership.

- [ ] **Step 4: Run the full CI set**

Run each command of the CI bar in Global Constraints.
Expected: all pass, coverage at least 75%, gosec 0 issues.

- [ ] **Step 5: Commit**

`agent-commit -m "docs: ADR 0009, README and roadmap for OKF contributions"`
