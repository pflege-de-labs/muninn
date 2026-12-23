# Session distilling design

## Intent

Agents save a lesson only when they remember to. The stop hook reminds them, but the
agent can ignore the reminder, and the hook only reads the last turn. Lessons from
the rest of the session are lost. This feature reads finished Claude Code sessions,
lets an agent draft lessons from them, and puts each draft in the review queue. A
person decides what becomes a memory.

## Goals

- Record every Claude Code session that runs with the muninn hooks.
- `muninn distill` sends each recorded session that is not distilled yet to the
  configured agent. Each lesson it finds becomes a draft for `muninn review`.
- A draft does not repeat a memory that already exists.
- Claude Code deletes transcripts after `cleanupPeriodDays` (default 30). The
  session-start reminder warns before a recorded session reaches that age.

## Non-goals

- Copies of transcripts. Muninn stores only the path. A transcript that Claude Code
  deleted is lost to distilling.
- Automatic runs. Distilling costs one model call per session, so it runs only when
  the user starts it.
- Transcripts of other harnesses. Codex comes later.
- Changes to the stop hook reminder. It stays as it is.
- Updates to existing memories. A draft is always a new memory.

## Anti-goals

- A lesson that becomes an approved memory without a person seeing it.
- A secret from a transcript that reaches the remote or another machine without review.
- A hook that slows down or breaks a session.
- A session that is distilled twice and gives duplicate drafts.

## Approaches

When distilling runs:

1. A manual command, `muninn distill`. The user controls cost and API calls. Chosen.
2. After each session, started by the session-end hook in the background. No effort
   for the user, but a model call for every session, even sessions with nothing to
   learn.

How a session survives until it is distilled. No Claude Code hook runs before its
transcript cleanup.

1. Record the path and warn. Hooks record the transcript path. The session-start
   reminder counts the waiting sessions and warns before the oldest one expires.
   Chosen by the user.
2. Copy at session end. The session-end hook stores an encrypted copy. Nothing is lost,
   but transcripts are often several MB, hold secrets, and the hook has 1.5 seconds.
3. Raise `cleanupPeriodDays`. Simple, but it depends on a setting outside muninn.

Where drafts live before review:

1. Local until approved. Drafts stay in a local table and never sync. Approving one
   creates a normal memory, which syncs. Chosen by the user.
2. Synced like merge proposals. Review works from every machine, but a draft with a
   secret reaches the remote op log, and only `muninn purge` removes it there.

`muninn distill` and `muninn condense` are separate commands (user decision). They
share the agent setting and the agent isolation of ADR 0007.

## Design

### Recording

- New local table `sessions`, added by schema version 3. It is local to the machine,
  because transcripts are local files. It is not in the op log, and sync does not touch
  it. Schema version 3 also adds the local `drafts` table (see Drafts).
  - `id`: the Claude Code `session_id`.
  - `path`: the `transcript_path`.
  - `project`: the project id that `project.Detect` finds for the hook's `cwd`. Empty
    for a session outside a project.
  - `first_seen`, `last_seen`, `ended_at` (zero until the session ends).
  - `distilled_size`: the transcript size in bytes at the last distill run. Zero means
    not distilled.
  - `state`: `pending`, `done` or `lost`.
- `muninn hook stop` records the session on every call, before its reminder check. It
  inserts the row or updates `path` and `last_seen`. A row in state `done` goes back to
  `pending` when the transcript is now larger than `distilled_size`, because the user
  resumed the session.
- New `muninn hook session-end` sets `ended_at` and records the session the same way.
  It does nothing else, so it stays far below the 1.5 second budget of SessionEnd.
- Recording is the first write from a hook. ADR 0004 says that hooks read only. A new
  ADR 0008 amends it: hooks write the local `sessions` table and nothing else. They
  still never create the database, never sync, and fail open.
- Hooks inside the agent of `muninn condense` or `muninn distill` stay silent, as today
  (`MUNINN_CONDENSE_AGENT=1`). So the agent's own sessions are never recorded.
- The README hook example adds the `SessionEnd` hook.

### Reminder

- The session-start hook adds one line when sessions wait, counted over all projects
  on this machine: `<n> sessions wait for distilling: tell the user to run "muninn distill".`
- If the oldest waiting session is older than `transcript-days` minus 7 days, the line
  adds: `The oldest one is deleted by Claude Code in <d> days.`
- New configuration key `transcript-days`, default 30. It mirrors `cleanupPeriodDays`.
  Muninn does not read Claude Code's own settings.

### `muninn distill [--dry-run] [--max-sessions 10]`

1. If no `condense-agent` is configured, it says so and stops.
2. It picks `pending` sessions, oldest first, up to `--max-sessions`. It skips a session
   whose `last_seen` is less than 30 minutes old and that has no `ended_at`, because
   it is probably still running.
3. If the transcript file is gone, the session becomes `lost` and the report says so.
4. It reads the transcript from byte `distilled_size` to the end. Only the new part of
   a resumed session goes to the agent.
5. It extracts the text the agent needs (see Extract). A part with no tool call is
   marked `done` without an agent call.
6. It sends the agent a fixed prompt, the extract, and the known lessons of the
   session's project and of global scope (title and applicability). Known lessons are
   approved memories, pending drafts, and rejected drafts. Drafts made earlier in the
   same run count. The prompt tells the agent to skip lessons that these cover, and to
   leave out secrets, hostnames and personal data.
7. It checks the answer and creates one draft per lesson. Then it sets
   `distilled_size` to the size it read and the state to `done`. It does this also when
   the agent found no lesson.
8. With `--dry-run`, it prints the drafts and changes nothing.
9. It does not sync, because drafts are local.

The agent answers with one JSON object:

```json
{"lessons": [{"title": "", "body": "", "applicability": "", "kind": "", "tags": [], "global": false}]}
```

The answer is parsed and checked like a condense answer: the text from the first `{`
to the last `}`, unknown fields refused, stdout capped at 1 MiB. Each lesson must pass
`Validate`. At most 5 lessons per session. A failed answer leaves the session
`pending` and the report names it, so the next run tries again.

### Extract

The agent gets the conversation, not the files the session read.

- User prompts and the assistant's text, in order.
- Each tool call as its name plus the first 200 characters of its input.
- The first 2 KiB of each tool result that is an error.
- `memory_save` and `memory_update` calls in full, so the agent sees what the session
  already saved.
- Sidechain (subagent) entries and meta entries are left out.
- If the extract is larger than 200 KiB, it keeps the first user prompt and the last
  part up to the limit. The report says that it cut the extract.

The transcript format is undocumented Claude Code internals, as for the stop hook. A line
that does not parse is skipped.

### Drafts

- New local table `drafts`: `id` (UUIDv7, like memory ids), `session_id`, `project`,
  `title`, `body`, `applicability`, `kind`, `tags`, `created_at`, `state` (`pending` or
  `rejected`). It is not in the op log, and sync does not touch it. Its `project` is the
  session's project, or global if the agent set `global`.
- `muninn review` lists pending drafts after the merge proposals. Each draft shows
  `from session <date>`, with the session's `first_seen` date, in place of the
  `replaces` lines.
- `muninn approve <id>` on a draft creates a memory with `status=approved` and
  `source=distilled` from the draft's fields, through the normal create path, so it
  syncs. Then it deletes the draft row.
- `muninn reject <id>` on a draft sets `state=rejected` and empties `body`. The title and
  applicability stay, so later runs skip the lesson. The body goes, because it is the
  part most likely to hold a secret.
- To change a draft, the user approves it and then runs `muninn edit`.
- The session-start line about waiting proposals counts merge proposals and pending
  drafts. Its text changes from "merge proposals" to "proposals".
- Drafts are not memories: search, list, the MCP tools and `muninn purge` do not see
  them.

Calls made by the designer, not the user:

- A resumed session keeps its `session_id` and its file, so only the new part goes to
  the agent. A forked session (`--fork-session`) gets a new id, and its copied history
  goes to the agent again. The known lessons make the agent skip repeats. A rare
  duplicate in review is accepted, in place of tracking every transcript entry.
- Archived memories are not known lessons. A lesson that comes back after its memory
  was archived is a new draft, and review decides.

### Privacy

The agent command receives plaintext session text. With `claude -p` it goes to the
Anthropic API, the same place the session itself went. A transcript can still hold
secrets that the user typed or that a tool printed. The README says so next to the
distill section. Drafts stay on the machine until a person approves them, so the
remote and the other machines never see an unreviewed draft.

## Left to the builder

The prompt wording, the report layout, the error wording, the file split inside the
packages, and whether the extract code lives in `cmd/muninn` or a new package.
