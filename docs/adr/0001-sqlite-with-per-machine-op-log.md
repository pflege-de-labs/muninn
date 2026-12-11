# SQLite with FTS5 locally and a per-machine append-only op log for sync

* Status: accepted
* Date: 2026-12-08

## Context and Problem Statement

Agents need fast, ranked recall of memories, and several machines must be able to write
concurrently and sync through user-owned object storage without a server.

## Considered Options

1. One Markdown file per memory, mirrored to S3 as a folder.
2. SQLite + FTS5 locally, per-machine append-only change log in the remote.
3. Litestream-style SQLite replication.

## Decision Outcome

Chosen option 2. Each machine writes every mutation to an `ops` table in the same
transaction as the row, and pushes its own segments to `ops/<machine_id>/`. Machines
only read each other's folders, so there are no cross-machine write conflicts. Pure-Go
`modernc.org/sqlite` keeps the build cgo-free.

### Consequences

* Good: transactional local store, bm25-ranked search, no write conflicts in the remote.
* Good: ops are logged even without a remote, so enabling sync later pushes full history.
* Bad: more code than option 1 (log replay, merge).
* Bad: a new machine replays all history; compaction is deferred (see roadmap).
* Bad: old op content stays in remote segments until a purge rewrites them (see ADR 0005).

## Pros and Cons of the Options

### Markdown files + folder mirror

* Good: human-readable, trivial concurrency.
* Bad: linear keyword scan, weak ranking.

### Litestream-style replication

* Bad: single writer; cannot merge changes from several machines.
