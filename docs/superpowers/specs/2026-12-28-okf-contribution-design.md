# Contributing memories to OKF bundles

Status: draft, 2026-12-28. Roadmap item: "Recurring topics and OKF bundles for org reuse".

## Intent

Lessons in muninn help only the agents of the person who saved them. Many lessons are useful to colleagues too: a Renovate trap, a Keycloak upgrade step, a convention of a shared repo. The organization already shares knowledge as [Open Knowledge Format](https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md) (OKF) bundles in GitHub repositories, and an OKF MCP server serves them to agents.

This feature lets a user offer memories to such a bundle as a pull request. The bundle's reviewers decide what goes in. Nothing leaves the private, encrypted store without the user's review, and muninn shares no remote and no keys with anyone.

## Target bundles

muninn contributes to three forms of bundle repository:

| Form | Example | What a contribution is |
|------|---------|------------------------|
| Team brain | `pflege-de/curaducks-brain` (OKF v0.3, German, manifest of allowed types) | a new concept, or an update to a named concept |
| Org lessons bundle | not created yet | a new concept, or an update to a named concept |
| Topic bundle | `pflege-de-labs/okf-kubernetes` (generated documentation) | an annotation: a lesson about a specific setup, as a separate concept in a hand-maintained folder that links to the documentation concept it refines |

Team brains and the org lessons bundle are the main targets. For a topic bundle, muninn is mainly a source of annotations. A generated documentation file is never edited, because the bundle's generator replaces it.

Each repository decides its own layout, types, language and exclusions in its `AGENTS.md`. muninn follows that file and contributes only to a repository that has one. okf-kubernetes has no `AGENTS.md` yet. Adding one, with a section that says where annotations go, is a change in that repository and not part of this feature.

## Goals

- `muninn topics` ranks groups of related memories, so the user sees what to share first.
- Any memory can be contributed: a single lesson qualifies, and no recurrence gate exists.
- The contributing agent checks each memory against the bundle and makes one decision per memory: a new concept, an update to a named concept, or a skip because a concept already covers it.
- The pull request explains each decision, so reviewers see what changes and why.
- Concepts show how often and how broadly a lesson came up, without exposing memory text.
- muninn remembers which memories went to which concept, so it does not suggest them again.

## Non-goals

- muninn makes no GitHub API calls and holds no GitHub token. The agent session opens the pull request with the user's normal tools.
- No automatic export. Every contribution starts with the user and ends with the user's review.
- No detection of topics that recur across people. Each muninn sees only its own user's memories. Recurrence across people shows up in the bundle repository, where contributions meet.
- No creation of bundle repositories, no `AGENTS.md` for other repositories, and no change to the OKF MCP server.
- Memories are not rewritten to point at a merged concept in this feature. The tag (see below) prepares that step.

## Anti-goals

- A pull request that carries private context: hostnames, customer names, personal data, credentials, or anything the target repository's `AGENTS.md` excludes.
- A pull request that duplicates an existing concept, or that changes a concept without saying why.
- A muninn that knows the layout of one bundle and breaks on the others.

## Approaches

A. Headless pipeline: `muninn okf draft --repo <checkout> <ids>`. muninn calls the condense-agent without tools, as condense does. muninn itself has to pick the closest concepts, for example through a full-text index over the Markdown files. It sends them with `AGENTS.md`, the manifest and the memories. It writes the returned files to a branch. This gives one repeatable command with the condense isolation. But it is the most code. Picking concepts from a large bundle is hard, and okf-kubernetes has 1399 files. muninn also has to run the validator of each repository.

B. Agent session with muninn support. The user opens an agent session (for example Claude Code) in the bundle checkout. The agent works with its normal tools: it reads `AGENTS.md`, searches concepts, writes files, runs the repository's checks, shows the diff and opens the pull request. muninn supplies the topic ranking, a contribution guide and a record of what went where. This is the least code, and all three forms work with each repository's own tools and rules. Results vary more between sessions, and a contribution needs an interactive session.

The user chose B. The hard parts are three: the rules of each repository, the matching concepts and the checks of the repository. An agent with tools inside the checkout does all three. Memory text already reaches that agent through muninn's MCP tools, so B sends nothing to a new place.

## Design

### `muninn topics`

```
muninn topics [--limit 20] [--all] [--repo <owner>/<repo>]
```

- Groups approved memories by overlap, across projects. The term overlap that `condense.Clusters` uses is the starting point. Unlike condense, topics groups across projects, because a lesson that recurs in several projects is the strongest candidate.
- Ranks groups by the number of memories, then the number of distinct projects, then the time span from the oldest to the newest memory.
- Prints each group with a one-line label, its counts and time span, and one line per memory: id, kind, scope (project or global) and title.
- Leaves out memories that already carry an `okf:` tag. With `--repo`, it leaves out only memories tagged for that repository, because a lesson offered to a team brain can still belong in the org bundle. `--all` includes every memory and shows its tags. (Builder check, my call.)
- Lists only groups of two or more. A single memory is contributed by its id.
- If no group exists, it prints a short message and exits 0.

An MCP tool `memory_topics` returns the same groups as JSON, so the agent in the bundle session can call it.

### Contribution guide

The muninn MCP server offers a prompt `okf_contribute` with an optional argument: memory ids or a topic label. In Claude Code it appears as a slash command. The prompt text is the guide. It tells the agent to:

1. Read the repository's `AGENTS.md`. If the repository has an OKF manifest, read it too. If no `AGENTS.md` exists, stop and tell the user.
2. Get the memories with `memory_get` (or `memory_topics` for a topic).
3. For each memory, search the bundle for concepts that cover it, and decide: new concept, update to a named concept, or skip. For a topic bundle, a contribution is an annotation in the folder that `AGENTS.md` names, with a link to the concept it refines.
4. Write the concepts in the repository's language and types. A new concept gets `status: draft` and no `verified` entry. An update keeps the concept's `status` and `verified` entries, because the pull request review is the gate and OKF allows content to change without a new verification. (Builder check, my call.)
5. Remove project-internal details that the target audience cannot use or must not see, and everything that `AGENTS.md` excludes. Never copy memory ids or memory text verbatim.
6. Record provenance in `sources`:
   - Public URLs that a memory names become normal entries.
   - One scope entry stands for the memories: `resource: "<N> muninn lessons from <M> projects, <YYYY-MM> to <YYYY-MM>"`, `author: human:<the user's GitHub login>`, `usage_count: <N>`. If the concept already has a muninn scope entry by the same author, update its counts and dates instead of adding a second one. (Builder check, my call.)
   - `generated: { by: muninn/<agent and model>, at: <now> }`.
7. Run the repository's validation (as `AGENTS.md` or the README names it).
8. Show the user the diff and the pull request description. Push and open the pull request only after the user agrees. Follow the repository's branch and review rules.
9. The pull request description lists one line per memory: a paraphrased title, the decision, the concept path and the reason. It contains no memory text.
10. After the pull request is open, tag each memory with `okf:<owner>/<repo>/<concept-path>` through `memory_update`. A skipped memory gets the tag of the concept that covers it.

If `AGENTS.md` or the manifest conflicts with these rules, the repository wins, for example a different `status` vocabulary or a stricter `sources` schema. Two rules never yield: rule 5 (no private context) and rule 8 (the user's review before the push). If the repository requires something the agent cannot provide, such as a `verified` entry, the agent stops and tells the user. (Builder check, my call.)

The README gets a section that describes the same flow for users of agents without MCP prompts.

### The `okf:` tag

- Form: `okf:<owner>/<repo>/<concept path without .md>`, for example `okf:pflege-de/curaducks-brain/engineering/branch-naming`.
- It records that a memory was offered for that concept: as new content, as an update, or as already covered. It syncs like every memory change.
- `muninn topics` hides tagged memories. So a lesson is not offered twice, and a lesson that the reviewers rejected is not offered again.
- To offer a memory again, the user removes the tag.
- `muninn condense` keeps the tags: a merged memory gets the union of the `okf:` tags of the memories it replaces. muninn adds them itself and does not rely on the agent's tag list, so an offered lesson is not offered again after a merge. (Builder check, my call.)

### Privacy

Memory text reaches the agent session through muninn's MCP tools, as today. It leaves the machine only inside a pull request that the user reviewed. The guide forbids memory text and memory ids in concepts and pull request descriptions. The target repository's `AGENTS.md` adds its own exclusions.

### Documentation

- ADR 0009: contributions run in an agent session, not in a muninn pipeline. It records approach A as rejected and why.
- README: `muninn topics`, the `okf_contribute` prompt, the `okf:` tag, and the privacy rule.
- Roadmap: remove the parts this feature delivers. Keep "memories point at the merged concept" and the open questions about bundle layout and review ownership.

## Left to the builder

- The grouping algorithm in detail: how much term overlap counts, the largest group size, and how to label a group (for example its most frequent shared terms).
- Whether `memory_topics` takes a limit and an `all` flag like the command.
- The exact wording of the guide, within the ten rules above.
- How the prompt reaches agents that support MCP prompts badly. The README section is the fallback.
