# Workstation archive decision

2026-10-25 survey · [Importer and browser](../README.md) ·
[Capture, exclusions, retention and restore](../../cluster/cdk8s/session_backup/README.md)

Keep append-only Restic repositories per host. Index retained versions in
Postgres via [snapshot JSON](https://restic.readthedocs.io/en/stable/075_scripting.html)
and [selective reads](https://restic.readthedocs.io/en/stable/050_restore.html#printing-files-to-stdout).
No privileged mount or full restore per scan. Archive bytes and provenance
independently of parser success. A mutable mirror loses truncations and
overwrites even with delete propagation disabled.

Initial `wyrm2` capture (2026-10-26, SQLite staging included) took 9m09s,
8m40s in Restic. 19,529 files, 27.204 GiB logical, 22.931 GiB added
after deduplication, 5.005 GiB compressed. Incremental cost unmeasured.

## Requirements and failure boundaries

- Preserve Claude Code and Codex files across cleanup, including work outside
  Git, subagents, config, unknown records and tool results. Search goal
  across hosts and harnesses by project and date. Inspect order, IDs,
  arguments, timing, usage, forks and child links as recorded. External
  referenced files and unrecorded provider requests excluded. Immediate SQL
  access to the latest version suffices if older versions remain recoverable.
- Initial backfill plus 15-minute polling while connected. Hooks can fail.
  Files created and removed between captures or while offline can escape both.
  Local spooling narrows the gap. [Claude cleanup](../../nix/home/claude_code/default.nix)
  was set to 9,999 days in source. Activation across hosts unverified.
- A live SQLite file copied with WAL or journals can still be inconsistent.
  The [backup API](https://www.sqlite.org/backup.html) gives a consistent image
  without preserving [physical history](https://www.sqlite.org/howtocorrupt.html#_backup_or_restore_while_a_transaction_is_active).
  For stable staging, [rugged](../../nix/nixos/hosts/rugged/hardware-configuration.nix)
  and [iguana](../../nix/nixos/hosts/iguana/hardware-configuration.nix) declare
  Btrfs `@home`. Verify mounts first. [Nested subvolumes](https://btrfs.readthedocs.io/en/latest/btrfs-subvolume.html#nested-subvolumes)
  are excluded. `wyrm2` layout unverified in this survey.
- At survey time Restic and outer VolSync backup shared SeaweedFS. Total
  substrate loss exceeded the recovery boundary.

## Alternatives

Source and documentation review only. Pins below.

### Search and traces

- **`cass`** ([sync][cass-sync], [retention][cass-retention], [policy][cass-policy]): the strongest broad fit (rsync over SSH without `--delete`, per-source mirrors with host and path manifests, content-addressed raw chunks), but raw storage is capped at 8 GiB with a 2 GiB free-space reserve, so raw capture can pause while search keeps working. Automatic retirement keeps older bytes only when a newer capture extends them as a prefix. Indexed Codex tool output is cut at 128 Ki characters ([connector][cass-codex]). The project is alpha, its [license][cass-license] is MIT with an OpenAI/Anthropic restriction, Nix packaging and upgrades were not evaluated, and recovery from the raw mirror into an empty database was unproven. `cass serve --stdio --mcp` ([README][cass-readme]) is not an authenticated HTTP service.
- **`sessions`** ([vault][sessions-vault], [index][sessions-cache]): one latest copy per original path. `archiveFile` overwrites it when size or mtime changes, so a shortened or replaced transcript can replace the vault copy. Nested subagent transcripts are not independently archived, and message search omits tool results.
- **`claudex`** ([indexing][claudex-indexing], [schema][claudex-schema], [export][claudex-export]): the retained index is not the raw archive. `claudex index --force` wipes retained history, changed files are re-ingested, `tool_calls` holds counts rather than an ordered log, and export reads only sessions still on disk. Use it for analytics through its [JSON interface][claudex-readme], not through its changing SQL schema.
- **Episodic Memory** ([sync][episodic-sync], [parser][episodic-parser], [README][episodic-readme]): replaces a destination with a newer-mtime source (the same version gap as a latest-file vault); its parser leaves out reasoning and oversize exchanges. A recall aid, not retention.
- **Langfuse** ([Claude][langfuse-claude], [Codex][langfuse-codex], [Codex hook][langfuse-codex-hook], [retention][langfuse-retention]): it reconstructs generations from transcripts (the Claude example uses the latest user message or preceding tool results as input, not the full request), and that example saves its read offset even when `emit_turn` fails, which can skip a turn. Hooks give no scheduled durable upload spool. The deployment in `cluster/cdk8s/langfuse.py` makes reuse attractive, but only as an optional replay target after file-derived SQL works: deterministic IDs, host, harness and session metadata. Self-hosted retention is indefinite by default, yet converted traces never replace the original bytes.
- **Entire** ([README][entire-readme], [import][entire-import]): a Git-checkpoint model, so archival follows repository workflow and needs repository discovery and checkpoint sync. First `--import-history` covers 30 days; coverage of uncommitted sessions and of work outside repositories is unproven. A fit only if commit attribution becomes central.

### Transport and indexing

- **`rclone copy --backup-dir`** ([copy](https://rclone.org/commands/rclone_copy/), [backup-dir](https://rclone.org/docs/#backup-dir-string)): the main alternative if simpler file access outweighs Restic's deduplication and snapshots. It stores whole versions, so repeated appends cost storage, needs a unique backup directory per run (reuse overwrites history) and needs server-side move or copy.
- **Syncthing versioning** ([docs](https://docs.syncthing.net/users/versioning.html)): off by default, built-in strategies discard versions by count, interval or age, and staggered versioning coalesces them. Usable only as transport into landing folders, optionally with an external versioner.
- **Vector file source and S3 sink** ([file](https://vector.dev/docs/reference/configuration/sources/file/), [S3](https://vector.dev/docs/reference/configuration/sinks/aws_s3/)): a line tailer, not a byte-exact file archive. The default `max_line_bytes = 102400` discards larger lines (tool results, images), the S3 sink buffers in memory by default, and SQLite files and attachments still need a file path. Checkpoint recovery, copy-truncate rotation and replay order need acceptance tests.
- **DuckDB JSON reader** ([docs](https://duckdb.org/docs/1.4/data/json/loading_json)): `read_ndjson_objects` gives low-glue SQL over extracted JSONL, useful for prototyping normalization queries. It supplies no archival, import state or Postgres service.
- **SSH pull** depends on reachability and still needs versioning. A workstation
  spool with retry tolerates disconnection. Sync source bytes and identities
  across machines. Keep one mutable database at the destination.

Pinned commits inspected: `cass` `21e93cbd`, `sessions` `e617512a`, `claudex` `595e130c`, Episodic Memory `7e065193`, Entire CLI `68c520d8`, Langfuse documentation `a78bd88e`, Langfuse Codex plugin `5ca5c6ce`; repository context `e23189776a23`. The full hashes are in the link targets below.

[cass-readme]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/README.md
[cass-sync]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/src/sources/sync.rs
[cass-codex]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/src/connectors/codex/implementation.rs
[cass-retention]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/docs/raw-mirror-retention.md
[cass-policy]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/src/raw_mirror/policy.rs
[cass-license]: https://github.com/Dicklesworthstone/coding_agent_session_search/blob/21e93cbd188481b6a85bb252cfbed626c6f5d0b3/LICENSE
[sessions-vault]: https://github.com/nicknisi/sessions/blob/e617512a242c26221011a79606e57c9093852ca5/src/vault/archive.ts
[sessions-cache]: https://github.com/nicknisi/sessions/blob/e617512a242c26221011a79606e57c9093852ca5/src/cache.ts
[claudex-readme]: https://github.com/utensils/claudex/blob/595e130c62933f407c9119ed88755bba66f523e4/README.md
[claudex-indexing]: https://github.com/utensils/claudex/blob/595e130c62933f407c9119ed88755bba66f523e4/website/guide/indexing.md
[claudex-schema]: https://github.com/utensils/claudex/blob/595e130c62933f407c9119ed88755bba66f523e4/website/reference/schema.md
[claudex-export]: https://github.com/utensils/claudex/blob/595e130c62933f407c9119ed88755bba66f523e4/crates/claudex-cli/src/commands/export.rs
[episodic-readme]: https://github.com/obra/episodic-memory/blob/7e06519357777badd7a115d2014a7ef845904310/README.md
[episodic-sync]: https://github.com/obra/episodic-memory/blob/7e06519357777badd7a115d2014a7ef845904310/src/sync.ts
[episodic-parser]: https://github.com/obra/episodic-memory/blob/7e06519357777badd7a115d2014a7ef845904310/src/parser.ts
[langfuse-claude]: https://github.com/langfuse/langfuse-docs/blob/a78bd88e34d91b893bd3a85707f9dab72d6d3a22/content/integrations/developer-tools/claude-code.mdx
[langfuse-codex]: https://github.com/langfuse/langfuse-docs/blob/a78bd88e34d91b893bd3a85707f9dab72d6d3a22/content/integrations/developer-tools/codex.mdx
[langfuse-codex-hook]: https://github.com/langfuse/codex-observability-plugin/blob/5ca5c6ce3f13ed142db63a97f1304819e7d07a7d/plugins/tracing/src/index.ts
[langfuse-retention]: https://github.com/langfuse/langfuse-docs/blob/a78bd88e34d91b893bd3a85707f9dab72d6d3a22/content/docs/administration/data-retention.mdx
[entire-readme]: https://github.com/entireio/cli/blob/68c520d8956d273fb14176379822c43a341d6172/README.md
[entire-import]: https://github.com/entireio/cli/blob/68c520d8956d273fb14176379822c43a341d6172/cmd/entire/cli/agentimport/agentimport.go
