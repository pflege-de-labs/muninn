# Hooks record sessions so that muninn can distill them later

* Status: accepted
* Date: 2026-12-28

## Context and Problem Statement

Agents often forget to save a lesson. The stop hook reminds them, but the
agent can ignore the reminder, and the hook reads only the last turn. So lessons from
the rest of the session are lost. A later run can read the whole transcript. Claude Code
deletes transcripts after `cleanupPeriodDays` (default 30), and no hook runs before
that cleanup.

## Considered Options

1. Hooks record the transcript path, and the session-start reminder warns before the
   oldest waiting session expires.
2. The session-end hook copies each transcript.
3. The user raises `cleanupPeriodDays`.

## Decision Outcome

Chosen option 1. `muninn hook stop` and `muninn hook session-end` write the session id,
transcript path and project to a local `sessions` table. Hooks write nothing else. They
still never create the database, never sync, and fail open. This amends ADR 0004, which
said that hooks only read.

`muninn distill` sends the conversation text of each new session to the
`condense-agent` of ADR 0007, with the same isolation. Each lesson becomes a draft in a
local table. A draft never syncs. A person must approve it before it becomes a memory.

### Consequences

* Good: lessons survive an ignored reminder.
* Good: the remote and other machines never see a draft that nobody reviewed.
* Bad: hooks now write to the database.
* Bad: the transcript format is undocumented Claude Code internals and can change.
* Bad: the agent receives plaintext session text, which can hold secrets.
* Bad: a transcript that Claude Code deletes before distilling is lost.
* Bad: you can review a draft only on the machine that made it.

## Pros and Cons of the Options

### Copy at session end

* Good: nothing expires.
* Bad: transcripts are often several MB and hold secrets, and the hook has little time.

### Raise cleanupPeriodDays

* Good: no new code.
* Bad: it depends on a configuration outside muninn and records no sessions.
