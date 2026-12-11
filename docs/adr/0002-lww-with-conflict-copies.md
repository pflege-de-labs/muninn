# Last-writer-wins merge with conflict copies for concurrent edits

* Status: accepted
* Date: 2026-12-08

## Context and Problem Statement

Machines edit the same memory offline. All machines must converge, and no sync may
silently discard another machine's edit.

## Considered Options

1. Last-writer-wins (LWW) only.
2. LWW plus conflict copies for concurrent losers.
3. Manual merge on every divergence.

## Decision Outcome

Chosen option 2. The higher `(version, machine_id)` wins, where `version` is a hybrid
logical clock so a local edit made after seeing a remote one always wins despite clock
skew. A losing snapshot that was not built on the winner's parent (`winner.base_version <
loser.version`) is kept as a `status=conflict` row with a deterministic id, so every
machine derives the identical copy. Stale losers are dropped. The user resolves with
`muninn resolve` or edit + rm; agents never resolve conflicts.

### Consequences

* Good: deterministic convergence; nothing lost silently.
* Good: conflicts are rare and surfaced only on request or via `memory_get`.
* Bad: detection looks only at the winner's direct parent (accepted gap).
* Bad: the user must resolve copies by hand.
* Note: [ADR 0006](0006-archive-automatically-review-merges.md) adds two no-copy rules, for archived losers and for identical content.

## Pros and Cons of the Options

### LWW only

* Good: simplest.
* Bad: silently loses concurrent edits, violating the anti-goal.

### Manual merge always

* Bad: blocks sync and burdens the user on every stale write.
