# Roadmap

Not in v1. Ordered by expected value.

## `muninn purge <id>`

Remove a memory's content from the remote, e.g. after an agent saved a secret.
`muninn rm` only tombstones; old snapshots remain in encrypted segments.

Sketch: write a purge marker `<prefix>/purges/<memory_id>`. On sync each machine
deletes the memory locally, then rewrites any of **its own** segments containing ops
for that id, under the same object names (sequence ranges unchanged, so peers'
`applied_seq` stays valid). Bootstrapping machines skip ops for purged ids.
Docs must point out that S3 bucket versioning keeps old object versions.

## Remote log compaction

Periodic encrypted snapshot plus trimming of old segments, so new machines don't
replay the full history.

## Session recording and distilling

Record agent sessions locally (harness hooks) and distill lessons from them, filed as
`status=candidate`, `source=distilled` memories for human review. Schema already
reserves these values; search only returns `approved`.

## Remote reset command

Re-point a machine at a new or empty remote without stranding peers. Today, switching
a machine that has already pushed to an empty remote makes other machines wait for the
missing ops ("waiting for ops ..."); the workaround is copying the old segments over.
