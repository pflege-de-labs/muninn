# Purge rewrites the segments of every machine

* Status: accepted
* Date: 2026-12-11

## Context and Problem Statement

`muninn purge` must remove a memory's content from the remote. ADR 0001 says each
machine writes only its own `ops/<machine_id>/` folder. A machine that is retired,
wiped or reidentified never syncs again, so it can never rewrite its own segments.

## Considered Options

1. Each machine rewrites only its own segments.
2. The purging machine rewrites every affected segment. When another machine sees
   the purge marker, it also rewrites its own segments.

## Decision Outcome

Chosen option 2. A purge is the only operation that writes into another machine's
folder. It overwrites an existing segment under the same key with the same seqs. Each
purged op becomes a content-free tombstone that keeps the op's version key.
Peers' `applied_seq` stays valid, and old binaries apply the placeholder as a no-op or
as a tombstone.

### Consequences

* Good: content leaves the remote also for machines that never sync again.
* Good: no new object layout for segments and no format change.
* Bad: a purge downloads and decrypts the whole remote history once.
* Bad: a peer that pushes during a purge can put content back. Its own rewrite at the
  next sync removes it again, so the remote is clean only after every live machine
  synced once.
* Bad: two machines can rewrite the same segment at the same time. For purges of
  different ids, the last writer can put the other purge's content back. `Syncer.Purge`
  detects a second marker that appears during its run and asks for a rerun. Only a
  remote lock or a conditional put closes this fully.
