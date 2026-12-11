# Retention (Plan A) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Memories that nobody recalled for 180 days are archived automatically by `muninn condense`, and `muninn restore` brings one back for good.

**Architecture:** `internal/memory` gets the `archived` status and the `ArchiveReason` and `Keep` fields. `internal/store` gets its first schema migration, archive and restore ops, two new no-copy merge rules, and recall tracking. `internal/syncer` syncs per-machine recall stats. `cmd/muninn` gets `condense`, `restore` and `list --archived`.

**Tech Stack:** Go, `modernc.org/sqlite`, `filippo.io/age`, kong. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-11-condense-design.md` (section "Plan A: retention"). Decision: `docs/adr/0006-archive-automatically-review-merges.md`.

## Global Constraints

- `CGO_ENABLED=0 go build ./...`, `go vet ./...`, `go test -race -count=1 ./...` pass. Total coverage stays at 75% or more.
- `go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 ./...` reports 0 issues.
- Comments: one line, why not what. A known limit gets `// shortcut: <limit>, <when to upgrade>`.
- Status value `archived`. Fields `ArchiveReason string` and `Keep bool`, both `json:",omitempty"`.
- Schema: `meta.schema_version` = 1 after this plan. Columns `archive_reason TEXT NOT NULL DEFAULT ''`, `keep INTEGER NOT NULL DEFAULT 0`. Table `recalls(memory_id TEXT NOT NULL, machine TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(memory_id, machine))`. `meta.recall_since` = migration time in unix nanos.
- Recall sources: `memory_search` hits, `memory_get`, `muninn search` hits, `muninn show`. Not the session-start hook.
- Remote stats key: `stats/<machine_id>.json.age`, age-encrypted JSON `{"Recalls":{"<memory id>":<unix nanos>}}`.
- `archive-after` default `4320h` (180 days). Archive reason: `not recalled since <YYYY-MM-DD>` (the last-seen date).
- Commits: conventional, `git add` then `agent-commit -m "<subject>" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"`. Branch `jabbrwcky/condense-memories`.

## Review Focus

1. The first `muninn condense` after the upgrade must archive nothing, though no recall data exists. Test: Task 4 `TestCondenseColdStartArchivesNothing`.
2. A restored memory must never be archived automatically again. Test: Task 4 `TestRestoreSticks`.
3. Two machines that archive the same memory must converge without a conflict copy. Test: Task 1 `TestArchiveConcurrentNoCopy`.
4. A failing recall write must never fail a search. Test: Task 2 `TestSearchSurvivesRecallFailure`.
5. A memory recalled only on another machine must not be archived. Test: Task 3 `TestStatsKeepRemoteRecall`.

---

### Task 1: Archived status, migration and merge rules

**Files:**
- Modify: `internal/memory/memory.go`, `internal/memory/memory_test.go`
- Modify: `internal/store/store.go` (migration), `internal/store/mutate.go` (`cols`, `scan`, `writeTx`, `List`), `internal/store/apply.go` (`applyTx`)
- Create: `internal/store/archive.go`, `internal/store/archive_test.go`

**Interfaces:**
- Produces:
  - `memory.StatusArchived Status = "archived"`. `Memory.ArchiveReason string`, `Memory.Keep bool`.
  - `func (s *Store) Archive(ctx context.Context, id, reason string) (memory.Memory, error)`: only for a live `approved` row with empty `ConflictOf`, otherwise an error. Logs op `archive`. `BaseVersion` = previous version.
  - `func (s *Store) Restore(ctx context.Context, id string) (memory.Memory, error)`: only for an `archived` row. Sets `approved`, `Keep=true`, empty reason. Logs op `restore`.
  - `ListFilter.Status == ""` now means `approved` only (was: any status except conflict). `Status: memory.StatusArchived` lists archived rows.
  - `func migrate(ctx context.Context, tx *sql.Tx, now time.Time) error`, called from `init` after `schema`. Version 0 → 1 as in Global Constraints.

- [ ] **Step 1: Write the failing tests**

In `archive_test.go` (package `store`, reuse `open`, `nm`, `pair`, `exchange`, `conflicts`, `clockAt`):

```go
func TestMigrateOldDatabase(t *testing.T)        // raw sql.Open + exec `schema` + meta machine_id, close; store.Open → schema_version "1", columns archive_reason and keep exist (pragma table_info), recalls table exists, recall_since set
func TestMigrateKeepsRecallSince(t *testing.T)   // open, read recall_since, close, reopen → same value
func TestArchiveRestore(t *testing.T)            // Create; Archive(id,"r") → Status archived, ArchiveReason "r"; Restore → approved, Keep true, ArchiveReason ""
func TestArchiveRejects(t *testing.T)            // Archive of a conflict copy, a tombstone, an archived row → error; Restore of an approved row → error
func TestListHidesArchived(t *testing.T)         // two memories, archive one; List(ListFilter{}) → 1; List(Status archived) → 1 with reason
func TestArchiveConcurrentNoCopy(t *testing.T)   // pair a,b; a creates m; exchange; a.Archive and b.Archive with different reasons; exchange → conflicts(a) and conflicts(b) empty, both rows archived with the same version key
func TestSameContentNoCopy(t *testing.T)         // pair; both apply the same Update (same title) concurrently; exchange → no conflict copy
func TestArchiveBeatsEditMakesCopy(t *testing.T) // pair; a archives later (newer version), b edits; exchange → one conflict copy of b's edit (documents the ADR 0006 consequence)
```

In `memory_test.go`: `TestArchivedJSONOmitsEmpty`: a memory without reason and keep marshals without `ArchiveReason` and `Keep` keys.

- [ ] **Step 2: Run the tests and make sure they fail**

Run: `go test ./internal/memory/ ./internal/store/ -run 'Migrate|Archive|ListHides|SameContent' -count=1`
Expected: FAIL, undefined `StatusArchived`, `Archive`, `Restore`.

- [ ] **Step 3: Implement**

- `migrate`: read `meta.schema_version` (missing = 0). For 0: the two `ALTER TABLE memories ADD COLUMN` statements, `CREATE TABLE recalls`, `INSERT OR IGNORE` `recall_since`, then set `schema_version` = 1. Structure it as an ordered list of steps, so Plan B appends version 2.
- `cols`, `scan`, `writeTx`: add `archive_reason`, `keep`.
- `applyTx` makes no conflict copy in two more cases:
  - `lose.Status == memory.StatusArchived`.
  - `win` and `lose` have equal title, body, applicability, kind, tags (`slices.Equal`) and status.
- `List`: if `f.Status == ""` and no conflict filter is set, filter on `status='approved'`. This replaces the `status!='conflict'` default.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test -race -count=1 ./...`
Expected: PASS, including all existing tests. Check that `cmd/muninn` list tests still pass with the new `List` default.

- [ ] **Step 5: Commit**

```bash
git add internal/memory internal/store
agent-commit -m "feat(store): archived status, schema migration and no-copy merge rules" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

### Task 2: Recall tracking

**Files:**
- Create: `internal/store/recall.go`, `internal/store/recall_test.go`
- Modify: `internal/mcpserver/server.go` (`memory_search`, `memory_get`), `internal/mcpserver/server_test.go`
- Modify: `cmd/muninn/memories.go` (`SearchCmd`, `ShowCmd`)

**Interfaces:**
- Consumes: Task 1 schema and `Keep`.
- Produces:
  - `func (s *Store) Recall(ctx context.Context, ids ...string) error`: upserts `recalls(id, own machine, now)`. No op, no version bump. Callers ignore the error with `_ =` and a one-line why.
  - `func (s *Store) OwnRecalls(ctx context.Context) (map[string]int64, error)`
  - `func (s *Store) MergeRecalls(ctx context.Context, machine string, at map[string]int64) error`: upsert, keeps the larger `at`.
  - `func (s *Store) Stale(ctx context.Context, before time.Time) ([]memory.Memory, error)`: live `approved` rows with `keep=0` and empty `conflict_of` whose last seen is before `before`. Last seen = max(any machine's `recalls.at`, `updated_at`, `recall_since`).
  - `func (s *Store) LastSeen(ctx context.Context, id string) (time.Time, error)`: same formula, used for the archive reason.

- [ ] **Step 1: Write the failing tests**

```go
func TestRecallOwnMachine(t *testing.T)            // Recall(a, b); OwnRecalls → both keys, at == clock time
func TestMergeRecallsKeepsMax(t *testing.T)        // MergeRecalls("m2", {id: 10}); then {id: 5} → stored 10
func TestStaleSignals(t *testing.T)                // table test, recall_since and updated_at set in the past via direct SQL: no recall → stale; own recall recent → not; other machine's recall recent → not; updated recently → not; Keep → not; archived → not; conflict copy → not
func TestStaleColdStart(t *testing.T)              // memory with updated_at 1 year ago, recall_since = now → Stale(now-180d) empty
func TestLastSeen(t *testing.T)                    // returns the max of the three signals
```

In `server_test.go`:

- `TestSearchAndGetRecord`: a search hit and a get both appear in `OwnRecalls`.
- `TestSearchSurvivesRecallFailure`: drop the `recalls` table through a second raw connection. `memory_search` still returns its hits without an error.

In `cmd/muninn` tests, `TestShowRecords`: `show <id>` records a recall. Read it with `store.Open(h.dbPath())` and `OwnRecalls`.

- [ ] **Step 2: Run the tests and make sure they fail**

Run: `go test ./internal/store/ ./internal/mcpserver/ ./cmd/muninn/ -run 'Recall|Stale|LastSeen|Record' -count=1`
Expected: FAIL, undefined `Recall`.

- [ ] **Step 3: Implement** as in the Interfaces block. In `memory_search`, `Recall` takes the hit ids. In `memory_get`, it takes the returned id.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test -race -count=1 ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store internal/mcpserver cmd/muninn
agent-commit -m "feat: track memory recalls" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

### Task 3: Sync recall stats

**Files:**
- Create: `internal/syncer/stats.go`, `internal/syncer/stats_test.go`
- Modify: `internal/syncer/syncer.go` (`Sync`)
- Modify: `internal/store/recall.go` (pushed signature)

**Interfaces:**
- Consumes: Task 2 `OwnRecalls`, `MergeRecalls`, `Stale`.
- Produces:
  - `func StatsKey(machine string) string` → `"stats/" + machine + ".json.age"`. `func ParseStatsKey(key string) (machine string, ok bool)`.
  - `func (s *Syncer) pushStats(ctx context.Context) error`. The signature is the count and the max `at` of the own recalls, kept in `meta.stats_pushed`. If it changed since the last push, encrypt and `Put`, then store the new signature.
  - `func (s *Syncer) pullStats(ctx context.Context) error`: list `stats/`, skip the own key, `Get`, decrypt, `MergeRecalls`. Continues past a failing object and joins errors.
  - `Store.StatsPushed(ctx) (string, error)`, `Store.MarkStatsPushed(ctx, sig string) error`.
- `Sync` order: `begin`, `applyPurges`, pull ops, `pullStats`, push ops, `pushStats`. A stats error is joined into the result but never skips the op push.

- [ ] **Step 1: Write the failing tests**

```go
func TestStatsKeyParse(t *testing.T)                 // round trip; "stats/x", "ops/…", "stats/a/b.json.age" rejected
func TestStatsKeepRemoteRecall(t *testing.T)         // A, B share the remote; A creates m, both sync; age m on B (direct SQL on recall_since and updated_at); A recalls m, syncs; B syncs → B.Stale(now-180d) does not contain m
func TestStatsPushedOnlyWhenChanged(t *testing.T)    // counting remote wrapper: sync twice without new recalls → one Put to StatsKey(own)
func TestStatsErrorDoesNotBlockPush(t *testing.T)    // garbage at StatsKey("other"); A creates m; Sync → error mentions stats, Result.Pushed == 1, segment on the remote
```

- [ ] **Step 2: Run the tests and make sure they fail**

Run: `go test ./internal/syncer/ -run Stats -count=1`
Expected: FAIL, undefined `StatsKey`.

- [ ] **Step 3: Implement** as in the Interfaces block. Reuse the age encryption pattern of `encodeMarker`/`decodeMarker`.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test -race -count=1 ./internal/syncer/`
Expected: PASS, including all existing syncer and purge tests.

- [ ] **Step 5: Commit**

```bash
git add internal/syncer internal/store
agent-commit -m "feat(syncer): sync recall stats between machines" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

### Task 4: `muninn condense`, `restore` and `list --archived`

**Files:**
- Create: `cmd/muninn/condense.go`, `cmd/muninn/condense_test.go`
- Modify: `cmd/muninn/main.go` (`Globals.ArchiveAfter`, `CLI` registration), `cmd/muninn/memories.go` (`ListCmd`)

**Interfaces:**
- Consumes: Task 1 `Archive`, `Restore`, `ListFilter`. Task 2 `Stale`, `LastSeen`. Existing `Globals.newSyncer`, `Syncer.Sync`.
- Produces:
  - `Globals.ArchiveAfter time.Duration \`default:"4320h" help:"Archive memories not recalled for this long (muninn condense)."\``, so the config key is `archive-after`.
  - `type CondenseCmd struct { DryRun bool }`, help `Archive memories nobody recalled for archive-after.`
  - `type RestoreCmd struct { ID string \`arg:""\` }`, help `Bring back an archived memory and never archive it automatically again.`
  - `ListCmd.Archived bool`: lists archived memories with their reason.

Behavior of `condense`:
1. If a remote is configured, `Sync` first. `Skipped` → error `a sync is running; retry when it is done`. A sync error stops the run.
2. `Stale(now - ArchiveAfter)`. For each: without `--dry-run`, `Archive(id, "not recalled since " + LastSeen date)`. Print `line(m)`, the reason, and `restore with: muninn restore <id>`. With `--dry-run`, prefix `would archive` and change nothing.
3. Print `archived <n> memories`. If a remote is configured and n > 0, `Sync` again to push the archive ops.

- [ ] **Step 1: Write the failing tests**

Add a test helper `ageHome(t, h *home, d time.Duration)`. It opens `h.dbPath()` with `database/sql` and the `sqlite` driver, and moves `updated_at` of all rows and `meta.recall_since` back by `d`.

```go
func TestCondenseColdStartArchivesNothing(t *testing.T) // add; condense → "archived 0"
func TestCondenseArchivesStale(t *testing.T)            // add; ageHome 200 days; condense → output has "not recalled since" and "muninn restore"; search no longer finds it; list --archived shows it with the reason
func TestCondenseDryRun(t *testing.T)                   // as above with --dry-run → "would archive", search still finds it
func TestCondenseRecalledStays(t *testing.T)            // add; ageHome 200 days; search hits it (recall now); condense → "archived 0"
func TestRestoreSticks(t *testing.T)                    // archive via condense; restore; ageHome 400 days; condense → "archived 0", search finds it
func TestTwoHomesCondense(t *testing.T)                 // setup like TestTwoHomesSync; a condenses (aged) with --remote; b syncs; b search does not find it
```

- [ ] **Step 2: Run the tests and make sure they fail**

Run: `go test ./cmd/muninn/ -run 'Condense|Restore' -count=1`
Expected: FAIL, `unexpected argument condense`.

- [ ] **Step 3: Implement** as in the Interfaces block.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test -race -count=1 ./cmd/muninn/`
Expected: PASS, including `TestManAndCompletion` and `TestConfigFileApplied`.

- [ ] **Step 5: Commit**

```bash
git add cmd/muninn
agent-commit -m "feat: add muninn condense and restore" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

### Task 5: Docs and full check

**Files:**
- Modify: `README.md` (CLI table, configuration block, a short "Retention" section)
- Modify: `docs/superpowers/specs/2026-12-08-muninn-design.md` (statuses, Conflicts section, remote layout `stats/`)
- Modify: `docs/adr/0002-lww-with-conflict-copies.md` (one consequence line that points to ADR 0006)
- Modify: `docs/roadmap.md`

- [ ] **Step 1: Update the docs**

- README CLI rows: `muninn condense [--dry-run]` (archive memories nobody recalled for `archive-after`), `muninn restore <id>`, `muninn list --archived`. Configuration block: `archive-after: 4320h`.
- README retention section, one sentence each:
  - What counts as a recall. The session-start hook does not count.
  - The cold-start rule.
  - An archive is reversible, and restore sets keep.
  - Archived memories still sync and still hold content. Purge deletes content.
- Design spec: add `archived` to the statuses, the two no-copy rules to the Conflicts section, and `<prefix>/stats/<machine_id>.json.age` to the layout block.
- Roadmap: move "Remote log compaction" to the end. Rewrite "Condensing memories with a local agent" to point to the condense design and say retention shipped. Add a short "Review-after date" item: an optional date at save time that marks a temporary memory for review.

- [ ] **Step 2: Run the full CI set**

Run: `go vet ./... && CGO_ENABLED=0 go build ./... && go test -race -count=1 -coverpkg=./... -coverprofile=coverage.out ./... && go tool cover -func=coverage.out | tail -1 && go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 ./... && rm coverage.out`
Expected: all pass, total coverage 75% or more, gosec 0 issues.

- [ ] **Step 3: Commit**

```bash
git add README.md docs
agent-commit -m "docs: document retention and muninn condense" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```
