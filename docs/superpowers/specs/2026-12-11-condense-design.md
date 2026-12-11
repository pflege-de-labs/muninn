# Retention and condensing design

## Intent

Memories pile up. Some say the same thing in different words. A newer lesson replaces
some of them. Others are no longer used, or describe a temporary fix that a later
update made obsolete. Agents then recall noise. This feature keeps recall focused: it
merges overlapping memories into one synopsis, and it archives memories that are no
longer relevant.

## Goals

- Archive memories that nobody recalled for a long time (default 180 days).
- An agent proposes merges of overlapping memories into one synopsis. A person
  approves or rejects each merge.
- The agent also marks memories as superseded or temporary. These are archived
  automatically.
- An archive can always be undone with `muninn restore <id>`. A restored memory is
  never archived automatically again.
- A rejected merge is not proposed again.

## Non-goals

- A "review after" date at save time. The not-recalled rule and the agent cover most
  temporary memories. It can come later.
- Deleting content. Archive hides a memory. `muninn purge` deletes content.
- An MCP tool for review. Agents do not approve merges, the same as for conflicts.
- A default agent. If the user configures a command that sends memories elsewhere,
  plaintext memories leave the machine. Otherwise they stay local.

## Anti-goals

- A merge that rewrites a lesson without a person seeing it.
- A first run after the upgrade that archives everything because no recall data exists.
- A project synopsis that replaces a global memory, so other projects lose the lesson.

## Approaches

Who decides was the open question.

1. Everything reviewed. Safe, but the review queue grows with the store.
2. Split by risk. Merges change content, so a person approves them. Archive is
   reversible, so it happens automatically. Chosen by the user.
3. Fully automatic. A bad merge silently rewrites lessons.

For the agent interface, the roadmap left two options open: a stdin/stdout JSON
contract or MCP. The design uses an external command with JSON on stdin and stdout
(ADR 0007). It works with `claude -p` and with a wrapper script around a local model.

## Design

The work splits into two plans. Plan A (retention) needs no agent and ships alone.
Plan B (condensing) builds on it.

### Plan A: retention

Statuses and fields:

- New status `archived`. Search already returns only `approved`, so archived memories
  leave recall also in older muninn versions.
- New field `ArchiveReason` (text). New field `Keep` (bool): set by `muninn restore`,
  it blocks every automatic archive of that memory.
- `muninn list` shows only `approved` memories by default. `muninn list --archived`
  shows archived ones with their reason.
- This is the first schema migration. `meta.schema_version` records the version.
  Version 1 adds the columns `archive_reason` and `keep` and the `recalls` table. An
  older binary that edits a row drops these fields from its op. The status survives.

Merge rule changes (ADR 0002 is amended):

- A losing snapshot with status `archived` makes no conflict copy, the same as a
  losing tombstone. Two machines that archive the same memory converge silently.
- A losing snapshot with the same content as the winner (title, body, applicability,
  kind, tags, status) makes no conflict copy.

Recall tracking:

- A recall is a memory returned by `memory_search` or `memory_get`, or shown by
  `muninn search` and `muninn show`. The session-start hook does not count. It lists
  the newest memories in every session, so those memories never age out.
- Table `recalls(memory_id, machine, at)`. A recall updates the row of the own machine.
  This is a local write, not an op, and it never fails the search.
- If the own rows changed, sync pushes them as `stats/<machine_id>.json.age`. This is
  an age-encrypted JSON map of memory id to last recall time. Sync reads the other machines'
  stats objects and stores them under their machine id. A stats error does not stop
  the op push.
- The migration sets `meta.recall_since` to the time it runs. Last seen is the latest of: any
  machine's recall, `updated_at`, and `recall_since`. So the first run after an upgrade
  archives nothing, and a restored or edited memory starts a new period.

`muninn condense [--dry-run] [--archive-after 4320h]`:

1. If a remote is configured, sync first. This brings fresh stats and archives from
   other machines.
2. Archive every `approved` memory with `Keep` false whose last seen is older than
   `archive-after`. Conflict copies are skipped. The reason is
   `not recalled since <date>`.
3. Print each archived memory with its reason and the restore command. Push the
   archive ops with a second sync.

`archive-after` is also a config key.

### Plan B: condensing

Fields and statuses:

- New field `Replaces` (list of memory ids). Schema version 2 adds the column
  `replaces`.
- A merge proposal is a memory with `status=candidate`, `source=distilled` and
  `Replaces` set. Search and default `list` do not show it.

Clustering:

- Only `approved` memories. A memory that a pending candidate replaces is skipped.
- Groups never mix projects. A merge only joins memories with the same `Project`
  (global memories form their own group).
- Greedy and deterministic: walk the memories oldest first. For each memory that is
  not yet in a cluster, search with its title and tags in its own project. The
  cluster is the memory plus up to 5 hits that are not yet in a cluster. Clusters of
  one are skipped.
- A cluster whose id set equals the `Replaces` set of a rejected candidate is skipped.
- `--max-clusters` (default 20) caps the agent calls per run.

Agent contract (ADR 0007):

- Config key `condense-agent`, for example `claude -p`. No default. Without it,
  `muninn condense` runs only the Plan A rule and says so.
- muninn runs the command with `sh -c`, once per cluster, with a timeout of 5 minutes.
  Stdin holds a fixed prompt and the cluster as JSON. Stdout must hold one JSON object:

```json
{
  "merge": [{"replaces": ["<id>", "<id>"], "title": "", "body": "", "applicability": "", "kind": "", "tags": []}],
  "archive": [{"id": "<id>", "reason": "superseded by <id>"}]
}
```

- muninn reads the text from the first `{` to the last `}`. If the output fails
  validation, muninn skips the cluster and reports it.
  - Every id must come from the cluster.
  - A merge replaces 2 or more distinct ids.
  - An id is in at most one action.
  - Each synopsis passes `Validate`.
  - Each archive has a reason.
- Merges become candidates. Archives apply at once, except for memories with `Keep`.
- The docs warn that `claude -p` sends plaintext memories to the Anthropic API.

Review commands (CLI only):

- `muninn review` lists pending candidates, each with the titles it replaces.
- `muninn approve <id>`: the candidate becomes `approved`, and each replaced memory is
  archived with reason `merged into <id>`. If a replaced memory changed after the
  candidate was made, approve refuses and says to reject and run condense again.
- `muninn reject <id>`: the candidate becomes `rejected` and stays as the record that
  stops the same proposal.
- If candidates wait, the session-start hook adds one line: tell the user to run
  `muninn review`.

Purge: a synopsis holds text of the memories it replaces. If a live memory of any status
(rejected candidates included) names an id in `Replaces`, `PurgeTargets` refuses that id. The exception is a
purge that also names the derived memory. The error names the derived memory.

## Left to the builder

The prompt wording, output layout, error wording, and file splits inside the packages.
