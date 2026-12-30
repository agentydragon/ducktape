# AI session archive

[Owner browser](https://ai-session-archive.allegedly.works) ·
[Backup and restore](../cluster/k8s/session-backup/README.md) ·
[Design survey](docs/design.md) · [Publication measurements](debug/import_performance/README.md)

**Retention lives in Restic.** Before discarding the derived Postgres index,
check retained snapshots cover the history you need. Reimport cannot recover
bytes unique to pruned snapshots. Never replace native Codex SQLite during
an index rebuild.

## Run an import

Supply `DATABASE_URL` (Postgres, environment only). Run the locked
[migrations](database_migrate.py) before importer or web startup. The
importer also accepts `--migrate-database` alone without Restic credentials.

```sh
bb run //ai_session_archive:migrate_database_bin
RESTIC_REPOSITORY=/archive/repositories/host \
RESTIC_PASSWORD_FILE=/run/secrets/restic-password \
MACHINE_ID=host-id MACHINE_DISPLAY_NAME='Host name' \
bb run //ai_session_archive:ingest_cli -- --claude-root /.claude --codex-root /.codex
```

- [CLI](cli.py) uses pinned Restic. Match absolute **`restic ls` file nodes**,
  even when snapshot `Paths` lists physical homes. [Workstation backup](../nix/home/services/session_backup.py)
  uses home-relative paths. Flags repeat, but [Codex metadata](codex_metadata.py)
  requires a single Codex root per machine. Alternatively set
  `CLAUDE_ARCHIVE_ROOT` / `CODEX_ARCHIVE_ROOT`. Supply at least one.
- `--credentials-file` selects the machine’s REST credentials and repository
  password from backup YAML. Unset `RESTIC_REST_USERNAME`, `RESTIC_REST_PASSWORD`,
  `RESTIC_PASSWORD` and `RESTIC_PASSWORD_FILE` in this mode.
- [Cluster scheduling, identity and credential handoff](../cluster/k8s/session-backup/README.md#archive-projection-and-browser).

## Progress and retry

1. [Ingestion](ingest.py) registers all listed snapshots as pending before
   processing, refreshes latest Codex metadata, then walks snapshots in order.
   New snapshots wait for another run. Reports cover the current listing.
   SQL retains pruned history without marking availability.
2. [Inventory](snapshot_inventory.py) uses a diff only for a retained, fully
   inventoried and processed exact parent. Otherwise expect a full listing.
   `restic_snapshots` and `snapshot_files` record failures for retry. Completion
   requires every change imported, unclassified, excluded from indexing or deleted.
3. [Capture](file_capture.py) fingerprints a temporary spool. Each JSONL
   occurrence keeps ordinal and byte offset. Identical lines share exact
   `record_payloads.raw_bytes`. Invalid UTF-8/JSON retains bytes and parse error.
   Later lines still import. JSON `null` is valid. File `complete` requires
   successful extraction and valid records. Workstation `capture_status` stays
   `unknown`. Changing `jsonl-v1` requires explicit migration or reparse.
4. [Staging](file_staging.py) commits payloads, usage, divergent mappings and
   progress together. Parsing outside transactions uses ≤500 records and
   ~4 MiB per batch (one line may exceed it). Concurrent writers serialize
   batches and verify deduplicated bytes. Retries reparse and check committed
   mappings. Unavailable sources can leave abandoned stages indefinitely.
5. [Publication](file_publication.py) atomically creates the version, copies
   mappings, updates metadata and ledger, and removes staging. Readers see
   the previous capture until commit. Cleanup can remove already published
   stages next run and preserves shared payloads. [Lineage](version_lineage.py)
   shares prefixes with a checkpoint at least every 64 distinct versions.
   A changed parent forces reconstruction from retained prefix and staged
   suffix. Publication can copy the full mapping in one transaction.

For analytics, join through `file_versions` and `file_version_records`.
Shared payload and usage rows can already include staged data.
[Usage](usage_observations.py) records only explicit counters and IDs per
unique payload. Missing counts are null. Keep direct response/message,
turn, thread, session, result and per-model totals separate. Codex
`last_response` can overlap `payload.usage`. `info.total_token_usage` is a
session observation with unverified reset semantics. Do not sum across scopes.

## Session identity and titles

[Path classification](source_paths.py) indexes Claude `projects/` (including
nested `subagents/`) and Codex `sessions/` and `archived_sessions/`.
Other JSONL stays unclassified. Binary and configuration files stay in Restic.

- **Claude** uses physical paths because child `sessionId` can name the root.
  `claude_path_inferred` links can create an `identity_inferred` parent until
  its transcript arrives. Sidechains and inferred child paths indicate
  subagents. [Title precedence](claude_titles.py) is last custom title,
  AI title, summary, then first ordinary prompt. Skip metadata and local
  commands. For forks take the directive after boilerplate. [Refresh](claude_title_refresh.py)
  uses stored records.
- **Codex** uses `session_meta.payload.id`. [Resolve](session_projection.py)
  `parent_thread_id` only to a unique same-machine native ID. Keep physical
  duplicates separate and expose conflicting candidates. Classify `cli` and
  `exec` as main, structured subagents as subagent and `other: guardian`
  as guardian. Missing or legacy null kinds read as unknown.
- [Codex metadata](codex_metadata.py) prefers `session_index.jsonl`
  `thread_name`, then `state_5.sqlite` `threads.name`, then `threads.title`.
  Verify the manifest digest and SQLite `quick_check`. `rollout_path` identifies
  the file. Index-only matches require complete inventory and processing and
  one confirmed ID. A damaged source can leave usable partial metadata.
- [Projection](codex_metadata_projection.py) takes latest non-null title and
  kind independently per native ID and path. Trigger updates cover older
  writers, corrections, retractions and path moves. [Migration 0005](migrations/versions/0005_codex_title_candidates.py)
  installed triggers without a history scan. [0007](migrations/versions/0007_drop_unchanged_codex_titles.py)
  rebuilds candidates from retained observations under exclusive locks.
  Store changes only, except a full set at the first finished snapshot after
  unfinished metadata because a retry can change the preceding observation.

## Read API and browser

`//ai_session_archive:web_bin` and `:web_image` include the Vite bundle.
[Web settings](web_settings.py) use `AI_SESSION_ARCHIVE_` plus `DATABASE_URL`,
`PUBLIC_BASE_URL`, `OIDC_{ISSUER,CLIENT_ID,CLIENT_SECRET,SESSION_SECRET,ALLOWED_SUBJECT}`
and optional `FRONTEND_DIR`. The web process neither migrates nor imports.
`/healthz` is public. Archive data requires owner sign-in.

- [API](web.py) filters by `parent_session_id` and repeated `kind` before
  pagination. Events include replacement-decoded text and exact base64 bytes.
  Omit `kind` for all sessions. Event pages default forward.
  `direction=backward` returns records before the exclusive cursor in ascending order.
- [Browser](frontend/session-viewer.tsx) defaults to Main and Unknown.
  Clearing all kinds empties the list. Direct and related links can still
  open any kind. `/sessions/<session-id>` retains filters and capture in
  browser history. Latest is default. Unavailable versions and unknown
  sessions stay explicit without substituting another conversation.
- `/?view=import-progress` shows machine, snapshot, file and Codex metadata
  detail. **Synced** means no pending or failed import work.

## Compatibility

- **Runs:** one instance in the ducktape cluster, namespace `session-backup`: the web Deployment and one import
  CronJob per workstation. They use separate images.
- **Cut:** `fast`. The database is a projection of Restic, but rebuild it only after checking snapshot coverage.
- **Outside:** transcripts in Restic keep the format of the Claude Code or Codex version that wrote them.
- **Keep:** parsers for those formats.

## Transcript presentation

[Archive adapters](frontend/transcript-rows.ts) own grouping and pairing.
The [shared viewport](../util/frontend/transcript/README.md) opens at the latest
events and preserves reading position when earlier pages load. Expansion
survives remounts and resets on session or version change.

- Keep prompts and replies visible. Fold intermediate work by type.
  Inspect raw records, original ordinals, pretty JSON and exact base64 bytes.
  Bookkeeping and encrypted-only reasoning remain in Session details.
- Pair Codex calls by `call_id` and Claude tool blocks by their own IDs,
  including multiple tools per line. Show steps at results. Preserve expansion
  when an older page supplies a missing call. Flag errors and missing calls.
  Unmatched calls imply no outcome.
- [Codex](frontend/codex-record.ts) shows readable summaries, compaction
  markers and subagent sender/body with encrypted content labeled.
  [Claude](frontend/claude-transcript.ts) keeps mixed prose once, groups
  thinking and discloses attachments separately. Unknown shapes and malformed
  records remain inspectable.
- For scroll jumps, start **Transcript recorder**, reproduce, mark the jump,
  stop and download. The bounded local capture spans navigation and includes
  geometry, input and performance events. Review session, version and row IDs
  before sharing. Message text, tool arguments, output and resource URLs are excluded.
