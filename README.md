# muninn

Private, shared memory for coding agents (Claude Code, Codex, Cursor, ...).

Agents save and recall reusable lessons (workflows, corrections, debugging patterns,
gotchas, conventions) through MCP, scoped per repository or global. Hosted memory
services keep your agents' data on their servers; muninn keeps it in a local SQLite
file and, optionally, syncs it between your machines through storage you own, encrypted
client-side with [age](https://age-encryption.org) so the storage provider cannot read it.
It makes no network calls except to the remote you configure.

## Install

```sh
go install github.com/pflege-de-labs/muninn/cmd/muninn@latest
muninn init
```

`muninn init` creates the config, the database and an age key, then prints the
agent registration commands. macOS and Linux only.

## Agent setup

```sh
claude mcp add muninn -- muninn mcp     # Claude Code
codex mcp add muninn -- muninn mcp      # Codex
```

Cursor: add `{"mcpServers":{"muninn":{"command":"muninn","args":["mcp"]}}}` to `~/.cursor/mcp.json`.

The server exposes `memory_search`, `memory_get`, `memory_save`, `memory_update` and
`memory_delete`. The project is the normalized `origin` URL of the git repo in the
working directory; outside a repo only global memories are used.

## CLI

| Command | Purpose |
|---|---|
| `muninn add --title --kind --applicability [--tag] [--global] [--body]` | Add a memory (body from stdin if omitted) |
| `muninn search <terms...> [--limit]` | Full-text search |
| `muninn list [--scope project\|global\|all] [--conflicts]` | List memories |
| `muninn show <id>` / `edit <id>` / `rm <id>` | Inspect, edit in `$EDITOR`, delete |
| `muninn sync` | Pull then push |
| `muninn resolve <copy-id>` | Accept a conflict copy |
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
```

Files: `age.key` (0600) in the config dir; `muninn.db` and `sync.lock` in
`$XDG_DATA_HOME/muninn/` (default `~/.local/share/muninn/`).

## Sync between machines

1. Use a private bucket (versioning is recommended) or a `file://` folder (NAS, Syncthing).
2. Set `remote` in `config.yaml`; AWS credentials come from the standard chain.
3. Copy `age.key` to the same path on every machine.
4. Run `muninn sync`. `muninn mcp` also syncs at start, every `sync-interval` and on exit.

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

1. `muninn list --conflicts` lists the copies.
2. `muninn show <id>` on the original shows its open conflicts.
3. `muninn resolve <copy-id>` takes the copy's content; or `muninn edit` the original and `muninn rm` the copy.

## Security and known limits

- Keep `age.key` secret (mode 0600). Losing it makes the remote unreadable.
- The local database is plaintext SQLite under the XDG data dir.
- Do not let agents store secrets; the server instructions tell them not to.
- `muninn rm` only tombstones. Old content stays in encrypted remote segments and in
  old S3 object versions if versioning is on, readable only with the age key.
  `muninn purge` is on the [roadmap](docs/roadmap.md).
- Pointing a machine that has already pushed at a new, empty remote makes other machines
  wait for the missing ops ("waiting for ops ..."). Recover by copying the old remote's
  segments into the new one; a reset command is on the roadmap.

## Design

Decisions are recorded in [docs/adr](docs/adr); the full design is in
[docs/superpowers/specs](docs/superpowers/specs/2026-12-08-muninn-design.md).
