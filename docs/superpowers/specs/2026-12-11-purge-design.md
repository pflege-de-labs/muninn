# `muninn purge` design

## Intent

An agent saved a secret in a memory. `muninn rm` only writes a tombstone. The old
content stays in the local `ops` table and in free pages of the SQLite file. It also
stays in the encrypted segments on the remote. `muninn purge <id>...` removes that content from
every place muninn controls.

## Goals

- After a purge, no muninn-controlled copy holds the content: the local database file
  and its WAL, and every segment on the remote, including segments of machines that
  never sync again.
- Other machines remove the memory and scrub their own database at their next sync.
- A purge also covers every conflict copy of the memory (rows whose `conflict_of` is a
  purged id), including copies that a peer creates after the purge.
- A purge works on a memory that `muninn rm` already deleted.
- A rerun of the same purge works, also after the local row is gone. If some segments
  failed to rewrite, the user retries this way.

## Non-goals

- Old S3 object versions, folder-sync history (Dropbox, Syncthing), and backups. The
  docs tell the user to delete those.
- An MCP tool. Purge is irreversible, so only a person starts it from the CLI.
- Machines that run a muninn version without purge. They keep the row and can upload
  it again (for example through `muninn reidentify`). The docs say: upgrade every
  machine, then purge.

## Anti-goals

- A purge that reports success while a segment still holds the content.
- A sync that pulls the content back in after a purge.

## Approaches

1. Each machine rewrites only its own segments (the roadmap sketch). This keeps the
   single-writer rule of ADR 0001, but a retired or wiped machine keeps the secret on
   the remote forever.
2. The purging machine rewrites every affected segment of every machine. When another
   machine sees the purge, it also rewrites its own segments. Chosen by the user.
   It covers retired machines. The second pass covers a peer that pushed during the
   purge. ADR 0005 records the exception to the single-writer rule.

## Design

### Placeholder op

A rewritten segment cannot drop an op. `fetch` rejects a segment whose op count or seqs
do not match its key, and `checkOwnHistory` compares the memory id and version per seq.
So each purged op becomes a placeholder, which is a tombstone without content.

| Field group | Fields |
|---|---|
| Kept | `ID`, `ConflictOf`, `Status`, `CreatedAt`, `UpdatedAt`, `Version`, `BaseVersion`, `UpdatedBy` |
| Emptied | `Project`, `Title`, `Body`, `Applicability`, `Kind`, `Tags`, `Source` |
| Set | `Deleted=true` |

Older binaries accept the placeholder without a format change: `Validate` passes every
tombstone, and `applyTx` needs only `ID` and `UpdatedBy`. If they already applied the
real op, the placeholder has the same version key and is a no-op. A machine that
bootstraps from the remote gets a content-free tombstone.

### Remote layout

```
<prefix>/purges/<uuid>.json.age
```

One immutable object per purge run: age-encrypted JSON `{"IDs": ["<id>", ...]}`. The
random name shows only that a purge happened, so object names still show only machine
ids, sequence numbers, and now random purge ids.

### Local store

- Table `purged(id TEXT PRIMARY KEY)`. `applyTx` skips an op whose `ID` or `ConflictOf`
  is in it. The skip catches segments that are not rewritten yet and conflict copies
  made after the purge.
- `meta` key `purge_done:<marker key>` records a marker that this machine finished.
- Purging ids: add the ids and their conflict copy ids to `purged`, delete those rows,
  and replace the payload of every local op for them with the placeholder
  (`op='purged'`). The blanked `ops` matter because a remote switch or `reidentify`
  pushes the local log again.
- Scrub: `secure_delete` on for every connection, FTS5 `optimize`, then
  `wal_checkpoint(TRUNCATE)`. A test that searches the raw `muninn.db` and `-wal`
  bytes decides whether this is enough. If it is not, add `VACUUM`.

### Sync

After the recipient check and before the pull, the sync lists `purges/`. For each
marker without `purge_done`, it does these steps:

1. Decrypt the marker.
2. Purge its ids locally.
3. Rewrite the own segments that hold a purged op.
4. Set `purge_done`.

If a marker cannot be read, the sync stops with no pull and no push. A pull can bring
the content back.

### `muninn purge <id>... [--yes]`

- Without `--yes`: list the rows to remove (tombstones and conflict copies
  included) and the warnings, then exit. Nothing changes.
- An id that is neither a local row nor already purged fails with "run `muninn sync`
  first".
- With `--yes` and a remote: under the sync lock and after the recipient check, put the
  marker, purge locally, then read every segment of every machine and rewrite each one
  that holds a purged op. If every segment was read and rewritten, set `purge_done`.
  Print the counts. If any segment failed, exit non-zero and tell the user to rerun.
- With `--yes` and no remote: purge locally only.
- Print the limits: other machines scrub at their next sync, upgrade them first, and
  S3 versions, folder-sync history and backups keep old copies.

## Left to the builder

Error wording, output layout, and file splits inside the packages.
