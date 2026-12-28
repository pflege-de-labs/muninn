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

The server exposes these tools: `memory_search`, `memory_get`, `memory_save`,
`memory_update`, `memory_delete` and `memory_topics`. It also has the prompt `okf_contribute`
(see [Sharing lessons with an OKF bundle](#sharing-lessons-with-an-okf-bundle)). The project is
the normalized `origin` URL of the git repo in the
working directory. Outside a repo, search and save use only global memories. `memory_topics`
and `memory_get` read all projects.

## Agent hooks

Hooks make agents use muninn without having to remember it: `session-start` injects
the approved memories for the current project and global ones (max 50, 8 KB) as context,
and `stop` asks the agent to save a lesson after a turn that edited files or hit an error.

Claude Code, `~/.claude/settings.json`:

```json
{
  "hooks": {
    "SessionStart": [{"hooks": [{"type": "command", "command": "muninn hook session-start", "timeout": 10}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "muninn hook stop", "timeout": 10}]}],
    "SessionEnd": [{"hooks": [{"type": "command", "command": "muninn hook session-end", "timeout": 10}]}]
  }
}
```

Codex: add a `SessionStart` hook running `muninn hook session-start` to `~/.codex/hooks.json`
(the stop reminder reads Claude Code transcripts only). Based on the Codex hooks docs; not yet
tested with Codex.

The `stop` and `session-end` hooks also record the session for `muninn distill` (see
Distilling sessions). Claude Code gives SessionEnd hooks little time. The Stop hook also
records each session, so a session-end that does not run only leaves the session without
its end time.

The hooks use the local database only and never fail the session. Memories pulled by
`muninn mcp`'s startup sync show up from the next session. Each stop reminder costs one
extra agent turn. If that is too much, drop the Stop hook. Without it, only SessionEnd
records sessions for distilling, so some sessions can be missed.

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
| `muninn distill [--dry-run] [--max-sessions]` | Draft lessons from recorded sessions with the `condense-agent` (see Distilling sessions) |
| `muninn topics [--limit] [--all] [--repo]` | Group related memories across projects (see Sharing lessons with an OKF bundle) |
| `muninn review` | List proposals: merges with the memories they replace, and drafts from sessions |
| `muninn approve <id>` / `reject <id>` | Accept or reject a proposal. An approved merge also archives what it replaces |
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
condense-agent: ""                # agent command for merging (see Condensing) and distilling
transcript-days: 30               # set to the cleanupPeriodDays of Claude Code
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

A merged memory keeps all `okf:` tags of the memories it replaces (see Sharing lessons with an OKF bundle).

`muninn approve` archives the replaced memories with the reason `merged into <id>`. It refuses if one of them changed after the proposal. The session-start hook tells the agent when proposals wait for review.

If one machine approves a proposal and another rejects it before they sync, the later decision wins. The other decision shows as a conflict. If the reject wins, the next sync brings the replaced memories back.

Example, with the Claude Code CLI:

```yaml
condense-agent: claude -p --safe-mode --strict-mcp-config --tools ""
```

These flags turn off tools, MCP servers, hooks and other customizations, because the agent reads memory text that can contain instructions. Muninn also runs the agent in the temp directory and turns off its own hooks and MCP server there.

Warning: `claude -p` sends the plaintext of your memories to the Anthropic API. A local model keeps them on the machine. Muninn sends memories wherever the agent command sends them. Choose the command with this in mind.

`muninn purge` refuses a memory that a synopsis replaces, until you purge the synopsis in the same call. A synopsis is a proposal, an approved merge or a rejected proposal. See [ADR 0007](docs/adr/0007-condense-agent-as-external-command.md).

## Distilling sessions

An agent can ignore the stop reminder. `muninn distill` reads the recorded sessions later
and drafts lessons from them. It needs the hooks above and the `condense-agent` (see
Condensing).

```sh
muninn distill                  # draft lessons from up to 10 sessions, oldest first
muninn distill --dry-run        # print the drafts and save nothing
muninn review                   # drafts, each with session date, applicability, tags and body
muninn approve <id>             # save the draft as a normal memory, which syncs
muninn reject <id>              # keep title and applicability, delete the body
```

`--max-sessions` changes the limit of 10. Distill skips a session that was active
in the last 30 minutes and has not ended since that activity. A resumed session sends only its new part.

For each session, the agent gets this text:

- your prompts and the replies of the assistant
- each tool call as its name and the first 200 characters of its input
- the first 2 KiB of each failed tool result
- each `memory_save` and `memory_update` call in full

It also gets title and applicability of the known lessons for the project and global
scope. These are approved memories, pending drafts and rejected drafts. Successful tool
results are not sent. The limit per session is 200 KiB. A longer session keeps the first
prompt and the newest part.

Warning: the agent command receives plaintext session text. With `claude -p`, it goes to
the Anthropic API. A transcript can hold secrets that you typed or that a tool printed.
A short tool call summary can hold part of a file. `--dry-run` also sends the text.

Drafts stay on this machine and never sync. Only an approved draft becomes a memory that syncs. Distill itself does
not sync. Muninn tells the agent about rejected drafts, so that it can skip the same lesson.

The session-start hook reports the sessions that wait, counted over all projects. Claude
Code deletes transcripts after `cleanupPeriodDays`, and muninn keeps only their path. Set
`transcript-days` to the same number (default 30). In the last 7 days, the hook also says
how many days the oldest session has left. See
[ADR 0008](docs/adr/0008-hooks-record-sessions-for-distilling.md).

## Sharing lessons with an OKF bundle

You can offer memories to an [Open Knowledge Format](https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md)
(OKF) bundle, a GitHub repository of knowledge files that other people and agents read.
An agent session opens a pull request, and the reviewers of the bundle decide. muninn
makes no GitHub API calls and holds no GitHub token. The target repository must have an
`AGENTS.md` file, which holds its rules for agents. See
[ADR 0009](docs/adr/0009-contribute-to-okf-in-an-agent-session.md).

### Find what to share

```sh
muninn topics                              # groups of related memories, largest first
muninn topics --repo <owner>/<repo>        # leave out only what you offered to this repository
muninn topics --all                        # include offered memories and show their okf tags
```

A topic is a group of two or more related approved memories from any project. muninn ranks
topics by the number of memories, then projects, then time span. `--limit` sets the number
of topics (default 20), and `--json` prints JSON. By default, muninn leaves out memories
with any `okf:` tag. You can also share a single memory by its id.

Memories in a merge proposal that waits for `muninn review` do not show in topics until you
approve or reject the proposal.

### Contribute

1. Open an agent session in a checkout of the bundle repository.
2. Start the `okf_contribute` prompt. In Claude Code, type `/mcp__muninn__okf_contribute`.
   The optional `memories` argument takes memory ids separated by commas without spaces,
   or one topic label.
3. Review the diff and the pull request description before you agree to the push.

If your agent has no MCP prompts, give it these steps:

1. Read `AGENTS.md`. If an OKF manifest exists, read it too. If there is no `AGENTS.md`, stop.
2. Get each memory with `memory_get`. Pass memory ids separated by commas without spaces,
   or one topic label. For a topic, first call `memory_topics` with `repo` set to the
   `<owner>/<repo>` of the checkout. If the label is missing, try again with a higher
   `limit` or with `all`.
3. Search the bundle. For each memory, decide: new concept, update to a named concept, or
   skip. In a generated documentation bundle, write an annotation in the folder that
   `AGENTS.md` names, and link the concept that it refines. Never edit a generated file.
4. Use the language and types of the repository. A new concept gets `status: draft` and no
   `verified` entry. An update keeps the `status` and `verified`
   entries.
5. Remove private context and everything that `AGENTS.md` excludes. Never copy memory ids
   or memory text.
6. Record the provenance:
   - Add each public URL from a memory to `sources`.
   - Add one scope entry for the memories of the concept. It has
     `resource: "<N> muninn lessons from <M> projects, <YYYY-MM> to <YYYY-MM>"`,
     `author: human:<GitHub login>` and `usage_count: <N>`.
   - If your scope entry exists, update it.
   - Set `generated: { by: muninn/<agent and model>, at: <now> }`.
7. Run the validation of the repository.
8. Show the user the diff and the pull request description. Push and open the pull request
   only after the user agrees. Follow the branch and review rules of the repository.
9. In the description, write one line for each memory: a paraphrased title, the decision,
   the concept path and the reason. Do not include memory text or memory ids.
10. After the pull request is open, tag each memory with `memory_update`. The tag is
    `okf:<owner>/<repo>/<concept path without .md>`. A skip because a concept already covers
    the memory gets the tag of that concept. A skip because of step 5 or an `AGENTS.md`
    exclusion gets no tag. `memory_update` replaces all tags, so send the old tags plus the
    new one.

If `AGENTS.md` or the manifest conflicts with these steps, the repository wins. Steps 5
and 8 always apply. If the repository requires something that the agent cannot provide,
the agent must stop and tell the user.

### The `okf:` tag

The tag `okf:<owner>/<repo>/<concept path without .md>` records that you offered a memory
for that concept, for example `okf:pflege-de/curaducks-brain/engineering/branch-naming`.
It syncs like every memory change. By default, muninn does not offer a tagged memory again.
With `--repo` for the same repository, muninn also leaves it out. `--repo` for a different
repository and `--all` show it. The default also applies to a lesson that the reviewers
rejected. To offer it again, remove the tag with `muninn edit <id>`.

A memory that was skipped because of privacy or `AGENTS.md` exclusions gets no tag, so
`muninn topics` shows it again.

### Privacy

Memory text reaches the agent session through the MCP tools, as always. A hosted model
therefore receives it. Nothing goes to the bundle repository except in a pull request that
you reviewed.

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
