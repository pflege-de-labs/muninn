# muninn

> Huginn ok Muninn<br>
> fljúga hverjan dag<br>
> Jörmungrund yfir;<br>
> óumk ek of Hugin,<br>
> at hann aftr né komi-t,<br>
> þó sjámk meir of Munin.
>
> O'er Mithgarth Hugin (Thought) and Munin (Memory) both<br>
> Each day set forth to fly;<br>
> For Hugin I fear lest he come not home,<br>
> But for Munin my care is more.
>
> — *Grímnismál* 20, Poetic Edda; translation by Henry Adams Bellows (1923)

Private, shared memory for coding agents (Claude Code, Codex, Cursor, ...).

Agents save and recall reusable lessons (workflows, corrections, debugging patterns,
gotchas, conventions) through MCP, scoped per repository or global. Hosted memory
services keep your agents' data on their servers; muninn keeps it in a local SQLite
file and, optionally, syncs it between your machines through storage you own, encrypted
client-side with [age](https://age-encryption.org) so the storage provider cannot read it.
It makes no network calls except to the remote you configure.

## Install

Homebrew (macOS/Linux): `brew install pflege-de-labs/tap/muninn`, or the script:

```sh
curl -fsSL https://raw.githubusercontent.com/pflege-de-labs/muninn/main/install.sh | sh
muninn init
```

The script installs to `~/.local/bin`, verifies the SHA-256 checksum and, if
`cosign` is on PATH, the signature. Set variables after the pipe, e.g.
`curl -fsSL … | MUNINN_VERSION=v0.1.0 MUNINN_INSTALL_DIR=/path MUNINN_SKIP_COSIGN=1 sh`
(`MUNINN_SKIP_COSIGN=1` skips signature verification).

Manual: download the archive for your OS/arch, `checksums.txt` and
`checksums.txt.sigstore.json` from [Releases](https://github.com/pflege-de-labs/muninn/releases), then:

```sh
sha256sum -c checksums.txt --ignore-missing    # macOS: shasum -a 256 -c checksums.txt --ignore-missing
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/pflege-de-labs/muninn/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
```

Alternatively: `go install github.com/pflege-de-labs/muninn/cmd/muninn@latest`.

`muninn init` creates the config, the database and an age key, then prints the
agent registration commands. macOS and Linux only. On additional machines, copy
`age.key` from the first machine before their first sync (see below).

## Agent setup

```sh
claude mcp add --scope user muninn -- muninn mcp     # Claude Code, all projects
codex mcp add muninn -- muninn mcp                   # Codex
```

Cursor: add `{"mcpServers":{"muninn":{"command":"muninn","args":["mcp"]}}}` to `~/.cursor/mcp.json`.

The server exposes `memory_search`, `memory_get`, `memory_save`, `memory_update` and
`memory_delete`. The project is the normalized `origin` URL of the git repo in the
working directory; outside a repo only global memories are used.

## Agent hooks

Hooks make agents use muninn without having to remember it: `session-start` injects
the approved memories for the current project and global ones (max 50, 8 KB) as context,
and `stop` asks the agent to save a lesson after a turn that edited files or hit an error.

Claude Code, `~/.claude/settings.json`:

```json
{
  "hooks": {
    "SessionStart": [{"hooks": [{"type": "command", "command": "muninn hook session-start", "timeout": 10}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "muninn hook stop", "timeout": 10}]}]
  }
}
```

Codex: add a `SessionStart` hook running `muninn hook session-start` to `~/.codex/hooks.json`
(the stop reminder reads Claude Code transcripts only). Based on the Codex hooks docs; not yet
tested with Codex.

Both hooks read the local database only and never fail the session. Memories pulled by
`muninn mcp`'s startup sync show up from the next session. Each stop reminder costs one
extra agent turn; drop the Stop hook if that is too much.

## CLI

| Command | Purpose |
|---|---|
| `muninn add --title --kind --applicability [--tag] [--global] [--body]` | Add a memory (body from stdin if omitted) |
| `muninn search <terms...> [--limit]` | Full-text search |
| `muninn list [--scope project\|global\|all] [--conflicts] [--archived]` | List memories (`--conflicts`: all scopes unless `--scope` given, `--archived`: archived ones in the scope, with their reason) |
| `muninn show <id>` / `edit <id>` / `rm <id>` | Inspect, edit in `$EDITOR`, delete |
| `muninn purge <id>... [--yes]` | Remove a memory's content here and on the remote (irreversible) |
| `muninn sync` | Pull then push |
| `muninn condense [--dry-run] [--max-clusters]` | Sync, archive memories nobody recalled for `archive-after`, propose merges with the `condense-agent`, then sync again |
| `muninn review` | List merge proposals with the memories each one replaces |
| `muninn approve <id>` / `reject <id>` | Accept a proposal and archive what it replaces, or reject it for good |
| `muninn restore <id>` | Bring an archived memory back and keep it |
| `muninn resolve <copy-id>` | Accept a conflict copy |
| `muninn reidentify` | New machine id after copying or restoring the database |
| `muninn man`, `muninn completion <shell>` | Man page, shell completions |

Kinds: `workflow`, `correction`, `debugging_pattern`, `gotcha`, `convention`.
Global flags: `--project` overrides the project id, `--json` for read commands.

## Configuration

`$XDG_CONFIG_HOME/muninn/config.yaml` (default `~/.config/muninn/`). Every key is also
a flag, so keys are hyphenated.

```yaml
remote: s3://my-bucket/muninn     # or file:///Volumes/nas/muninn; omit = local only
s3:
  region: eu-central-1
  endpoint: ""                    # MinIO, R2, ...
  path-style: false
  profile: ""
sync-interval: 5m                 # background sync in `muninn mcp`
archive-after: 4320h              # `muninn condense` archives memories not recalled for this long
condense-agent: ""                # command that merges similar memories (see Condensing); omit = no merging
```

Files: `age.key` (0600) in the config dir; `muninn.db` and `sync.lock` in
`$XDG_DATA_HOME/muninn/` (default `~/.local/share/muninn/`).

## Sync between machines

1. Use a private bucket (versioning is recommended) or a `file://` folder (NAS, Syncthing).
2. Run `muninn init --remote <url>` (or set `remote` in `config.yaml`); AWS credentials come from the standard chain.
3. Copy `age.key` from the first machine to the same path on every other machine
   before its first sync. Run `muninn init` there only after copying (it keeps an
   existing key). The first sync stores the key's public half as `recipient` in the
   remote; a machine with a different key is refused until you copy the right one,
   also while `recipient` is missing but segments exist (e.g. folder sync still copying).
4. Run `muninn sync`. `muninn mcp` also syncs at start, every `sync-interval` and on exit.

Switching `remote` just works: the next sync pushes this machine's full log to the new
remote.

Scope the IAM policy to the prefix:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject"],
     "Resource": "arn:aws:s3:::my-bucket/muninn/*"},
    {"Effect": "Allow", "Action": "s3:ListBucket",
     "Resource": "arn:aws:s3:::my-bucket",
     "Condition": {"StringLike": {"s3:prefix": ["muninn/*"]}}}
  ]
}
```

## Conflicts

Concurrent edits on two machines are never overwritten: the losing edit is kept as a
conflict copy and excluded from search.

1. `muninn list --conflicts` lists the copies (all scopes).
2. `muninn show <id>` on the original shows its open conflicts. If a delete beat the
   edit, the original is deleted and `show` reports it as not found; use the copy id
   from `list --conflicts`.
3. `muninn resolve <copy-id>` takes the copy's content; or `muninn edit` the original and `muninn rm` the copy.

## Retention

Run `muninn condense` to archive memories that nobody recalled for `archive-after` (180 days by default).

- A recall is a hit from `memory_search`, a `memory_get`, a `muninn search` hit or a `muninn show`. The session-start hook does not count.
- The last-seen time of a memory is the latest of its last recall on any machine, its last edit and the upgrade time. So the first `muninn condense` after an upgrade archives nothing.
- An archive is reversible. `muninn restore <id>` brings the memory back and sets keep, so it never archives automatically again.
- Archived memories still sync and still hold their content. `muninn purge` deletes content.
- `muninn condense` syncs before and after it archives. It fails if another sync runs at the same time.
- `muninn condense --dry-run` syncs and lists what a real run archives. It changes nothing.
- `muninn condense` archives in all projects. `muninn list --archived` shows only the current scope. Add `--scope all` to see every archived memory.
- You cannot edit an archived memory. Run `muninn restore <id>` first.
- Upgrade every machine and restart its running `muninn mcp` processes before you run `muninn condense`, `restore`, `review`, `approve` or `purge`. Older binaries record no recalls and drop keep.

## Condensing

Set `condense-agent` to let `muninn condense` merge similar memories. Without it, `muninn condense` only archives stale memories.

1. `muninn condense` first archives stale memories, as in Retention.
2. It then groups similar memories. A group never holds memories of two projects. Global memories form their own group.
3. For each group, it runs the agent with `sh -c`. The agent reads a prompt and the group as JSON on stdin and writes JSON on stdout. A run ends after 5 minutes, and muninn caps the output.
4. muninn checks the answer strictly. A group with a bad answer is reported and skipped. The other groups go on.
5. `--max-clusters` limits the groups per run (default 20). `--dry-run` shows the proposals and saves nothing. It still sends the memories to the agent, so it is not an offline check.

The agent can do two things:

- A merge becomes a proposal, a new memory that waits for your review. Nothing else changes yet.
- An archive happens at once, with the reason the agent gave. `muninn restore <id>` undoes it. A memory that you restored is never archived this way.

Review the proposals:

```sh
muninn review          # proposals, each with the memories it replaces
muninn approve <id>    # approve the proposal and archive the memories it replaces
muninn reject <id>     # keep a record, so muninn does not propose the same merge again
```

`muninn approve` archives the replaced memories with the reason `merged into <id>`. It refuses if one of them changed after the proposal. The session-start hook tells the agent when proposals wait for review.

If one machine approves a proposal and another rejects it before they sync, the later decision wins. The other decision shows as a conflict. If the reject wins, the next sync brings the replaced memories back.

Example, with the Claude Code CLI:

```yaml
condense-agent: claude -p --safe-mode --strict-mcp-config --tools ""
```

These flags turn off tools, MCP servers, hooks and other customizations, because the agent reads memory text that can contain instructions. Muninn also runs the agent in the temp directory and turns off its own hooks and MCP server there.

Warning: `claude -p` sends the plaintext of your memories to the Anthropic API. A local model keeps them on the machine. Muninn sends memories wherever the agent command sends them. Choose the command with this in mind.

`muninn purge` refuses a memory that a synopsis replaces, until you purge the synopsis in the same call. A synopsis is a proposal, an approved merge or a rejected proposal. See [ADR 0007](docs/adr/0007-condense-agent-as-external-command.md).

## Security and known limits

- Keep `age.key` secret (mode 0600). Losing it makes the remote unreadable.
- The local database is plaintext SQLite under the XDG data dir.
- Do not let agents store secrets; the server instructions tell them not to.
- `muninn rm` only tombstones. Old content stays in encrypted remote segments.
- `muninn purge` removes the content from the local database and from every remote
  segment. Without `--yes`, it only lists what goes. Other machines scrub at their next
  sync. Upgrade every machine before a purge, then restart its running `muninn mcp`
  processes, because an old process keeps old code with no marker handling. Run one
  purge at a time. If a segment rewrite fails or muninn reports a concurrent purge,
  rerun `muninn purge --yes`. S3 object versions, folder-sync history and backups keep old
  copies. See [ADR 0005](docs/adr/0005-purge-rewrites-every-machines-segments.md).
- Copying or restoring `muninn.db` onto another machine copies its machine id. Sync then
  refuses to push ("machine id ... already used by other history"); run
  `muninn reidentify` on the copy, then restart its `muninn mcp` processes.
- If a machine with the wrong `age.key` ever claimed the remote (correct machines see
  "age.key does not match this remote", "remote has data encrypted with a different
  age.key" or "not pushing: ... copy age.key"): delete `<remote>/recipient`, run
  `muninn sync` on a machine with the correct key, delete the `<remote>/ops/<machine-id>/`
  folder its error names (unreadable with the correct key anyway), and sync again to
  re-claim the remote. Also delete any `<remote>/purges/` markers that the wrong-key
  machine wrote, because a marker the other machines cannot decrypt stops their sync.
  On the machine that had the wrong key: copy the correct
  `age.key`, run `muninn reidentify` before its next sync, and restart its `muninn mcp`
  processes; otherwise peers wait forever for its deleted ops. If it already synced,
  delete its old `ops/<machine-id>/` folder again, then reidentify.

## Design

Decisions are recorded in [docs/adr](docs/adr); the full design is in
[docs/superpowers/specs](docs/superpowers/specs/2026-12-08-muninn-design.md).

## Releasing

Tag `vX.Y.Z` on main and push the tag; the release workflow builds, signs and
publishes the binaries. The workflow file `.github/workflows/release.yml`
must exist on main before tagging.
