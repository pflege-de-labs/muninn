# Archive automatically, review merges

* Status: accepted
* Date: 2026-12-11

## Context and Problem Statement

Memories pile up: overlapping lessons, superseded ones, unused ones, notes about
temporary fixes. Recall gets noisy. Muninn must merge and retire memories without
silently rewriting lessons.

## Considered Options

1. A person reviews every merge and every retirement.
2. Split by risk: a person reviews merges, and retirement happens automatically as a
   reversible archive.
3. Everything automatic.

## Decision Outcome

Chosen option 2. A merge changes content, so it becomes a `candidate` that a person
approves or rejects. Retirement sets the new status `archived`. Search hides archived
memories, and `muninn restore` brings one back and sets `Keep`, which blocks any later
automatic archive. Rows stay in the database and on the remote. `muninn purge` stays
the only way to delete content.

ADR 0002 gets two exceptions. A losing `archived` snapshot makes no conflict copy, the
same as a losing tombstone. A losing snapshot with the same content as the winner makes
no conflict copy.

### Consequences

* Good: the review queue holds only merges, which are rare and need judgment.
* Good: older binaries hide archived memories, because their search returns only
  `approved`.
* Bad: an automatic archive can hide a memory that someone still needs. The condense
  output lists each archive with its restore command.
* Bad: an archive that beats a concurrent edit turns the edit into a conflict copy,
  the same as a delete that beats an edit.
