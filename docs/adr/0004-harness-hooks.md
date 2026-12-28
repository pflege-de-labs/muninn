# Integrate with agent harnesses through hooks calling the CLI

* Status: accepted
* Date: 2026-12-08
* Amended by: ADR 0008 (hooks write the local sessions table)

## Context and Problem Statement

Agents only load or save memories when they remember to use the MCP tools, so lessons
are often neither read at session start nor saved afterwards.

## Considered Options

1. Harness hooks (`SessionStart`, `Stop`) that call `muninn hook ...`.
2. MCP server instructions only (status quo).
3. Distill lessons from transcripts automatically.

## Decision Outcome

Chosen option 1. `muninn hook session-start` prints the approved, non-deleted memories
of the current project and global scope (newest first, max 50, 8000 bytes) as plain text
context, framed as reference data rather than instructions, with titles sanitized so they
cannot close the wrapper tag. Open conflict copies are only counted, with a pointer to
`muninn list --conflicts`. `muninn hook stop` blocks once with a reminder when the last
turn edited files or had a failing tool call and no `memory_save`/`memory_update` call;
it never fires again while `stop_hook_active` is set. The stop heuristic reads Claude
Code's undocumented transcript format, so other harnesses get no reminder.

Hooks fail open (stderr message, exit 0), read only the local database, never sync and
never create the database or config.

### Consequences

* Good: memories reach every session and lessons get a prompt to be saved.
* Bad: each reminder costs one extra agent turn; the transcript format may change.
* Bad: injected memories are agent-written text in the context, so the data framing is
  mitigation only, not a guarantee.

## Pros and Cons of the Options

### MCP instructions only

* Bad: agents forget; nothing runs deterministically.

### Transcript distillation

* Good: no agent cooperation needed.
* Bad: needs an LLM and a review step for candidates; kept on the roadmap.
