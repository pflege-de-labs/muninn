# muninn — private shared memory for coding agents

Date: 2026-12-08 · Status: approved design, pre-plan

## Intent

Coding agents (Claude Code, Codex, Cursor, OpenCode, …) forget everything between
sessions and across harnesses. Beacon (beacon.sh) solves this with cross-agent memory
behind an MCP server, but stores agent data on its service and uses it for training.
muninn gives the same capability while the data stays on the user's machines, optionally
synced between machines through storage the user owns (S3 or S3-compatible), encrypted
client-side so the storage provider cannot read it.

## Goals

- Agents save and recall reusable lessons (workflows, corrections, debugging patterns,
  gotchas, conventions) through MCP, scoped per repository or global.
- Works fully offline / local-only with zero config beyond `muninn init`.
- Optional multi-machine sync via S3 (AWS, MinIO, R2, …) or a `file://` folder
  (NAS, Syncthing). Concurrent writes from several machines merge without loss.
- Sync data encrypted with age before it leaves the machine.
- Human can review, edit and delete memories from the CLI.

## Non-goals (v1)

- Recording agent sessions and distilling them into memory (Beacon's trace pipeline).
  Planned later; v1 only reserves room for it (see "Later: session recording").
- Snapshot/compaction of the remote change log.
- Purging content from the remote (see `docs/roadmap.md`).
- Semantic/vector search.
- Metrics/health probes: muninn is not a daemon, each agent spawns it per session.
- Windows support (file locking uses flock; macOS + Linux only).

## Anti-goals

- Any network call other than to the user-configured remote.
- Plaintext memory content in the remote.
- One machine's sync silently overwriting another machine's changes: concurrent edits
  are kept as conflict copies (see Conflicts).

## Approaches considered

1. **One Markdown file per memory + folder mirror to S3.** Human-readable, trivial
   concurrency; search is a linear keyword scan. Not chosen.
2. **SQLite + FTS5 locally, per-machine append-only change log in S3.** Better search
   ranking, transactional local store; more code (log replay, merge). **Chosen by the
   user.**
3. Litestream-style SQLite replication. Rejected: single writer, cannot merge machines.

## Architecture

Single Go binary `muninn`. No long-running daemon: each agent launches `muninn mcp` over
stdio; several such processes may run concurrently on one machine against the same DB.

```
agent ──stdio MCP──▶ muninn mcp ─┐
agent ──stdio MCP──▶ muninn mcp ─┼─▶ SQLite (WAL) ──sync──▶ remote: ops/<machine>/*.age
you   ──CLI────────▶ muninn ...  ─┘
```

### Local store

- Path: `$XDG_DATA_HOME/muninn/muninn.db` (default `~/.local/share/muninn/muninn.db`, also
  on macOS). Pure-Go driver `modernc.org/sqlite` (no cgo), WAL mode, `busy_timeout`.
- Tables (builder may refine columns):
  - `memories(id, project, title, body, kind, applicability, tags, source, status,
    created_at, updated_at, version, updated_by, deleted)`
    - `id`: UUIDv7 string.
    - `project`: normalized repo id or `""` for global.
    - `kind`: `workflow|correction|debugging_pattern|gotcha|convention`.
    - `tags`: JSON array.
    - `source`: `agent|human` now; `distilled` reserved.
    - `status`: `approved`, `conflict`, `archived`; `candidate|rejected` reserved. Archived memories sync as usual and stay out of search.
    - `conflict_of`: for `status=conflict`, the id of the memory it conflicts with.
    - `version` + `updated_by`: last-writer-wins key (see Sync).
    - `base_version`: version this edit was made from (0 on create); see Conflicts.
    - `deleted`: tombstone flag; row kept so deletes sync and win/lose by version.
  - `memories_fts`: FTS5 over title, body, applicability, tags (external content,
    kept in sync with triggers).
  - `ops(seq, memory_id, op, version, payload)`: this machine's change log, one row
    per local mutation, `payload` = full memory JSON snapshot (or tombstone).
  - `meta(key, value)`: `machine_id`, `pushed_seq`, `clock`, `remote_url`, and
    per-remote-machine `applied_seq:<machine_id>`.
- `machine_id` is random, generated on first DB creation and stored **in the DB**, so a
  wiped DB becomes a new machine and never reuses another log's sequence numbers.
- Every local mutation (memory row + op row + clock bump) happens in one
  `BEGIN IMMEDIATE` transaction (DSN `_txlock=immediate`, WAL, `busy_timeout=5000`), so
  concurrent processes queue instead of failing with `SQLITE_BUSY`.
- Ops are written even in local-only mode, so enabling sync later pushes full history.

### Versions / clock

`version` is a hybrid logical clock value (int64 unix nanos): on each local write
`version = max(now, meta.clock + 1)`; applying a remote op sets
`meta.clock = max(meta.clock, op.version)`. A local edit made after seeing a remote edit
always wins over it, even with clock skew. Conflict rule: higher `(version, machine_id)`
wins, applied identically on every machine → all machines converge.

### Conflicts

Each op snapshot carries `base_version`. When applying a remote op to an existing row,
the losing snapshot is a **concurrent** edit (not merely stale) if the winner was not
built on it: `winner.base_version < loser.version`. Stale losers are discarded;
concurrent losers are kept as a conflict copy:

- New memory row, `status=conflict`, `conflict_of=<memory id>`, content of the loser.
- Id deterministic: UUID derived from hash(memory id, loser version, loser machine).
- The copy op carries the **loser's** `(version, updated_by)` and `base_version`, not
  the local clock, so every machine that detects the conflict emits an identical op.
  It is logged in `ops` so it also reaches machines that never see the pair directly.
- Applying an op whose `(version, machine)` equals the existing row's is a no-op.
- No copy if a row with the copy's id already exists (tombstones included), so a
  resolved conflict never comes back, also on a machine bootstrapping from history.
- Never copy a `status=conflict` row (no copies of copies), never copy a losing
  tombstone (an edit beating a delete loses nothing).
- Never copy a losing snapshot with `status=archived`, and never copy a loser whose content and status equal the winner's.
- A delete that beats a concurrent edit: the original stays deleted, the edit becomes
  a conflict copy. `muninn resolve` on it restores the original with the copy's content.
- Excluded from search. Shown by `muninn list --conflicts` and by `muninn show <id>` of
  the original. Resolved by the user: `muninn edit` the original, then `muninn rm` the
  copy, or `muninn resolve <copy-id>` (copy's content becomes the new version of the
  original, undeleting it if needed, and the copy is tombstoned).
- The MCP server mentions open conflicts in `memory_get` output for that memory, so an
  agent can tell the user; agents do not resolve conflicts themselves.

Known gap (accepted): detection only looks at the winner's direct parent.

### Projects

Project id = `origin` remote URL of the git repo containing the working directory,
normalized so every clone matches: strip scheme, credentials and `.git`, turn
`git@host:org/repo` into `host/org/repo`, lowercase host
(e.g. `github.com/org/repo`). Git repo without `origin`: absolute path of the repo
toplevel (machine-local; acceptable). Not in a git repo: no project → global only.
`muninn mcp` resolves it once from its working directory; tools may override it.

### Remote layout and sync

Remote URL in config: `s3://bucket/prefix` or `file:///path`. Both implement one small
object-store interface (put, get, list by prefix).

```
<prefix>/recipient
<prefix>/ops/<machine_id>/<first_seq:020d>-<last_seq:020d>.jsonl.gz.age
<prefix>/purges/<uuid>.json.age
<prefix>/stats/<machine_id>.json.age
```

Each machine writes only its own folder → no cross-machine write conflicts.
Purge markers list memory ids to scrub. Each machine applies them at its next sync.
A stats object holds one machine's last recall time per memory id, for `muninn condense`.

**Recipient:** `<prefix>/recipient` holds the age public key in plaintext. At the start
of every sync (after the lock) a machine writes it if missing (the first machine claims
the remote); if it differs from its own key, sync fails without pulling or pushing.
If it is missing but `ops/` has segments, the machine claims only if no segment is
encrypted to another key and at least one decrypts; otherwise sync fails without
claiming, pulling or pushing. A segment that fails to
decrypt during pull (wrong key) also skips the push.

**Remote switch:** `meta.remote_url` records the configured remote; when it changes,
`pushed_seq` is reset to 0 so the new remote receives the full log (re-push is idempotent).

**Lock:** a whole sync (pull + push) runs under a non-blocking `flock` on
`$XDG_DATA_HOME/muninn/sync.lock`; if another local process holds it, skip this round.

**Push:** read own ops with `seq > pushed_seq`
(bounded batch); JSONL → gzip → age-encrypt → put; on success set `pushed_seq`.
A crash after put but before updating `pushed_seq` re-pushes overlapping ops later;
applying an op twice is a no-op, so this is safe.
Before each put, own segments overlapping the batch are fetched; if any overlapping seq
holds a different (memory id, version), another database uses this machine id (copied
or restored DB) and the push is refused with a hint to run `muninn reidentify`.

**Reidentify:** `muninn reidentify` gives the DB a new `machine_id`, resets `pushed_seq`,
and replaces the own op log (restarting at seq 1) with one snapshot op per memory row
(tombstones and conflict copies included, keeping their version keys); peers apply them
idempotently. A process opened before it refuses to sync until restarted.

**Pull:** list `ops/`, for each other machine list its segments, fetch those with
`last_seq > applied_seq:<machine>` in order, decrypt, apply each op with the LWW rule
(remote ops are applied to `memories`/FTS but **not** added to the local `ops` log),
then advance `applied_seq` (per segment, in the same transaction as its ops).
A segment that cannot be read (missing key, wrong key, corrupt) stops the pull for that
machine without advancing `applied_seq`, and the error is reported; never skip it.

`file://` puts write a temp file and rename it, so folder-sync tools never see
half-written segments. S3 listing paginates and lists machine ids with a delimiter.

**When:** `muninn sync` (pull then push). Inside `muninn mcp`: sync in the background at
start (never blocks tool calls), every `sync-interval`, and a final push on shutdown
(stdin closed). Sync errors are logged to stderr and never crash the MCP server.
No remote configured → sync is a no-op (CLI `muninn sync` says so).

New machine bootstrap = pull replays every segment. Fine until history is large;
compaction (periodic encrypted snapshot + log trim) is deferred.

### Encryption

- `filippo.io/age`, X25519 identity at `$XDG_CONFIG_HOME/muninn/age.key` (mode 0600).
- `muninn init` creates it if missing; the user copies the same file to every other
  machine before its first sync.
- Segments are encrypted to the identity's recipient; decrypted with the identity.
- Remote configured but key missing → sync fails with a message telling the user to
  copy the key from a machine that already syncs (`muninn init` only on the first).
- Key differs from the remote's `recipient` → sync fails before pulling or pushing.
- Object names reveal machine ids and sequence numbers only, never content.

### S3

`aws-sdk-go-v2`. Credentials via the standard chain (env vars, shared config, SSO);
optional `profile`, `region`, custom `endpoint` and `path-style` for S3-compatible
stores. Bucket security (private, versioning) is the user's job; README recommends it.

## Interfaces

### MCP server (`muninn mcp`, stdio)

Official Go SDK `github.com/modelcontextprotocol/go-sdk`.

| Tool | Input | Output |
|------|-------|--------|
| `memory_search` | `query`, `kind?`, `project?`, `limit?` (default 5, max 50) | id, title, kind, project, applicability, snippet |
| `memory_get` | `id` | full memory incl. `status`, `conflict_of`, `open_conflicts` |
| `memory_save` | `title`, `body`, `kind`, `applicability`, `tags?`, `global?`, `project?` | id |
| `memory_update` | `id`, any of title/body/kind/applicability/tags | id (refused for conflict copies) |
| `memory_delete` | `id` | ok (refused for conflict copies) |

- Search scope: current project + global, `status=approved`, not deleted, ranked by
  FTS5 bm25. Query is tokenized and each term quoted (no raw FTS syntax from agents);
  terms are ANDed, and if that returns nothing, ORed.
- Saved by agent → `source=agent`, `status=approved`.
- Validation: required fields non-empty, `kind` from the enum, size caps
  (title ≤ 200 chars, body ≤ 16 KiB).
- Server `instructions`: search before non-trivial work and after failures that may
  have a known fix; save a lesson after a non-obvious fix or a user correction; search
  first to avoid duplicates and update instead; relay open conflicts to the user and
  never resolve them; never store secrets, credentials, hostnames, customer or
  personal data.

### CLI (kong)

- `muninn init` — create config (if missing), DB, age key; print next steps including
  `claude mcp add --scope user muninn -- muninn mcp` and equivalents.
- `muninn mcp` — stdio MCP server.
- `muninn sync` — pull + push, print counts.
- `muninn search <terms…>`, `muninn list [--scope project|global|all] [--conflicts]`
  (`--conflicts` defaults to all scopes), `muninn show <id>`.
- `muninn add` — flags for fields, body from `--body` or stdin; `source=human`.
- `muninn edit <id>` — memory as Markdown with YAML front matter in `$EDITOR`, parsed
  back on save; unchanged file → no op; if the memory changed meanwhile (e.g. synced in)
  the save is refused and the draft kept.
- `muninn rm <id>`.
- `muninn purge <id>... [--yes]` — remove content locally and from remote segments (CLI only).
- `muninn reidentify` — new machine id after copying or restoring the DB (see Sync).
- `muninn resolve <conflict-copy-id>` — take the copy's content as the new version of
  the original and delete the copy.
- `muninn man` (mango-kong), `muninn completion <shell>` (miekg/king).
- Global `--project` override; `--json` output on read commands.

### Config

`$XDG_CONFIG_HOME/muninn/config.yaml` (default `~/.config/muninn/config.yaml`), loaded via
kong's YAML config loader; every key also settable by flag.

```yaml
remote: s3://my-bucket/muninn     # or file:///Volumes/nas/muninn; omit = local only
s3:
  region: eu-central-1
  endpoint: ""                   # for MinIO/R2/etc.
  path-style: false
  profile: ""
sync-interval: 5m               # keys are hyphenated: they map to CLI flags
```

## Later: session recording and distilling

Session recording is not built. `muninn condense` now ships candidates and the review flow:
`status=candidate|rejected`, `source=distilled`, `muninn review`, `approve` and `reject`.
Search still returns only `approved`. A later `muninn record` (harness hooks writing traces
locally) and `muninn distill` (drafting lessons from traces) can file candidates the same way
and reuse the review commands. See `2026-12-11-condense-design.md`.

## Known limits (documented in README)

- `muninn rm` only tombstones; earlier content stays in encrypted remote segments.
  `muninn purge` removes it. See `2026-12-11-purge-design.md` for the design and limits.
- A copied or restored DB shares the original's machine id; sync refuses to push until
  `muninn reidentify` is run on one of them.

## Testing

- Store: CRUD, tombstones, FTS search incl. AND→OR fallback and query sanitizing.
- LWW: older/newer/equal-version-tiebreak/delete-vs-update cases; clock advance.
- Project URL normalization: table test (https, ssh, scp-style, credentials, `.git`).
- Sync: two (and three) DBs syncing through a `file://` remote in a temp dir,
  including concurrent edits → identical conflict copies on all machines, stale edits
  → no conflict copy, `muninn resolve`, deletes, re-push idempotency,
  wrong/missing key errors.
- MCP: in-process client against the server for each tool.
- S3 backend: thin; covered by the shared object-store test suite against MinIO via
  podman when available, skipped otherwise.

## Left to the builder

- Package layout, exact SQL, batch sizes, snippet length.
- Exact MCP tool descriptions and server instructions wording.
- Markdown/front-matter format of `muninn edit`.
- Output formatting of CLI commands.
