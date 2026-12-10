# Roadmap

Not in v1. Ordered by expected value.

## `muninn purge <id>`

Remove a memory's content from the remote, e.g. after an agent saved a secret.
`muninn rm` only tombstones; old snapshots remain in encrypted segments.

Sketch: write a purge marker `<prefix>/purges/<memory_id>`. On sync each machine
deletes the memory locally, then rewrites any of **its own** segments containing ops
for that id, under the same object names (sequence ranges unchanged, so peers'
`applied_seq` stays valid). Bootstrapping machines skip ops for purged ids.
Docs must point out that S3 bucket versioning keeps old object versions.

## Remote log compaction

Periodic encrypted snapshot plus trimming of old segments, so new machines don't
replay the full history.

## Session recording and distilling

Record agent sessions locally (harness hooks) and distill lessons from them, filed as
`status=candidate`, `source=distilled` memories for human review. Schema already
reserves these values; search only returns `approved`.

## Condensing memories with a local agent

Memories pile up: near-duplicates from different sessions, lessons later corrected,
many small gotchas on the same tool. A `muninn condense` run hands memories to an AI
agent that proposes merges and rewrites.

- **Local by default.** The agent runs on the user's machine (local model, or a
  configured harness such as `claude -p`), so plaintext memories only leave the
  machine if the user configures a remote model. That keeps the "no network calls
  except your remote" promise opt-in.
- **Input:** approved memories of one project plus global ones, grouped by
  full-text similarity, tags and `kind` so the agent sees candidate clusters, not
  the whole store.
- **Output:** `status=candidate`, `source=distilled` memories, each naming the
  ids it would replace. Nothing changes until a human approves. Approving
  tombstones the replaced memories; rejecting keeps them and records the
  rejection, so the same merge isn't proposed again.
- Shares the review flow (command and MCP tool) with session distilling, and is
  the cheaper first step: it needs no recording.

Open: the agent interface (stdin/stdout JSON contract vs MCP), and how to evaluate
condense quality before trusting it on large stores.

## Recurring topics and OKF bundles for org reuse

Follow-up to condensing. Lessons that recur across projects and people are
organisation knowledge and belong somewhere everyone's agents can read them,
not only in each user's private store.

- **Find recurring topics:** cluster approved memories across projects and over
  time (tags, kinds, shared tools or error strings), and rank by how often and
  in how many projects they appear.
- **Extract OKF:** for a chosen topic, an agent drafts
  [Open Knowledge Format](https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md)
  concepts, with claims backed by the memories they come from.
- **Contribute by PR:** the bundle lives in a GitHub repository (like
  pflege-de-labs/okf-kubernetes) and is delivered by a separate OKF MCP server,
  not by muninn. Each user's muninn opens a PR against that repo with its draft,
  so many users and agents contribute without sharing a muninn remote or age keys.
- **Only improvements:** before opening the PR, the contributing agent checks each
  memory against the bundle: its existing concepts and the repo's `AGENTS.md`
  (scope, conventions, what not to add). Each memory becomes a new concept, an
  update to a named concept, or is skipped as already covered; the PR lists that
  decision per memory, so reviewers see what changes and why.
- **Review in the bundle repo:** the repo's reviewers decide per PR, down to
  individual memories, what gets integrated, merged with existing concepts or
  dropped. Export is never automatic: memories may hold project names, hostnames
  or personal context, so the draft is scrubbed and shown to the user before the
  PR leaves the private, encrypted store.
- Once a topic is merged into a bundle, its memories can point at the OKF concept
  instead of repeating it (candidate rewrite, same review flow as condensing).

Open: the bundle layout for memory-derived concepts (one bundle per org vs per
topic), how a PR cites its source memories without exposing them, and who owns
review in the bundle repos.
