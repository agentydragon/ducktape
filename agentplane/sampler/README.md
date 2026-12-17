# Sampler

An independent, opt-in runner type backed by its own PostgreSQL database. The sampler owns the
Responses, Chat Completions, and native Anthropic Messages loops and lazily starts one shared pinned **Codex 0.171.0** JavaScript host for many
logical Sessions. `store()` / `load()` values persist across cells and idle turns in that host's
memory. Each code-mode cell runs in a fresh V8 isolate with no JavaScript globals shared between
cells, and provider continuation remains in the sampler. `notify()` outputs are queued durably and
enter the conversation where Codex would place them ([SPEC.md](SPEC.md)). Shell, stdin, patch, `view_image` and
filesystem operations use the typed `Executor` API. The service terminates at the Sandbox's Runner;
Environments proxies that same contract when production routing and caller authorization are needed.
The Runner's sandbox-local adapter connects it to the loopback exec-server. Existing wrapped Codex and Claude
retain their current paths. The optional Agentplane cdk8s construct deploys the service when an
environment configures it; existing native Sessions are not migrated.

Central sampler V1 is selected by `SessionSpec.placement=central_sampler_v1` and requires one exact,
fixed executor environment; [SPEC.md](SPEC.md#identity-and-admission) defines its admission.
The placement-owner RPC is `HarnessHost.CreateSession`; it receives the committed placement and retains
these V1 admission semantics. `Executor.OpenSession` is separate: its stream owns one execution
connection to the Runner and does not create the logical Session.

The shared child process, wire framing, request routing and logical-session lifecycle live in
`internal/codemode`. The sampler binds each session to its lease-fenced journal and delegated tool
handler; model tool adaptation, nested executor intents and result evidence remain sampler-owned.
The `internal/executor` facade owns Store settlement, process cursors and model-visible tool results.
Its `internal/executor/transport` package owns the Runner connection, session handshake/rebind and
typed process and file RPCs; narrow bindings keep durable session transitions in the Store.

The service, sampling loop and persistence are implemented in Go. History export lives in the
`historyexport` package and reaches sampler state through its durable outbox interface. The
JavaScript host is the pinned upstream Codex binary. Python is used only by the acceptance fixtures.

`internal/sessionstore` owns durable Session state, transactions, request preparation and recovery.
The runtime supplies a concrete provider-request recipe; the Store prepares and commits it under
the existing ownership and context fences before the runtime performs network I/O. History's
integration tests use the sampler-owned `testing/exporttest` source without importing Store
internals.

`internal/residentruntime` owns replica scheduling, capacity, recovery scans and coordinated drain.
Its `session` package owns each resident driver, provider I/O, the Code Mode binding and lease
claim, heartbeat and release. A scheduler-owned slot coordinates each driver with the replica;
the scheduler joins all drivers before closing the shared host. `internal/rpc` owns authentication/admission, status mapping and request/event
streaming. `cmd` composes these concrete owners and the History exporter. Public RPC, provider
protocol and export contracts remain in `api`, `protocol`, `providers` and `historyexport`; there
is no Go implementation package at the service root.

The [HarnessHost API](../harness_host/harness_host.proto) and
[SamplerAdmin API](api/sampler_admin.proto) are usable without the integration app.
`service_callers` grants the lifecycle and command API. `admin_service_callers` separately grants
`Compact` and `RecoverSession`. Both use the same mTLS listener and retain the exact caller SPIFFE ID
for Session ownership. Use HarnessHost for current status and History for exported evidence.
[CommandOutcome](api/sampler.proto) fixes the numeric values stored in the command table.
[SPEC.md](SPEC.md) defines admission, recovery and evidence.

Agentplane owns the sampler's provider loop and stores provider and tool-effect evidence in its
database. Official Claude and native Codex remain independently usable backends with their existing
state. History keeps each backend's raw evidence and opaque continuation. Normalized Events project
the facts each backend exposes.

For a blocked Session, use the [recovery guide](docs/blocked_session_recovery.md) to inspect its
reason and linked evidence without replaying an uncertain operation.

## Running

Build `//agentplane/sampler/cmd:main_bin`. Supply a JSON file matching the Go
[`Settings`](internal/settings/) package, then run the binary with `--config PATH` to serve. Use a PostgreSQL URL
(`postgresql://`). Startup applies Goose migrations before opening the service database connection
or starting workers. Check the [Sampler baseline](../postgres/migrate/README.md#sampler-and-history-baselines)
before starting against an existing database.
For an explicit migration-only run, set `AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL` and pass
`--migrate-only` as the sole argument. Normal service startup performs the same migration before
it serves.

Migration 0050 requires the original admission source ID and timestamp on every command.
Before upgrading a restored database, check for missing values with the following query.

```sql
SELECT count(*) FROM sampler_command
WHERE admission_origin_source_id IS NULL
   OR admission_event_at_seconds IS NULL
   OR admission_event_at_nanos IS NULL;
```

If any rows need repair, keep the previous metadata-writing release and its journal available.
Under the Session lock, recover each admission from the original event at its admission sequence.
Verify the source, command ID, payload and reconstructed event before filling the missing fields.
The migration fails on incomplete data. Only roll back to releases that write all three fields.

For the effect payload backfill and JSONB column retirement, see the
[rollout guide](docs/effect_json_rollout.md).

For image rollback, check [provider intent requirements](SPEC.md#continuation-and-schema-compatibility),
[sampling recovery](SPEC.md#sampling-recovery) and [journal packing and verification](#apb-v1-journal-repacking-and-verification).
Before rollout, drain writers that do not maintain the recovery projection. Check for unresolved
sampling attempts with missing dispatch evidence:

```sql
SELECT count(*) FROM sampler_intent
WHERE effect_kind = 'sampling' AND result_json IS NULL AND dispatch_sequence IS NULL;
```

If any remain, settle them with a compatible journal-reading release while the journal is intact.
A zero count cannot establish started-item coverage after an incompatible writer.

`context_source_writes` enables sourced context entries. Deploy the reader to every sampler
replica before enabling writes. With the setting omitted, the sampler reads both formats and
writes bare native records. After enabling writes, keep a reader that understands sourced context
entries as the rollback floor. Disabling writes and rolling that reader preserves existing
entries and stops adding sources to new records.

`//agentplane/sampler/cmd:service_image` packages the service and pinned code-mode host.
The [k3s acceptance scenarios](../system_tests/README.md#central-sampler) run that image in its
own Pod, migrate before serving, and use service SVIDs over mTLS for
Gateway and History. The service and its shared JavaScript host use the Pod container's aggregate
CPU and memory limits.

Server-owned configuration names the service, provider connections and credential sources,
model contracts and per-model reasoning-effort allowlists, the rendered Agentplane
optional `platform_instructions` and exact service `service_callers` and `admin_service_callers`,
code-mode host binary, executor-side Codex path, logs, concurrency/deadlines and limits. Each named
connection uses `auth.type` (`bearer`, `agentplane_ingress` or `anthropic_api_key`). Bearer and
Anthropic connections require exactly one of `auth.credential` or `auth.credential_file`;
`agentplane_ingress` also accepts a central sampler service SVID in `tls`, with neither credential
field set. [`config.proto`](config.proto) is the settings schema; its protovalidate rules and the
Go checks in `internal/settings` reject invalid settings, and unknown keys are logged as warnings.
The service reads credential files before each request so projected service-account tokens can
rotate. `AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL`
overrides `database_url` in the JSON settings, so database credentials can stay in a Secret-backed
environment variable. Gateway mode requires `gateway_target` and the sampler service SVID in `gateway_tls`. The sampler uses one generated `Executor` client for its Gateway and direct
local-test targets. It keeps one `OpenSession` gRPC stream to Runner and sends process and file
operations as typed unary RPCs. Runner owns the connection to Codex's exec-server; the gRPC stream
is not the Codex session itself. Closing the stream releases that adapter connection without
sending a process-termination request. Pinned Codex 0.171.0 keeps a detached native session for up
to 30 seconds, then expires it and terminates processes still running in it. The adapter adds no
durable session storage or new process policy. Unary request IDs correlate with the
sampler's durable intent journal; they do not deduplicate or cache server results. Configure
`executor_reconnect_timeout_seconds` (120 seconds by default) to bound attempts to resume a
retained native session during a Gateway outage, independently of the first-open and typed RPC
timeouts. An outage longer than the exec-server's detached-session lifetime can return a definitive
native loss response when Gateway recovers; the sampler then records a model notice before later work.

Optional `actions` settings contain `target` and a complete `tls` service-SVID source
(`cert_file`, `key_file`, `ca_file`, or `workload_api_socket`). The client requires the sampler's exact
service identity and verifies the Action Service SVID. There is no token, insecure mode or auth
fallback for this path. Omitted settings preserve the existing tool surface.

Each replica opens one `WatchActionGroups` and one `WatchExecutionProfiles` stream with its
service SVID. Tool definitions are
shared across Session identities. Revisit that assumption if discovery becomes caller-specific.
Before the first snapshot, JavaScript and native tools work without Actions. During reconnects
the sampler retains each stream’s last complete view. Action Service checks each delegated submission
against current policy and schemas.

Code Mode withholds an Action until every allowed profile ID resolves.
Profiled tools take `{arguments, execution_profile_id}`. The
normal Action input remains nested in `arguments`, and the selected profile is submission metadata.
Profile metadata contains its ID, mode and server-provided description. Approval follows policy
matching, including an optional exact profile selector; a policy without that selector matches only
unprofiled submissions. Unprofiled Actions keep their existing raw arguments. See the
[Action tools contract](SPEC.md#action-tools) for principal and recovery behavior.

Before configuring this client, deploy and pin the Action Service image that serves
both watches and accepts sampler Session delegation. Enable its explicit sampler trust setting.
Deploy the sampler image before
adding `actions` to its settings. Rollback removes client activation first, then receiver
trust, before reverting images. Retain Action receipts and the additive attribution schema.

Set `gateway_target` to the Environments Runtime proxy's fixed address, `environments.<namespace>.svc:8082`;
each call names its environment by UID. Each Environments replica observes Runtimes independently, so the
load-balanced Service works with multiple replicas. A fixed
`direct_executor_target` supports standalone fixtures without the proxy only when
`direct_executor_insecure_localtest` is explicitly true and the target is a loopback IP address.
Choose exactly one proxy or direct execution target. Proxy service-SVID mode verifies the
receiver and sends no bearer. Optional `history_target` enables retained History export with the sampler service SVID in
`history_tls`.

`max_live_sessions` caps concurrent active-execution slots, not resident Session drivers. A replica
retains the authoritative ownership lease, a lightweight driver and its heartbeat across idle turns
for each Session whose JavaScript state lives in its shared host. The driver waits without consuming
an active-execution slot. Protocol Session IDs and host generation remain stable across ordinary
idle turns. The host starts lazily when code-mode work first needs it and multiplexes Sessions,
while executor delegates and process-handle namespaces remain per Session. Interrupting a Session
does not stop the shared host.

Any replica may authenticate and durably admit a command. The transaction emits a payloadless
PostgreSQL notification on `central_sampler_work`; the shared wakeups Hub also listens on
`central_sampler_outbox` for History export. Work notifications carry no Session or Pod route:
resident owners scan pending work for their held lease token, while other replicas claim only
Sessions with unowned or expired leases. The runtime uses work notifications as wakeups for
level-triggered reconciliation: committed database rows remain authoritative. It subscribes before
its initial scan, then scans after listener reconnects and periodically, so missed or coalesced
notifications do not strand work.

During shutdown the service stops starting Session work and claiming unowned or expired Sessions,
wakes idle residents to release their leases, then joins drivers and completes ownership release
before stopping the shared host. The gRPC server can durably admit commands until graceful stop;
other replicas continue admitting throughout. Active effects retain the existing bounded drain and
uncertain outcome handling. The Executor adapter separately limits each Runner to eight open or opening
streams; that is a connection limit, not a limit on resident sampler Sessions or active execution.
See the [Executor API resource and lifecycle contract](../env/runtime/execution/SPEC.md).

Host failure interrupts pending work for every attached Session; later code-mode work may start a
fresh host, but in-flight provider or executor effects are never replayed automatically. Configure CPU
and memory limits on the sampler container. Those limits cover the Go service and shared host, so
container exhaustion can interrupt every active Session. PostgreSQL retains durable conversation
and effect records, but host-memory `store()` / `load()` values and live JavaScript cells are lost
when the shared host exits.

TODO: Evaluate a stronger kernel-enforced isolation boundary for cells or Sessions if aggregate
container limits stop meeting the production resource contract.

## Provider HTTP diagnostics

The sampler reconstructs requests from the saved context and request recipe. It captures raw
response reads by default, including HTTP error bodies and incomplete streams. These diagnostics
are optional for Responses, Chat Completions and Anthropic Messages, including retries and
compaction. Parsed provider events, model context, usage and tool outcomes remain available.

| Sampler `keep_http_bodies_after_export` | History `ingress.http_body_retention` | Where new response bodies remain                                                                    |
| --------------------------------------- | ------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `true` or omitted                       | `indefinite` or omitted               | Both databases                                                                                      |
| `true` or omitted                       | `none` or a duration                  | Sampler keeps its copy. History discards its copy or expires it after the duration.                 |
| `false`                                 | `indefinite` or omitted               | Only History after acknowledgement                                                                  |
| `false`                                 | A duration such as `24h` or `7d`      | Only History after acknowledgement, until the duration elapses from capture                         |
| `false`                                 | `none`                                | Neither. The deployment sets `omit_http_body_capture: true` to skip the initial write and transfer. |

New `provider_wire/received` records carry the bytes read from the HTTP response directly in
the protobuf payload (`application/octet-stream`). Sampler splits reads over 1 MiB at byte
boundaries. The digest covers each fragment’s original bytes. Older `application/json` records
retain their base64 wrapper. Use the record’s `media_type` when inspecting mixed journals.

Each new detached `payload` is a standard zstd frame. The `payload_format` column records
`zstd` or `identity` for older uncompressed rows. Sampler bounds decompression by
`original_bytes` and checks the digest before serving or exporting the fragment.

Without a History target, `false` skips capture. With an independently configured target, set
`omit_http_body_capture` only when History also discards bodies. An outage never disables capture.
Pending bodies can outlive History's retention period while the sampler waits for handoff.
`http_body_gc_batch_size` bounds each acknowledgement-driven deletion batch and defaults to
`history_export_page_entries`. When body release is enabled, `http_body_gc_interval_s` also rescans
the pending export queue for missed notifications. Deletion still requires a handoff acknowledgement.
Changing the settings leaves existing inline evidence and backups intact. The separate
[LLM ingress debug log](../llm_ingress/README.md) is governed by `log_llm_requests`.

Deploy the updated readers and History ingress everywhere before enabling release or expiry.
During rollback, drain pending rows in `sampler_http_body` against their original destination
before disabling release. Keep readers that understand detached bodies while references exist.
Changing the target cannot acknowledge the old target's pending rows. See the
[evidence contract](SPEC.md#evidence-and-continuation) for replay and recovery.

To check a backlog or verify that an old destination has drained, run this read-only query
against the sampler database. It counts the stored fragment bytes, excluding table overhead.

```sql
SELECT destination, count(*) AS fragments, sum(octet_length(payload)) AS pending_bytes,
       statement_timestamp() - min(queued_at) AS oldest_pending_age
FROM sampler_http_body
GROUP BY destination;
```

### Historical inline HTTP body cleanup

Use the temporary `prune-http-bodies` maintenance command with the serving Sampler settings.
It scans one Session or all retained Sessions, including inactive ones. It replaces legacy
inline `provider_wire/received` payloads with SHA-256 digests of their original fragment bytes,
including original JSON wrappers. Other journal fields, cursor ordering, and provider
continuation are preserved. The command leaves detached bodies to normal acknowledgement-driven
cleanup.

```text
central-sampler prune-http-bodies --config PATH --session ID --dry-run
central-sampler prune-http-bodies --config PATH --session ID --apply --guard-file PATH
central-sampler prune-http-bodies --config PATH --all --apply --guard-file PATH
```

By default dry runs read the Sampler database only. They estimate eligibility and savings from
the local export checkpoint for the configured destination. The estimates can differ from a
live acknowledgement. Ordinary apply requires `keep_http_bodies_after_export: false`, a configured
History target with verified History Ingress TLS, and a fresh
[maintenance health file](../httpbody/maintenance/README.md). The pause file and source byte
rate apply to both modes.

Ordinary apply calls History's read-only `HTTPBodyMaintenance.GetHTTPBodyHandoff` as the configured
Sampler service. The lookup checks the retained Session, source ID, executor and execution
Identity, including UIDs. It works after the Identity retires. History returns only the durable
prefix for that binding. Sampler checks the handoff flag, seal and cursor bounds before releasing
bytes. Any newer fragments stay pending.

Roll out History support before running Sampler maintenance. A missing RPC, mismatched binding
or unavailable receiver leaves the bytes in Sampler. Never substitute the local checkpoint for
this proof. The regular exporter still delegates to the live Identity and owns all uploads and
checkpoint advancement.

Ordinary apply changes one row or one APB block per transaction. It compresses replacements
before taking the Session lock, then checks the original bytes under the lock. The scan restarts
at the beginning on a new invocation and skips fragments already reduced to digests. Review the
logs for pending fragments, oversized sources, blocks whose replacements could not fit the APB
limit, and failed Sessions before declaring the cleanup complete. Compare `source_bytes` and
`replacement_bytes` for the changed journal payloads. These byte counts exclude PostgreSQL
table overhead, WAL, and filesystem reclamation.

#### Former ServiceAccount writer

For the [one-time ServiceAccount cleanup](../httpbody/maintenance/README.md#clean-up-a-former-sampler-serviceaccount),
add `--legacy-sampler-writer=namespace/name/uid` and use `--session UUID`. Both modes require
body release and a read-only login for the corresponding History primary in
`AGENTPLANE_HISTORY_DATABASE_URL`. They compare the entire quiescent Session directly,
including each inline payload. The comparison stops at 1,024 events or 8 MiB of encoded
input per database. A partial match authorizes no writes.

Apply rechecks the local Session, checkpoint, pending bodies and original storage in one
guarded transaction. It replaces only the inline HTTP bytes. A repeat run accepts a local
digest if History still holds the matching original and all other fields agree. Complete
this step before expiring those bytes in History. The regular audit, RPC and export paths
never use the historical writer pin.

## APB v1 journal repacking and verification

Sampler compares each APB v1 block with its events' standalone encodings. For a protobuf of at
least 4 KiB, the standalone encoding uses gzip when compression saves space. An APB block
compresses the framed, unwrapped protobuf bytes with zstd.

With `event_block_v2_writes` enabled, each append combines pending events with the bounded
persisted tail in the same transaction. It seals a contiguous run when the byte or entry target
is reached, or a gap or unpackable frame ends the run. If the block is smaller than the
standalone encoding, it writes the block directly and removes any rows the block replaces.
A final partial run can seal early when it has at least eight new events and those events
fill a quarter of the entry target. Every frame in the run must be at most 2 KiB. The block
must use less than half the bytes needed for the new standalone encodings. Other events stay
in standalone rows. An event larger than the byte target can still fit within the 8 MiB
hard limit, including framing.

The `compact-journal` command repacks retained rows and APB blocks with the configured profile.
For each Session, it captures a fixed opening cursor and processes batches
of at most 256 entries and 8 MiB. Its cursor exists only in process memory and advances after each
batch commits. The repacker prepares frames and compresses them outside the Session lock. Under
the lock, it matches the exact source rows and payloads before replacing them in one transaction.
By default each transaction installs at most four APB blocks. Set `--max-blocks-per-txn=1`
to commit one output block at a time. The existing entry and byte limits still apply.
Set `--lock-wait` (default 5s) for acquisition and `--lock-hold` (default 250ms) for work after acquisition.
Both accept whole milliseconds from 1ms to 1m. On restart, it scans from the beginning and skips batches whose stored bytes already
match the profile. After the short `--busy-retries` are exhausted, a single-Session command waits
5 seconds and retries from its last committed batch. Consecutive waits double up to 5 minutes.
`--all` finishes its keyset scan before revisiting only the busy Sessions in rounds with the same
backoff. Both modes release the transaction before waiting and stop on cancellation.

Sampler and History share the nested `event_block_profile` settings. The base profile targets 64 KiB
with zstd level 3 and 128 entries for Sampler or 32 for History. History can override the byte
target by event kind.

The Sampler reads its journal in pages. Configure the following settings independently of the
on-disk block profile; none changes the event format or the cursor used to resume.

| Setting                         | Default | Meaning                                                                                       |
| ------------------------------- | ------: | --------------------------------------------------------------------------------------------- |
| `history_export_page_entries`   |      16 | Maximum events read and sent before the exporter waits for the page acknowledgement (1–4096). |
| `history_export_pages_per_turn` |      16 | Maximum pages before a worker yields the Session to the queue (positive integer).             |

Staging configures 512 entries and four pages per turn, allowing up to 2,048 events before a
worker yields the Session. A larger page can retain more bytes in memory per active worker; the
exporter reads available events immediately once a worker starts. See the
[sequential read model](../debug/2026_11_25_postgres_event_compaction.md#sampler-sequential-read-model).

Optional pre-export collection gives a short active-turn backlog time to grow before it occupies
a worker. Set `history_export_coalesce_window_ms` (0–1,000, default 0) and
`history_export_coalesce_entries` (1–4,096, default 64, capped at the export page size). The first
scan that sees fresh pending work starts a fixed window. Reaching the entry threshold, ending or
changing the active turn, or reaching the deadline makes the Session ready. The deadline bounds
collection time. Queue wait, retries and RPC time are separate.

For a staging trial, set `history_export_coalesce_window_ms=50` and
`history_export_coalesce_entries=64` in [the staging Sampler configuration](../../cluster/cdk8s/agentplane/staging.py)
after the image with these settings is available. Compare against window zero with the page
size, History byte limits, and workload held fixed. Track committed entries and bytes per append,
ordinary inserts and packing deletes per cursor, and History WAL per cursor. Measure outbox
commit to visible History and Thread separately for sparse, busy, first and terminal observations.
Clear the window setting to end the trial.

Set the repack flags `--event-block-target-bytes`, `--event-block-target-entries` and
`--event-block-level` to match the live writer’s `target_bytes`, `target_entries` and `level`. The
`codec` setting accepts zstd.

A maintenance page seals its final partial block. Preview and apply compare the complete output
(including ordinary rows) with the original stored payloads. If the page would grow,
the repacker keeps the original layout.
Compare `output_bytes` with `stored_bytes`; `packed_bytes` counts block payloads only.
The size comparison covers a completed page: an interrupted multi-transaction page can still have
temporary standalone suffix rows until replay resumes.

Preview a canary, then apply the same scope:

```text
compact-journal --session ID --dry-run
compact-journal --session ID --apply
compact-journal --all --apply
```

The command requires an explicit `--dry-run` or `--apply`. Optional delay and pause-file settings
control pacing. Each invocation processes its full opening watermark. For a manual Kubernetes
run, set the image in the
[`compact-journal` Job template](ops/compact-journal-job.yaml) or
[`verify-journal` Job template](ops/verify-journal-job.yaml) to the deployed Sampler image.
Verification inventories every owner and Session in one repeatable-read snapshot. It counts
reclaimed entries separately and rejects gaps in the retained range, unsupported encodings,
invalid records, overlaps and out-of-range entries. Only `reclaimed_through` changes the first
required cursor; verification and export checkpoints alone do not. If the floor moves past an
active export, the exporter reannounces the Session and requires History to acknowledge at least
that floor before resuming. These readers do not advance the floor or enable deletion.
The direct, read-only two-database [`audit-journal` preview](docs/journal_audit.md) measures exact
local/History duplicates and reports them as unprotected candidates; it never deletes rows.

Before deploying this APB-only block reader, disable the old gzip block writer on every replica.
Use the previous mixed-format image to repack and verify all retained journals, confirm zero legacy
blocks, account for any gaps, and verify replay from a supported backup restore. Use that image for
restores that still contain legacy blocks. See the [rollout checks](../eventblock/rollout.md).

### Protect a journal prefix in History

`central-sampler protect-journal --session "$SESSION_ID" --apply` attempts one contiguous
page for one explicitly selected Session. Use the deployed Sampler settings with
`history_target` and its direct Sampler service SVID in `history_tls`. History must already
have the exported Session and permit [prefix protection](../history_service/README.md#protect-original-sampler-journal-entries).

The command starts after Sampler's last locally verified cursor. Before the first protection
request it pins the History store UUID, destination, writer and exact Session binding. It sends
up to 256 digests from the stored entries, bounded by the completed export checkpoint and an
8 MiB page budget. `--max-entries` can reduce the page size. A gap or malformed local entry
fails the page. Inline provider diagnostics stop the page before the diagnostic. The separate
HTTP-body retention policies govern when those diagnostics can become detached references.

The log reports the opening cursor, the number of digests sent and the locally committed
`verified_through` cursor. Repeat the same command after a partial or lost reply. Sampler
rechecks its journal, checkpoint and binding before advancing the cursor. A switched
History database or a restore behind the locally verified cursor requires recovery of the
pinned History prefix. This command issues protection and leaves all local journal entries intact.

### Reclaim one protected journal page

Reclamation is manual. Before the first deletion, complete the
[rollout checks](../plans/sampler_journal_retention.md#implementation-and-validation-gates)
including backup coverage, compatible readers, writers and rollback images. Use the
[read-only audit](docs/journal_audit.md) to select an idle Session, then protect and verify
a prefix as above. Read the local floor for this Session and destination:

```sql
SELECT reclaimed_through, verified_through FROM sampler_journal_protection
WHERE session_id = :'session_id' AND destination = :'destination';
```

With the same Sampler settings and SVID, supply the observed floor explicitly:

```bash
central-sampler reclaim-journal --session "$SESSION_ID" --expected-floor "$FLOOR" --apply
```

The command keeps at least 4,096 entries (`--recent-tail` can increase this) and removes
at most 256 entries (`--max-entries` can reduce this). It stops before pending bodies,
inline diagnostics or a block crossing a limit. It asks the pinned History store to verify
the exact page again before taking locks. The transaction rechecks local work, checkpoint,
binding and bytes, then deletes complete rows and advances the floor together.

After an error or lost reply, read the floor again. Retrying with a stale floor fails.
Check the retained suffix, History reads, WAL and disk pressure before another page.
Encoded bytes removed do not measure space returned to PostgreSQL.

Exporters check the pinned store and protection before announcing a reclaimed Session.
Startup and periodic scans also check idle reclaimed Sessions. If History loses coverage,
restore the original protected prefix before resuming. To roll back to a reader that
requires the full journal, first rehydrate and verify the missing entries.

### Preview and reclaim multiple journal pages

Use the [guarded Job renderer](../httpbody/maintenance/README.md) for staging. The Job runs
one explicit mode of `central-sampler bulk-reclaim-journal`. It can process many Sessions
sequentially without an operator launching each page. It never runs on service startup.
Keep the [trial gates](../plans/sampler_journal_retention.md#implementation-and-validation-gates)
in place, including draining older HTTP maintenance Pods before enabling protection.

- **Preview** with `--dry-run --all` or repeat `--session ID` with `--dry-run`. Sampler
  compares complete physical records against History in bounded, read-only snapshots.
  It logs the first blocker, recent tail, export lag, matched counts and encoded bytes.
  A nonempty `range` is a candidate for review. An exact match gives no durable protection.
- **Apply** with `--apply`, a fresh `--guard-file` and one `--range ID:AFTER:THROUGH`
  per reviewed Session. `AFTER` must equal the current reclamation floor. `THROUGH` is an
  inclusive ceiling for protection and deletion. Apply rejects `--all` and `--session`.
  It checks eligibility, protects each page as needed and runs the same verified deletion
  transaction as `reclaim-journal`. Each page covers at most 256 entries and 8 MiB decoded.
  Both modes keep at least 4,096 local entries. Increase this with `--recent-tail`.

The guard waits between transactions. Preview charges the encoded payloads read from both
databases. Apply charges each planned Sampler page once. The 30-second progress log counts
Sessions in preview and entries plus one unit per Session in apply. Check the per-Session
log for confirmed cursor and byte counts. Measure WAL and filesystem use independently.

Apply stops at the first failure. Earlier pages can already be committed, and History can
have protected a page that Sampler still holds. A lost reply can leave the actual floor
ahead of the last confirmed cursor in the log. Preview again and review the remaining
ranges before retrying. Keep the original upper bounds if the Session has since grown.

## Agentplane opt in

Staging selects the sampler service SVID for Gateway Executor and History export. History retains
the typed Session delegation envelope naming the execution Identity; the certificate proves the
sampler actor only. LLM ingress uses the same service SVID and typed Identity/Session delegation.
Gateway and History callers have no bearer option.

- Gateway `central_sampler.tls` presents the Sessions role SVID and verifies the sampler server.
  The sampler's `gateway_tls` presents its own SVID and verifies the Gateway server for Executor calls.
  The Environments Runtime proxy's `environment_service.runtime_proxy.executor_callers` allowlist authorizes
  access to the same `Executor` API the Runner serves inside the Sandbox. Default empty settings preserve
  native operation and do not enable the new transport.
- The sampler exports to History with `history_tls` configured
  with the History server URI, trust bundle, and central sampler client SVID. History explicitly
  grants the sampler service in its ingress policy; it retains the distinct executor
  Sandbox identity. With
  `ingress.sampler_service_actor`, History also admits the sampler pushing a Session's journal
  as a delegating actor for the Identity the Session executes as ([SPEC.md](SPEC.md#identity-and-admission)).
- The app's `HARNESS_CENTRAL_SAMPLER` offer maps to the `central_sampler_v1` placement and offers
  **Central sampler** alongside Codex and Claude. App and Actions callers do not supply service names
  or endpoints. A non-empty setup script runs once on the bound executor, in the resolved working directory,
  before sampling starts. Opening only reserves the Session and may run setup; the first model turn
  requires an explicit `SubmitInput`. Caller `additional_instructions` are an additive briefing
  mapped into `SessionSpec.instructions`, after server-owned platform guidance and the child
  Session ID. Its stdout, stderr and terminal outcome are retained in History.
- A central Session reaches LLM ingress only through a typed delegation envelope; ingress refuses a
  bare `x-agentplane-session-id` header
  ([attribution](../llm_ingress/README.md#trusted-central-session-attribution)). Ingress validates a
  canonical UUID and generates trusted metadata. Langfuse links filter by public Session ID; Sandbox
  identity describes execution.
  Each provider call also sends `x-agentplane-step-id` (`provider_step_id`, shared by the retries of
  one request), `x-agentplane-attempt-id` (its `sampler_intent` ID) and `x-agentplane-attempt-no`, so a
  Langfuse generation can be matched to its journal row. Only `agentplane_ingress` connections get them.
  Responses `agentplane_ingress` connections use either the projected workload token in
  `credential_file` or `tls` configured with the LLM ingress server URI, trust bundle, and central
  sampler client SVID. The sampler samples a Session executing as an Identity as a delegating actor
  for it, which the ingress attributes the call to when its `central_sampler_services` lists the sampler. The
  typed Identity and Session envelope is retained in either mode; SVID mode carries no Authorization
  header. `bearer` connections are never delegated to.

Readiness for the first open still requires a running executor. Binding is fixed to the Sandbox UID. After suspend/resume or replacement of its execution Pod,
initialization can adopt the authenticated new incarnation, abandon old execution handles, and
notify the model before continuing with a fresh execution session. Previous mutations are never replayed. A subsequent missing/suspended executor fails tool connection or execution;
central controls and persisted conversation remain on the sampler. Dispatcher commands still need
the extant bound Sandbox object; the standalone API can inspect/control its own persisted Session.

## Verification

Run `//agentplane/sampler/internal/residentruntime:unit_test` for the Session unit tests
without starting PostgreSQL. `//agentplane/sampler/internal/residentruntime:integration_test`
collects the scheduler and Session integration tests. Their individual targets are
`//agentplane/sampler/internal/residentruntime:scheduler_test` and
`//agentplane/sampler/internal/residentruntime/session:integration_test`. `//agentplane/sampler/internal/executor:executor_test` covers
facade settlement, cursor, image and model-visible no-replay behavior;
`//agentplane/sampler/internal/executor/transport:transport_test` covers Runner
session/resume, typed RPC and transport-level no-replay behavior;
`//agentplane/sampler/internal/sessionstore:sessionstore_test` covers Store, recovery,
outbox and migration adoption. RPC auth/status and request-streaming tests live in
`//agentplane/sampler/internal/rpc:unit_test` and `:integration_test`.
Leaf packages have colocated test targets; `bbr test //agentplane/sampler/...` includes them
in the Go and automated acceptance sweep. `//agentplane/history_service/internal/ingress:integration_test`
additionally checks real sampler export and History projection across recovery. Integration targets use real PostgreSQL,
pinned upstream host/executor processes, authenticated Gateway/History and scripted provider wire
fixtures. Scripted acceptance does not establish live provider or subscription compatibility.
Responses Lite compaction uses Codex's remote-v2 beta protocol. Anthropic uses native server-side
on-demand compaction; choose a supporting model. The manual
`//agentplane/sampler:test_live_anthropic_provider.live` target exercises real organization
API access, strict JSON exec, signed thinking and compaction across restart, and Haiku cache
creation/reads through an effort change. BuildBuddy must supply `ANTHROPIC_API_KEY` securely;
[persistent provisioning remains a follow-up](https://github.com/agentydragon/ducktape/issues/13063).
The automated cache test uses ordinary sampler instructions and tools without padding, and
asserts positive provider-reported cache counts plus stable system, tool and message prefixes.
A separate staging canary also verified reuse on unpadded inputs after an effort change.
The [Anthropic acceptance record](docs/anthropic_acceptance.md) describes the test scope and
observed rollout. The [sampler launch evidence](docs/initial_validation.md) records the prototype
and early Go tests, including the Pod and VM fixture failures.

## Model contracts

The `models` map binds public route IDs to a named `connection`, explicit `provider_model`,
API contract and reasoning-effort allowlist. Connections belong to server settings; Session callers
cannot choose endpoints or authentication. The organization Anthropic connection goes directly to
`api.anthropic.com`, independently of the Responses proxy. Both providers use the same V8 host,
nested tools, executor, effect journal and History export.

```json
{
  "connections": {
    "responses-ingress": {
      "base_url": "http://llm-proxy.invalid",
      "auth": { "type": "bearer", "credential_file": "/var/run/secrets/llm/token" }
    },
    "anthropic-organization": {
      "base_url": "https://api.anthropic.com",
      "auth": { "type": "anthropic_api_key", "credential_file": "/var/run/secrets/anthropic/api-key" }
    }
  },
  "models": {
    "native-code-model": {
      "connection": "responses-ingress",
      "provider_model": "native-code-model",
      "extra_headers": { "x-codex-exclude": "tools,usage.attribution" },
      "api": "responses",
      "responses": { "dialect": "lite" },
      "exec_encoding": "freeform",
      "reasoning_efforts": ["", "high"]
    },
    "anthropic-api/ant-messages/claude-haiku-5-5": {
      "connection": "anthropic-organization",
      "provider_model": "claude-haiku-5-5",
      "api": "anthropic_messages",
      "exec_encoding": "json",
      "auto_compact_tokens": 160000,
      "reasoning_efforts": ["low", "medium", "high", "xhigh", "max"],
      "anthropic_messages": {
        "max_tokens": 16384,
        "thinking": { "type": "adaptive", "block_binding": { "prefix_mismatch_behavior": "error" } },
        "prompt_cache": { "ttl": "5m" },
        "cache_diagnostics": true,
        "per_message_effort": true,
        "strict_tool_input": true,
        "eager_input_streaming": true,
        "compaction": { "max_tokens": 4096, "keep_recent_turns": 1 }
      }
    }
  }
}
```

Each model may set `extra_headers` for sampling and compaction. The default is empty. Use lowercase
names and printable ASCII values without surrounding whitespace. These headers appear in the
ConfigMap, dispatch evidence and stored request recipe. Keep secrets in connection auth. Sampler
reserves authentication, delegation, tracing, transport and adapter protocol headers. Retries
reuse the headers committed with the request. Fresh requests, including those rebuilt after host
loss, use the current route settings.

The example asks Codex to omit echoed tool definitions and per-item attribution from the response.
The request still supplies tools and Sampler still uses aggregate token counts. Proxies may filter
headers and providers may ignore them. To check a route, stream the same Responses Lite request
with and without the header, including one identifiable tool in `additional_tools`. Check the
tool list in every response snapshot and `usage.attribution` in `response.completed`. Confirm the
control contains both, the configured call omits both and the latter still has `usage.total_tokens`.
Sampler records whatever the provider sends.

The Go implementation separates native protocol adapters into `providers/anthropic/`, `providers/responses/`
and `providers/chatcompletions/` packages. Each depends on `protocol/` for content, tool invocations,
context operations and the evidence sink; none imports the sampler or another API package. The sampler owns settings, credentials,
leases, effect intents, execution and storage. Native compaction plans prepare requests and validate
replacements; the sampler commits the request before dispatch and applies the replacement under
its context and lease fences.

Conversations record their API explicitly. Responses stores native Responses items; Anthropic
stores native Messages API messages. Typed protocol contexts own rendering, tool pairing, effort,
and compaction. Generic tool invocations carry native source-record links and are execution
projections, not additional conversation history. Both APIs share the durable effect journal and
History export.

Anthropic preserves complete native messages, signed thinking/redacted thinking and signed
compaction blocks. Eager argument deltas are logged as they arrive; no tool is executed until
`message_stop` validates a complete `tool_use` response. Truncation before that terminal event
is a transient failure that is resampled. Unsupported blocks and stop reasons fail without executing partial tools.
Images use base64 image blocks, and repeated asynchronous outputs become contextual user messages.

The adapter sends a stable system prompt and tool schema. Environment changes are appended durably.
Effort changes append an empty system control using Anthropic's beta, keeping
the launch effort fixed at the top level. Cache diagnostics compare against the immediately
previous provider response ID (a compaction response included), across sampler restarts. Cache counters and full native diagnostics
are retained in the DB; an unavailable diagnostic is not a cache miss.

`compaction` enables manual and sampler-triggered server-side on-demand compaction. It replaces only
active context, leaving the append-only conversation and History intact. `keep_recent_turns: 0`
summarizes all context; positive values preserve that many completed turns and any subsequent input.
Boundaries move backward over an effort control to keep signed thinking valid. The signed summary
goes first, followed directly by the unchanged suffix. Summarized effort is restored after the next
new user message. Compaction waits for model tool calls to be answered. Yielded cells keep running
on their existing host. The replacement context includes a snapshot of the handles at compaction
commit and any queued cell notifications. Failed compaction preserves old context. Background compaction and dynamic
definitions remain in the [task DAG](../plans/task_dag.md).
Langfuse export is an independent deferred follow-up; native exchanges are already retained in
the sampler DB.

`responses.dialect` and `exec_encoding` are independent; all four combinations are supported. `lite` uses Codex's
Responses Lite header, `additional_tools` input item and all-turn reasoning context. `standard`
declares top-level Responses `tools` and omits the private Lite header, reasoning context and
client metadata. With no reasoning effort selected, standard requests omit reasoning configuration
and encrypted-reasoning includes entirely.

`freeform` exposes the native JavaScript `exec` custom tool and separate function `wait`.
`json` exposes only a function `exec`: pass `{code, yield_time_ms?, max_output_tokens?}` to execute
JavaScript, or `{cell_id, yield_time_ms?, max_output_tokens?, terminate?}` to resume or terminate a
yielded cell. Both use the same JavaScript host, nested tools, output limits and effect journal.
The paired tool result reports a cell's ID on yield and its outcome on settlement without adding
a separate inventory. From JavaScript, use the process `session_id` returned by `exec_command` to
continue with `write_stdin`.
Standard requests send text-only function results as strings and multimodal results as content
arrays. Asynchronous `notify()` output becomes a developer message identifying its original call,
so the public API receives only one tool result per call.

Session creation accepts harness and model choices. The Dispatcher uses its one configured central
sampler target; the app catalog, browser, Actions inputs and stored session specs carry no routing
metadata.

Staging offers subscription-backed GPT-6 routes through wrapped Codex and the central sampler.
Those sampler routes use Responses Lite with freeform Code exec. The four direct OpenAI API routes
also use Responses Lite so the sampler can request provider compaction, while keeping JSON `exec`
and the reasoning efforts declared by each OpenAI API route. Responses dialect and exec encoding
are separate settings; direct API routes do not inherit the subscription route's freeform tool
contract. The empty effort remains an omitted `reasoning.effort`; an explicit `none` is available
only where that route's OpenAI API metadata declares it. Their automatic-compaction thresholds
are 829,800 tokens: OpenAI documents 1,050,000 total context and 128,000 output, leaving a
922,000-token input budget; compaction starts at 90% to leave room for output and overhead. The
Astra and Sol pages list that input ceiling directly, while the Terra and Luna pages give total
context and output ceilings. See the [Astra](https://developers.openai.com/api/docs/models/gpt-6.2-astra),
[Sol](https://developers.openai.com/api/docs/models/gpt-6.2-sol),
[Terra](https://developers.openai.com/api/docs/models/gpt-6.1-terra), and
[Luna](https://developers.openai.com/api/docs/models/gpt-6-luna) model pages. Subscription route
thresholds remain based on their separately pinned Codex metadata. The generated direct OpenAI
Codex entries use the same published 1,050,000 context and 829,800 compaction values (including
`max_context_window` when that field is present), while retaining the other pinned Codex metadata.

Each direct OpenAI model passed an individual live sampler-shaped probe: it seeded a marker,
requested `remote_compaction_v2`, observed one encrypted compaction item, and replayed it with the
marker retained. This establishes provider continuity for that request shape on each model; it does
not establish sampler-runtime end-to-end behavior or cross-model or cross-account replay.
The direct API routes therefore have no shared context-compatibility group with each other or with
the ChatGPT subscription routes. Other third-party coding models use standard Responses with JSON
exec.
The Haku preset uses the central sampler for Qwen; existing sessions keep their harness. Backend
model contracts and Codex metadata remain available for existing sessions.

Staging combines Agentplane-owned compatibility policy with shared model reasoning metadata.
A model change always preserves the API. An idle, settled ChatGPT Responses Lite Session can
switch between models on the same Agentplane ingress connection with the same tool encoding.
This includes model routes removed from configuration when retained provider requests establish
the matching contract. The sampler replays the active conversation window, including any opaque
compaction, and leaves the provider to handle incompatible reasoning.
If a Chat Completions route is removed, an idle, settled Session can switch to another Chat
Completions route and replay its retained messages and tool calls. The top-level
`context_compatibility_route_groups` map (formerly `context_compatibility_groups`) lists routes that can consume
each other's context windows.
Each named group uses one API shape. Chat Completions, Responses and Anthropic Messages support switches between group
members with matching connection, tool encoding and continuation settings. Other switches require the
original route contract. See [the continuation rules](SPEC.md#model-changes). Standard routes
reject manual compaction at admission and automatic compaction settings at startup.
Portable compaction is not implemented. Provider compatibility still needs live validation;
scripted tests establish the sampler's protocol and execution behavior.

Rollback: remove the app offerings and named central route, then disable the sampler's inbound
allowlists. Preserve the sampler DB and History records. Reverting sampler code does not convert a
central Session into a native harness Session.

## Codex features left out

- Sandboxing, execpolicy, approvals and the network proxy: the Sandbox, egress proxy and Action
  Service own these boundaries.
- Codex local persistence (rollout files, thread store, state DB): PostgreSQL and History replace it.
- Turn diffs, review mode, desktop in-app panes and fast mode.
- Codex plugins, apps and connectors, unless specifically wanted later.
- Image generation: a different API; if wanted, an Agentplane Action instead.
- Shell plumbing (shell snapshots, zsh fork, login-shell PATH, PowerShell), worktree management and
  external-agent migration.
- TUI, cloud tasks and ChatGPT-backend features (login/keyring, PSP, plan analytics, access
  programs, request compression).
- Local model providers (LiteLLM routes models), Codex's OTel exporter, feedback upload and Windows
  support.

## Service certificate admission

`service_callers` and `admin_service_callers` grant exact service SPIFFE IDs access to their
respective RPC services and require `listen_tls.client_ca_file`. Both default empty, which admits
no caller. RPCs require a verified client SVID and do not accept bearer tokens or perform
account/Pod lookup.

Sessions authenticates to Sampler as `spiffe://agentplane/sessions`. To give it access to Sessions
still owned by a legacy ServiceAccount UID, use the ownership commands in the `central-sampler`
Deployment's image. Run the command as a Job with `AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL` from
the Deployment's Secret (in staging, key `uri` in `postgres-central-sampler`). Pass the legacy
ServiceAccount's UID to `--account-uid`.

```text
central-sampler ownership inventory --account-uid <account-uid>
central-sampler ownership forward --account-uid <account-uid> --manifest <session-ids.json>
central-sampler ownership reverse --account-uid <account-uid> --manifest <session-ids.json>
```

- `inventory` prints the account's Session IDs as a sorted JSON array. An empty array means there is
  nothing to forward. Review and save the array as the rollback manifest, for example in a uniquely
  named ConfigMap mounted at `--manifest`.
- `forward` assigns the listed Sessions to the Sessions service. It locks `sampler_session` against
  concurrent writers and requires the manifest to match the entire account-owned set. A retry succeeds
  if the account owns no Sessions and the Sessions service owns every listed ID. Check that inventory
  still prints `[]` after commit. Review any IDs created after the lock was released separately.
- `reverse` restores the listed Sessions to the account. Each must belong to the Sessions service or
  already belong to the account. Preserve a separate reviewed manifest for Sessions created under the
  service identity if a bearer-only caller needs access to them after rollback.

Both commands update only `account_uid` and `service_spiffe_id` and preserve conversation data.

Keep the Job's Pod outside the sampler's selectors: the Service matches the Deployment's
`cdk8s.io/metadata.addr`, while the PDB and the sampler's `CiliumNetworkPolicy` match
`app.kubernetes.io/name: central-sampler`. Label it `app.kubernetes.io/name: sampler-owner-maintenance`
with a unique `app.kubernetes.io/instance: sampler-owner-<run-id>`, and give it a run-scoped
`CiliumNetworkPolicy` that allows only cluster DNS and the CNPG `postgres` cluster's port 5432.
