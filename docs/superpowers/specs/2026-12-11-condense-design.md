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
- New field `ReplacedVersions` (memory id to version). It records the version of each
  replaced memory when the candidate is made. Schema version 2 also adds the column
  `replaced_versions`.
- A merge proposal is a memory with `status=candidate`, `source=distilled` and
  `Replaces` set. Search and default `list` do not show it.
- Candidates and rejected candidates cannot be edited. `muninn approve` and
  `muninn reject` are the only way to change them. Resolving a conflict copy keeps the
  status of a candidate or rejected original.
- The Plan A stale rule skips memories that a pending candidate replaces, so a
  proposal never loses its memories while it waits for review.

Clustering:

- Only `approved` memories. A memory that a pending candidate replaces is skipped.
- Groups never mix projects. A merge only joins memories with the same `Project`
  (global memories form their own group).
- Greedy and deterministic: walk the memories oldest first. For each memory that is
  not yet in a cluster, search its own project once for each word of its title and
  tags. Words shorter than 3 letters and common English stopwords do not count. The
  search also matches the body. A hit joins the cluster if it shares at least 2
  distinct words with the memory. The cluster is the memory plus up to 5 such hits
  that are not yet in a cluster. Clusters of one are skipped.
- One search per word is needed because `Search` requires every word to match. A
  search for the whole title finds only the memory itself.
- A cluster whose id set equals the `Replaces` set of a rejected candidate is skipped.
  A merge whose `Replaces` set equals a rejected set is dropped too, also inside a
  larger cluster.
- A cluster that changed nothing is not sent again until one of its memories changes.
  This covers a cluster with no proposal, and a cluster whose proposals were all
  dropped as rejected or as archives of kept memories. Its signature is the sorted
  list of `id:version` pairs, stored in the local meta key `condense_untouched`. This
  list does not sync.
- `--max-clusters` (default 20) caps the agent calls per run.

Agent contract (ADR 0007):

- Config key `condense-agent`, for example `claude -p`. No default. Without it,
  `muninn condense` runs only the Plan A rule and says so.
- muninn runs the command with `sh -c`, once per cluster, with a timeout of 5 minutes.
  The command runs in its own process group, and the whole group is killed at the
  timeout. Stdin holds a fixed prompt and the cluster as JSON. Stdout must hold one
  JSON object:

```json
{
  "merge": [{"replaces": ["<id>", "<id>"], "title": "", "body": "", "applicability": "", "kind": "", "tags": []}],
  "archive": [{"id": "<id>", "reason": "superseded by <id>"}]
}
```

- muninn reads the text from the first `{` to the last `}` and refuses unknown JSON
  fields. If the output fails validation, muninn skips the cluster and reports it.
  - Every id must come from the cluster.
  - A merge replaces 2 or more distinct ids.
  - An id is in at most one action.
  - Each synopsis passes `Validate`.
  - Each archive has a reason of at most 200 characters without control characters.
- Stdout is capped at 1 MiB, and a longer answer skips the cluster. Stderr is cut at
  64 KiB. Control characters in stderr become spaces before muninn prints it.
- The agent is isolated from the user's own agent setup (ADR 0007):
  - It runs in the system temp directory, so project settings and instructions of the
    current directory do not apply.
  - Its environment holds `MUNINN_CONDENSE_AGENT=1`. With this marker, every
    `muninn hook` command prints nothing, and `muninn mcp` refuses to start.
- Merges become candidates. Archives apply at once, except for memories with `Keep`.
  muninn checks `Keep` again when it writes the archive, because a sync can restore the
  memory while the agent runs.
- The docs warn that `claude -p` sends plaintext memories to the Anthropic API.

Review commands (CLI only):

- `muninn review` lists pending candidates, each with the titles it replaces.
- `muninn approve <id>`: the candidate becomes `approved`, and each replaced memory is
  archived with reason `merged into <id>`. If the version of a replaced memory differs
  from the one in `ReplacedVersions`, or the memory is no longer approved, approve
  refuses and says to reject and run condense again. This also catches an edit from
  another machine that arrives after the candidate.
- `muninn reject <id>`: the candidate becomes `rejected` and stays as the record that
  stops the same proposal.
- If candidates wait, the session-start hook adds one line: tell the user to run
  `muninn review`.
- If one machine approves a candidate and another rejects it before they sync, the
  later decision wins and the other becomes a conflict copy. If the reject wins, the
  sync that applies it brings the replaced memories back as approved, without `Keep`.
  The restore is a logged op, so every machine converges.

Purge: a synopsis holds text of the memories it replaces. If a live memory of any status
(rejected candidates included) names an id in `Replaces`, `PurgeTargets` refuses that id. The exception is a
purge that also names the derived memory. Conflict copies of the purged memories do
not count, because the purge removes them too. The error names the derived memory.

## Left to the builder

The prompt wording, output layout, error wording, and file splits inside the packages.
