# Roadmap

Not in v1. Ordered by expected value.

## Session recording and distilling

Record agent sessions locally (harness hooks) and distill lessons from them, filed as
`status=candidate`, `source=distilled` memories for human review. Schema already
reserves these values; search only returns `approved`.

## Condensing memories with a local agent

Retention shipped: `muninn condense` archives memories that nobody recalled for a long time.
The agent-based merge step is still open. The design is in
[the condense design](superpowers/specs/2026-12-11-condense-design.md) (Plan B) and
[ADR 0007](adr/0007-condense-agent-as-external-command.md).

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

## Review-after date

An optional date at save time marks a temporary memory for review. Condense then proposes
to archive it once the date passes.

## Remote log compaction

Periodic encrypted snapshot plus trimming of old segments, so new machines don't
replay the full history.
