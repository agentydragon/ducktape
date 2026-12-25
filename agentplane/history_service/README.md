# History Service

Serves retained Session history: the raw runner Event log and its observation metadata, keyed by
public Session ID. An Identity reads Sessions retained under that exact Identity name and UID,
independently of the original Sandbox remaining. Exact service SVID readers have an explicit
service-wide read path. A workload SVID without an Identity has no read scope, even when a retained
writer-account tuple matches its ServiceAccount. A Session UUID by itself grants nothing.
Consumers use `client.py`; `testing/go_service.py` runs the built Go service over a test database.
Tests can inspect the fold's storage through `fold/models.py` and use the generated Thread entity
messages for semantic reads.

The required `rpc.auth` enables SPIFFE client trust; `policy_service` and
`ingress.writer_namespaces` are required for live workload credential checks.
`reader_service_callers` grants named service SPIFFE IDs the backend-wide read scope. The independent
`service_delegation` setting grants exact service actors read methods as a live effective Identity;
those calls use only that Identity incarnation's retained Sessions. Service certificates do not
produce a Kubernetes account or Pod proof, and a delegated service actor does not get the direct
service reader scope.
The receiver never looks up Actions or stores its credentials. Watch and follow leases still require a new
admission when the client reconnects.

Managed Pod, VM and Firecracker CLI environments set `AGENTPLANE_HISTORY_URL` to the shared local
platform gRPC listener, `http://<local gateway>:3130`. The listener routes History RPCs through an
mTLS CONNECT to the History Service; the sidecar presents the Sandbox workload SVID, and this
service scopes the read to the Identity name and UID in that credential. No projected History token
or `reader_service_callers` grant is needed for this path.

The service binary embeds Goose migrations and applies them during normal startup before serving
or starting the fold. `history-service --migrate-only` initializes fixture databases using the same
lifecycle. Its runner ingress and fold are the runtime writers.
The `migration_timeout` setting defaults to 600s and includes advisory-lock waiting;
the startup probe must also cover connection retry and serving startup. Migration-only mode reads
this setting from the same required settings file.
Once serving, every replica runs the database's [background migrations](../postgres/background/README.md)
(`migrations.Background`) under the `background_migrations` limits. `MigrationService.WatchMigrations`
reports them and the Goose schema version to the App.

## While the History Service is down or rolling

Runners keep their harnesses running and every journal entry on their state volume, and push the
backlog once the ingress answers again; nothing is lost while the History Service is away, only
late. Sender-facing commands remain in the Session Dispatcher and reach runners through the Environments
Runtime proxy. During [native reattachment](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
the successor Runtime can resume export from the retained store once Dispatcher commits the new
placement. Legacy records still need a synchronous transfer through History.

During shutdown the fold stops and hands back its leases while existing ingress calls drain. Entries
already acknowledged remain committed in raw history, and a restarted fold projects any remaining
history from its checkpoint.

The app's Thread reads and command retries, Action Service session orchestration, and Notification
Service deliveries wait for History. A movable Session can outlive its Sandbox. Its HarnessStore must retain the unexported tail. The egress proxy, Policy Controller and LLM ingress do not call it.

## Runner ingress

`internal/ingress/` serves `SessionJournalIngress.Push`, defined in the
[public protobuf API](api/ingress/session_ingress.proto), with behavior described by the [runner
ingress contract](../docs/runner_control.md#event-ingress): runners push each Session's
journal here, one call per Session. Sandbox Runtime opens end-to-end mTLS through the sidecar
and central proxy's exact-authority CONNECT passthrough to `rpc.listen_address`.
History presents `spiffe://agentplane/history-ingress`, verifies the client SVID against the
Agentplane workload CA with an explicit clientAuth EKU, and resolves every workload certificate
through PolicyService over mutual TLS as History. PolicyService validates the live WorkloadCredential,
accepted Sandbox binding, owner and Pod, and resolves the Identity from PostgreSQL (with a
`WatchIdentities` view and read-through `GetIdentity` on a miss). A deleted Sandbox, stale credential,
changed Identity incarnation, or missing bound Pod is refused before the ingress handler. No header
selects the caller and the proxy asserts none.

`rpc` configures the shared native gRPC listener and server TLS files. History admits live workload SVIDs
for Identity reads and runner `Push` calls, plus configured service SVIDs for component reads and
sampler writes. The listener requires an SVID. A workload certificate cannot be combined with
authorization metadata. For runner writes the WorkloadCredential must name an Identity PolicyService serves and belong to a Sandbox in `ingress.writer_namespaces`. See the
[Session writer binding](#session-writer-and-execution-sandbox) for announcement and reconnect checks.

`Store.Append` accepts exact replays and refuses gaps and conflicting entries. Each acknowledgement
follows its commit. The required `ingress.frame_queue_limit` bounds decoded frames waiting per stream.
A full queue applies backpressure. Each transaction accepts up to `ingress.commit_entry_limit`
entries or `ingress.commit_byte_limit` serialized entry bytes. One oversized entry commits alone.
Staging configures these to 16 frames, 512 entries and 4 MiB. The advertised byte budget is capped
to leave room for protobuf framing within the 4 MiB gRPC receive limit. Sampler controls its own reads
and scheduling with `history_export_page_entries` and `history_export_pages_per_turn`. Runtime pushes commit when the queue drains
so a writer waiting for an acknowledgement can make progress. On a Central Sampler stream, History advertises
the transaction limits in the initial acknowledgement. Sampler divides each export page into
consecutive `EventBatch` frames that fit both limits. History commits and acknowledges each
batch as a unit. Sampler reads acknowledgements concurrently and waits for the page's final
cursor before sending another page. A failed stream resumes from the durable cursor.

Older receivers omit `batch_limits`, so Sampler sends individual entries followed by a page
heartbeat. It also uses this framing for a single oversized entry. History accepts older
senders and flushes their pending entries on a heartbeat, transaction limit, seal or clean EOF.

History stores `provider_wire` / `received` boundaries only as SHA-256 references. It computes
`http_body_sha256` from any payload an older producer still sends, drops those bytes before writing,
and returns only the digest reference from every read path. The `BoundaryRecord` keeps the fragment
cursor, media type and other parsed event metadata. History does not retain a second body copy or
apply a body retention window.

Other boundary records are stored as the Sampler sent them. The `response_summary_{rows,blocks}`
background migrations rewrite whole provider response objects stored before the Sampler kept
[summaries](../docs/adr_provider_recording.md), with the rewrite the Sampler applies to its own
journal, so both journals keep the same payloads. They walk Sessions in id order. A batch ends
before a Session whose lock is held rather than skipping it, since a skip costs another pass over
every Session. It waits up to `lock_timeout` only when that Session comes first. Don't repack
during the block pass: a block merged across the cursor keeps its whole objects.

An admitted Push stream does not retain writer authority for its lifetime. Before binding or
reopening a journal, each durable entry batch or attached-snapshot write, and the final seal write,
History revalidates the original proof through shared workload authentication and requires the same
caller. A heartbeat with no pending batch also revalidates before History acknowledges it, and a
call with no frame for 30 seconds ends, so an idle connection cannot keep a revoked credential alive
indefinitely. If an accepted credential is cleared or its Sandbox is removed, the next such check
ends the stream before that write; a still-accepted credential remains valid while its Sandbox is
finalizing so Runtime can record its final seal.
Revocation is observed at these checks: a Sandbox status change racing a check and its immediately
following storage transaction can still let that transaction finish, while every later write boundary
checks again. Previously committed entries remain durable when a stream is refused.

A replacement Runtime can continue a sealed journal if its announcement names a different
incarnation and reaches the committed seal cursor. History drops the prior seal and acknowledges
that cursor as unsealed. An announcement from the sealing incarnation, or one without an
incarnation UID, receives the existing seal. Runtime-generated seals carry the incarnation UID.

### Protect original Sampler journal entries

[SamplerJournalRetention](api/ingress/session_ingress.proto) admits only the configured
Sampler service SVID directly. History matches the existing Session, writer, source ID,
execution Identity name and UID, and executor namespace, name and UID. A retired Identity
still qualifies. These calls cannot bind a writer, authorize a push or reopen a seal.

1. `GetProtection` returns this History database's UUID, the binding, committed data and
   announcement cursors, seal status and durable `protected_through` cursor. A new database
   gets a fresh UUID. A restore keeps its UUID. A backup can contain the full data tail while
   the committed announcement still describes an earlier cursor. Sampler reannounces if the
   returned announcement cursor lags or an older receiver omits it.
2. `ProtectPrefix` requires that UUID, the binding, an `after` cursor within the protected
   prefix (initially zero) and up to 256 consecutive [entry digests](api/ingress/journalproof/digest.go).
   History rejects sealed Sessions. Under the Session append lock it compares canonical retained
   entries in order, up to 8 MiB of indexed entry bytes per call. Verification stops at the first
   missing, removed, settled or mismatched entry. A legacy inline provider HTTP fragment stops
   verification; History never synthesizes proof over an inline event.
3. History commits any advance before replying. Only the range `(after, verified_through]`
   matched this request. The durable watermark may be higher after a concurrent call.
   Retry the same page after a lost reply. An empty verified range gives no new proof.

Append and historical settlement retain the entire item if settlement would delete a
protected delta or linked frame. The database also rejects removal and settlement ranges
that touch the prefix. Lossless packing and repacking may still change the physical rows.

**Rollout and rollback.** New proofs require `ingress.allow_sampler_protection: true`, off
by default. Drain incompatible History writers and maintenance jobs before enabling it.
Turning issuance off preserves existing protections. Before the first proof, an older image
can run with the additive schema. Afterward use only images and jobs that honor protection.
Check that the committed and protected cursors still cover the expected prefix. No Sampler
journal deletion is enabled by this RPC.

## Read and follow one Session

`FollowSession` reads raw runner entries in cursor order and can keep sending them as they commit.
Go callers use the generated `historypb.HistoryServiceClient`, as for the other History RPCs.
Browser callers follow through the App's Connect facade as a server stream, which the thread view
folds ([thread view synchronization](../docs/thread_view_sync.md)). Unary reads used by the browser also
have generated ProtoJSON HTTP bindings (`/v1/sessions/...`); the integration app forwards those
same-origin requests to History over gRPC using its App service SVID. The App SVID has an exact
service-reader grant; browser-session authorization remains at the App boundary.

Each request chooses exactly one start:

- `after_cursor`: exclusive, with zero naming the beginning;
- `tail`: only entries committed after the opening snapshot.

To start at a turn, list turns (below) and follow with `after_cursor` one below its `first_cursor`.

An empty `kinds` filter sends every observation. `EventKind` numbers match the fields of the runner's
`Event.observation` oneof. Ingest stores that number in `session_event.kind` (zero for no known
observation); `(session_id, kind, cursor)` indexes filtered reads and turn listings.

`view.skip_superseded_deltas` (on `FollowSession` and `ReadSessionEvents`) drops each `TextDelta`,
`ToolArgumentsDelta` and `ToolOutputDelta` whose item field has a later completion (`ItemCompleted`,
or `ToolArguments` for argument deltas) at or before the snapshot's committed tail, or a
`ReadSessionEvents` window's end. History finds completions by reading them forward from a page's
first delta until each delta's field is resolved, or back with the page for `before_cursor`. Dropped
deltas count as covered: `through_cursor` passes them and they don't count toward a limit. A
running item's deltas still stream until its completion commits.

`view.bodies` budgets bodies: `ItemCompleted` text and tool output, `ToolArguments`, input text in
`CommandAdmitted` and `HarnessUserMessageConfirmed`, and an item field's streamed deltas. The first
budget matching a body's field and its item's kind applies. An item's kind comes from its
`ItemStarted`, in the page or read back from the tail. A body over `max_bytes` keeps its first
`prefix_bytes`, cut back to a character boundary, and the response lists a `BodyCut` with the full and
kept sizes (`cuts` on the page or on the stream's `entries` frame). An item field's deltas stop at
`prefix_bytes`, counted from the item's start: the delta that passes it comes cut, with a `BodyCut`
of that delta's sizes, and later deltas of the field are left out and count as covered. A read that
starts after the item's start, or after a gap between selected turns, counts the deltas it skipped
by reading them, until they pass `prefix_bytes`; a follow stream keeps its counts across pages.
`view.follow_items` names up to 32 items whose bodies and deltas come whole whatever their budget.
On `FollowSession`, a followed item's `held_through_cursor` names its last entry the reader holds
whole: before its first `entries` frame, the stream sends the item's later entries through its start,
whole, in `context` frames of at most 128 entries or 1 MiB. Their `through_cursor` stays at the start.
With `view.window_context`, the same frames first send what a view needs from at or before the start,
under the kinds and budgets: the latest `ModelChanged`, `ReasoningEffortChanged` and harness lifecycle
entry; the latest `TurnStarted` and the latest one naming a model, each with what ended it (its
`TurnCompleted`, or `HarnessExited` or `HarnessLost`); the confirmed inputs of a turn still open; the
`ItemStarted` and later entries of items started since the latest `TurnStarted` and neither completed
nor reconciled; and the admissions of commands still open, among the last 256 admitted. Context frames also send, once per stream and ahead of the first frame needing them, the
entries at or before the start that the stream's entries depend on: a named item's `ItemStarted` and
the reconciliations naming it, and a named command's `CommandAdmitted` and the entries settling it.
Items' dependencies need `ITEM_STARTED` among the kinds, and commands' need `COMMAND_ADMITTED`; each
lookup ends at that entry. `window_held`, with `window_context` and an `after_cursor` start, says
the reader already holds the window through that cursor: the context frames then send only followed
items' later entries and the dependencies, and leave out the window state and continued items.
Without both it is `INVALID_ARGUMENT`. On `ReadSessionEvents`, `window_context` fills the
response's `context` with the window state where the page's first window starts and the
dependencies through the page's last entry that the page does not hold. An item continued into
the window comes as its `ItemStarted`; an item read fetches its earlier entries.

`ReadEventBodies` reads on from a cut: up to 100 reads, each naming an entry's cursor and body field,
from an `offset` the reader holds or only the `last_bytes`, from one snapshot. A read may also name a
running item's streamed delta; its body is that item field's deltas from it on, through the field's
completion or the tail. Bodies come in request order until `max_bytes` (at most 4 MiB): the body the
budget ends in comes cut back to a character boundary, and later reads are left out.

`entries` and `caught_up` frames report `through_cursor`, the highest cursor covered by sent entries
or the filter. Correction frames retain the last such cursor. Resume with `after_cursor` equal to the
last received `through_cursor`: entries have no gaps or duplicates. The initial `caught_up` marks the
committed tail of its read snapshot, including when every new entry was filtered out. Later
`caught_up` frames follow cursor progress or a correction; an idle wake sends no frame. With
`follow = false`, the stream ends successfully after its initial `caught_up`. With `follow = true`,
an idle stream ends with `reconnect_required` when `watch_lease` expires or the replica drains;
reconnect with fresh authorization. If the lease or drain ends during a write, the stream ends
without another frame. Bare EOF before either terminal frame is a failure.

`settled` carries the same `SettledDeltas` as `ReadSessionEvents` and is sent only for an empty kind
filter or one containing `text_delta`, `tool_arguments_delta`, `tool_output_delta` or `native`; all
other kinds are retained. The settlement and its completion entry commit atomically. Follow pages
include settlements whose completion cursor is after the previous cursor and through that page's
cursor, read from the same snapshot as its entries. A page carries at most 128 settlements even
when the filter skips many completion entries. The server sends those settlements before any page
frame advances `through_cursor` past their completion. If a connection ends after a correction but
before progress, resuming from the prior cursor can repeat that correction. Settlements completed at
or before the requested starting cursor are not replayed. `removed` tells readers to discard a
deliberately deleted range; later catch-ups may report a removal below the starting cursor when
cleanup removes an already passed entry. Corrections are idempotent, and readers apply them even
when `through_cursor` does not advance. Raw cursors survive a projection epoch rebuild; the stream
neither resets nor follows the fold's epoch.

Each entries frame holds at most 128 entries or 1 MiB of encoded response, with an oversized entry
sent alone. Indexed cursor/kind/size metadata selects entries and applies byte bounds before their
payloads are loaded; packed blocks are decompressed only for selected entries.
The server reads a bounded entries/settlements page, waits for its frames to finish sending, then
reads the next; it holds no database transaction while sending. Each removal has a per-Session
position, drawn under the Session's history row lock so positions commit in order. A catch-up reads
the removals after the last position the stream reported, stopping before the first one that starts
past its cursor, so each stream reports each removal once. Backend reads and waiting for each stream `Send` to clear transport
backpressure have `request_timeout` bounds. A bound does not guarantee when a queued frame reaches
the peer.
Each replica subscribes followers to the wakeup hub's
`agentplane_session_history_changes`, keyed by Session ID, before the first read. A notification
carries the Session ID and wakes only that Session's followers; reconnecting the LISTEN connection
wakes all of them to cover lost notifications. Cleanup writers must record removed ranges and notify
that channel with the Session ID in the same transaction.

`ListSessionTurns` lists a Session's turns newest first, at most 100 per call; `before_turn_id`
continues with the turns that started before that one, and `NOT_FOUND` if the Session has no such
turn. A turn runs from its `TurnStarted` through the first later `TurnCompleted` with its ID. Without
one, it runs until the next turn starts, or through the listing's `through_cursor` if it is the
newest. Each turn reports its first and completion cursors, its status and its retained entries by
kind, counted from the row and block cursor indexes in the listing's snapshot.

`ReadSessionEvents` reads one page of at most 1,000 entries from the window its request selects:
after `after_cursor` (no selection reads from the beginning), the newest entries below
`before_cursor`, up to 20 turns by ID, up to 32 items by ID, or up to 32 commands by ID. A selected turn covers its listed range, widened back to the
earliest `HarnessUserMessageConfirmed` naming it after the previous `TurnStarted`, since a Sampler
confirms inputs before it starts their turn. Touching turn ranges merge; cursors between selected
turns are outside the page, so `removed` and `settlements` omit them. A selected item covers its
`ItemStarted` through its first `ItemCompleted`, or the tail while it has none, plus the later
`ConversationReconciled` entries that name it; other items' entries in that span are left out. No
index holds item IDs, so History finds each item's start by reading `ItemStarted` entries back from
the tail. `ItemIds.after_cursor` continues an item page cut at its limit. A selected command covers
its `CommandAdmitted` and the later entries settling it, through the tail, found by reading
admissions back from the tail; a command not yet admitted has none, since its reader knows it from
sending it. `CommandIds.after_cursor` continues likewise. `kinds` filters inside the window.

Normal read scope is applied in SQL before pagination, projection, or evidence lookup. It covers
summary reads and batches, Sandbox discovery, raw event and observation pages, Thread entities,
entity evidence, native frame lookup, follows and their removed ranges, and opened-Session watch
events. Normal watch positions are ordinals over the caller's retained Sessions, so a cursor does
not reveal gaps from another principal; configured backend service readers retain the existing
service-wide opening cursor. Each RPC resolves its workload credential through PolicyService,
which checks the live registration. Watch/follow streams end at their lease so continued
reads require a newly authorized call.
Backend reads are granted by `reader_service_callers`; there is no `reader_accounts` setting, and the
strict settings model refuses the key. Errors carry a gRPC status and fixed detail:

| Status              | Cause                                                                                                                                                                                                                                                                                                                                                 |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `NOT_FOUND`         | The Session is missing or outside the caller's retained Identity scope, or has no such turn or item, or no entry at a body read's cursor.                                                                                                                                                                                                             |
| `OUT_OF_RANGE`      | `after_cursor` exceeds the committed tail.                                                                                                                                                                                                                                                                                                            |
| `INVALID_ARGUMENT`  | Invalid Session UUID, absent start, unspecified/unknown kind, a page cursor past the committed tail, a turn limit outside 1 to 100, or a page selecting no turn or item, more than 20 turns or 32 items, an empty item ID, a malformed body budget or followed item, or a body read naming no body of its field or starting off a character boundary. |
| `PERMISSION_DENIED` | The RPC method is not admitted by this service's method policy.                                                                                                                                                                                                                                                                                       |
| `UNAUTHENTICATED`   | Missing or invalid caller credentials.                                                                                                                                                                                                                                                                                                                |

## Session writer and execution Sandbox

The first accepted push binds the Session to its writer and records the execution Sandbox in
`session_history`. For Runtime the writer is its authenticated Identity incarnation (name and UID),
and the Sandbox is the controller owner of its WorkloadCredential. For a central Session the writer
is the authorized sampler's service SVID, and the Sandbox comes from the sampler announcement.
Another writer or an unauthorized Sandbox UID gets `PERMISSION_DENIED`. The `history_writer_one_kind` constraint
keeps legacy ServiceAccount, Identity, and service writer bindings mutually exclusive.

For new placement-aware Runtime streams, History calls Dispatcher's
`JournalAuthorization.CheckJournalExporter` over service mTLS before binding and at each
write boundary. The authenticated Sandbox, execution Identity, Session, HarnessStore and
generation must match committed placement. The journal lock serializes a newer binding
with writes from older streams. A legacy stream cannot reclaim a converted binding.
A failed lookup delays uploads. A successor can relay earlier entries: the origin's placement
generation identifies who produced them, while the binding identifies who uploaded them.

History serves the recorded environment as `SessionSummary.environment_{name,uid}`. It supports
`FindSessions` by environment name or UID even after the environment is deleted. Set `limit` to 1–200
and repeat the filter with `after_session_id` set to the previous `next_after_session_id` until empty.
Pages use UUID order and current visibility, not a snapshot. Without a limit, more than 200
matches return ResourceExhausted instead of silently truncating the response. Older ServiceAccount
writers derived the UID from the account's Sandbox controller ownerReference. A matching writer
may fill a missing UID on a legacy record.

The retained execution Identity (`Attached.execution_identity`) is the exact incarnation recorded
by Dispatcher. A Runtime announcement that supplies it must match the authenticated Identity. A
sampler announcement that supplies it must carry delegated authority for that Identity and Session.
Writer and creator ServiceAccounts remain historical provenance.

The first trusted execution Identity is immutable and scopes Identity reads. Conflicting owners
fail. Omitting the Identity cannot erase a pinned owner, and a later announcement cannot assign
one to an unassociated legacy Session. Configured platform readers can still read that history.

## Incremental storage compaction

History ingress uses the APB v1 zstd writer configured by `ingress.event_block_writes`,
`ingress.event_block_profile` and `ingress.event_block_target_bytes_by_kind`. Every concrete
event kind can be packed into bounded blocks.

Under the Session lock, [Append](internal/storage/store.go) checks replays against both the
committed prefix and the pending batch. A completion can settle deltas across that boundary.
History records the settlement and skips writing the new deltas it covers.

[Live packing](internal/storage/pack.go) combines each kind’s eligible ordinary tail with its
new frames. Complete groups that save space go straight into APB blocks. Only previously
committed rows consumed by a block need deletion. The size comparison uses PostgreSQL’s stored
size for existing rows and wire length for new ones, which can overestimate the cost of a
TOAST-compressible row. A partial group can also seal when the append contributes at least
eight same-kind frames, the group has at least half the profile’s target entry count, and the
whole block is small relative to those new frames. The partial seal caps wire data at 64 KiB and
reads at most as many bytes from the tail as the append supplies.
Other incomplete groups commit immediately as ordinary rows that a later append can pack.

Canonicalized entries, blocks, ordinary rows, settlements, the cursor and the notification all
commit together. The change uses the existing block format and leaves historical repacking
to the separate maintenance command.

### Append and packing metrics

The live History Service emits append metrics through its OpenTelemetry meter. In Mimir, select
`job="agentplane/history-service"`; the service resource is `service.name="history-service"` in
`service.namespace="agentplane"`.

- `agentplane_history_append_entries` (`{event}`) and
  `agentplane_history_append_wire_bytes` (`By`) record one sample per successful append that
  advances the cursor. Replays are excluded. Entries later elided by settlement still count as
  fresh cursor advances. Wire bytes sum the serialized incoming `EventEntry` sizes before HTTP
  body normalization. Labels: `writer` (`runner`, `sampler`, `service`, `unknown`) and `trigger`
  (`sampler_batch`, `entry_limit`, `byte_limit`, `heartbeat`, `runner_drain`, `eof`, `seal`,
  `unknown`).
- `agentplane_history_pack_fresh_entries`, `agentplane_history_pack_fresh_wire_bytes`,
  `agentplane_history_pack_old_entries` and `agentplane_history_pack_old_wire_bytes` histogram
  the per-kind input at each packing cut. Fresh bytes are serialized stored frames; old bytes
  use `octet_length(payload)`, the same sizes used by partial-seal gates. Each has only a bounded
  `kind` label for one of the 29 concrete packable EventKinds. Unspecified and unknown kinds are
  omitted.
- `agentplane_history_pack_cuts_total` (`{cut}`) records one mutually exclusive `outcome` per
  evaluated cut, by `kind`: `packing_disabled`, `oversized_frame`, `full_sealed`, `partial_sealed`,
  `partial_below_half_target`, `partial_too_few_fresh`, `partial_old_bytes_exceed_fresh`,
  `partial_input_over_limit`, `partial_size_rejected`, `full_compression_rejected`,
  `partial_encode_error`, `full_encode_error`, `old_tail_read_error`, or `old_tail_changed`.
  These report packing decisions attempted, including an append transaction that later rolls
  back.
- `agentplane_history_storage_events_total` (`{event}`) counts committed operations by `kind`
  and `operation`: `ordinary_insert`, `packed_fresh`, `packed_old_tail_delete`, `settled_fresh`,
  or `settlement_survivor_insert`. `packed_fresh` counts logical entries represented by blocks;
  `packed_old_tail_delete` counts prior ordinary rows deleted by a successful pack. Settlement
  survivors have their own operation and are not included in `ordinary_insert`.

The explicit histogram bounds group append sizes around the configured entry and byte caps and
the packing limits: entries through 1,024, append bytes through 8 MiB, per-cut entries through
256, and per-cut bytes through 8 MiB. With 29 concrete kinds, four writer values, eight trigger
values, 14 cut outcomes, and five storage operations, these eight metric families produce at most
2,743 classic Prometheus series per replica (including histogram buckets, sum and count, before
runtime and resource metrics). Counters include `_total` in their instrument names; Alloy has
`add_metric_suffixes=false`, so it does not append another counter suffix.

### Online historical repack

Deploy reader support to every History replica before starting an apply run.
The maintenance command loads the service YAML named by
`AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE` plus `AGENTPLANE_HISTORY_SERVICE_DATABASE_URL`. It uses
the same `ingress.event_block_profile` and `ingress.event_block_target_bytes_by_kind` settings as
the writer, including when live event-block writes are disabled. It does not invoke harnesses or
providers.

Preview one Session as a canary before applying it:

```sh
AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE=/etc/agentplane-history/config.yaml \
AGENTPLANE_HISTORY_SERVICE_DATABASE_URL="$HISTORY_DATABASE_URL" \
history-service compact-history --session "$SESSION_ID" --dry-run
```

The command requires exactly one scope (`--session UUID` or `--all`) and one mode (`--dry-run`
or `--apply`). Dry-run uses a read-only repeatable-read snapshot and writes no journal or progress
state. It simulates the configured packer over ordinary rows and APB blocks in cursor order. Its totals
include source block counts, candidate block counts, logical event bytes and estimated packed bytes.

Apply holds the opening `recorded_position`, each Session cursor watermark, and run cursors in
memory only. It enumerates `session_history` directly, including inactive Sessions, in pages of 100. Candidate decoding and compression happen outside the append lock. A short transaction then
acquires the Session row with a 250 ms lock timeout and
a 5 second transaction budget (`--batch-transaction-budget`), revalidates the exact source and
settlement/removal state, and atomically installs up to four output blocks (`--max-blocks-per-txn`). The whole
packing transaction is bounded to 256 frames and 8 MiB of block input. Set the flag to 1
to install a single block per commit. PostgreSQL `transaction_timeout` and the transaction context enforce the budget;
an expired batch rolls back and retries the same candidate up to three times. Existing blocks matching the next cut and encoded payload stay in place. Other blocks are
unpacked in bounded units as their frames are merged with ordinary rows and repacked, which
handles sparse cursors, interleaved kinds and partial block boundaries without nested block spans. The unpack transaction compares raw block metadata and bytes to its prepared
candidate and inserts already-validated raw frames without decoding the source payload under lock.

Each batch logs `lock_wait`, `lock_wait_budget`, `lock_hold`, `budget` and `outcome` separately.
Repacker database connections use `application_name=history-repack` for canary observation. A
synthetic integration canary stalls one unpack transaction for 750 ms with a 2 second budget and
verifies that a concurrent append waits only for that transaction. It records the measured wait,
hold and append wait in the test output; this PR did not run a live apply canary.

The database stores no repack run or per-Session progress records. Each bounded batch commits its
event-row/block replacement atomically. If the process stops, the next invocation rescans Sessions
from the beginning; previously committed blocks and ordinary rows remain valid inputs, so the scan
can safely repeat work. A rescan with the same profile and unchanged input leaves journal rows untouched. Within one process, Session watermarks and cursors advance in memory.
Busy Sessions and batches that exhaust their budget are deferred while the command scans the rest,
then retried in three bounded sweeps. If contention remains, the command exits with a busy or budget
error; a later invocation starts a fresh safe scan. Avoid overlapping all-session runs because they
can increase lock contention and repeat work, even though each batch revalidates its source under
the Session lock.

The default processing limit is 1 MiB of source payload per second. Use
`--bytes-per-second N` to tune it. `--pause-file PATH` pauses before the next batch while the file
exists and resumes when it is removed. A live control file can also be set with `--guard-file PATH`:

```json
{ "updated_at": "2026-11-26T12:00:00Z", "replica_lag_bytes": 0, "free_bytes": 10737418240, "pause": false }
```

Missing, malformed or stale guard data pauses the job. Set
`--max-replica-lag-bytes N` and `--min-free-bytes N` to pause at those thresholds; both require a
guard file. Refresh `updated_at` from the operator's existing replica-lag and free-space monitoring.
Keep a pause file or set `pause: true` when the source metrics are unavailable.

After the canary apply, inspect aggregate inventory:

```sh
AGENTPLANE_HISTORY_SERVICE_DATABASE_URL="$HISTORY_DATABASE_URL" history-service inventory-history
```

The JSON reports ordinary row counts and bytes plus total and invalid block counts. Invalid blocks
are counted separately and must be investigated before relying on the inventory.
Run another all-session dry-run, then schedule `compact-history --all --apply` in bounded windows.
Use [the manual Job template](ops/compact-history-job.yaml) and the
[inventory Job template](ops/inventory-history-job.yaml) with the deployed image. Watch database
free space, WAL archiving and replication lag throughout. Ordinary vacuum makes freed space
reusable; repacking does not shrink relation files.

For a one-Session canary on PostgreSQL 18.1, sample the repacker backends while the command keeps
its connections open:

```sql
SELECT pid, (pg_stat_get_backend_wal(pid)).wal_bytes AS wal_bytes
FROM pg_stat_activity
WHERE application_name = 'history-repack'
ORDER BY pid;
```

Record the initial and final `wal_bytes` for every repacker PID, allow backend statistics to flush,
and capture the final sample before those connections close. Sum per-PID deltas for committed work.
If a PID appears after the initial sample or disappears before the final sample, mark WAL attribution
incomplete rather than substituting a cluster LSN delta. Cluster WAL and replica lag remain pressure
signals. Agentplane does not need to be quiesced for this one-Session measurement.

### Live ingress packing probe

`bb run //agentplane/history_service/ops:probe_ingress -- --target HOST:PORT --ca-file PATH
--writer-cert-file PATH --writer-key-file PATH --reader-cert-file PATH --reader-key-file PATH
--reader-uri spiffe://agentplane/app --session-id UUID` writes a dedicated synthetic
162-event journal through the deployed ingress, seals it, and checks exact protobuf readback of the
whole journal and a page starting at cursor 18. It starts no harness and calls no provider.
Supply an explicit new Session UUID and certificate/key files for `spiffe://agentplane/central-sampler`
(the configured ingress actor) and an exact `reader_service_callers` service (App by default).
Each connection verifies the History server URI using the workload trust bundle; a localhost
port-forward can supply the target. The shared TLS client validates the local certificate URI and
reloads rotating files. This tool sends no bearer metadata and has no token fallback. Supply files
through the operator's authorized maintenance environment; keep private keys in their mounted files.
Retrying the same UUID resumes from the acknowledged cursor or reads the
already sealed journal. The synthetic Session remains in History with `history-compaction-probe`
executor metadata.

Readback alone does not prove packing is enabled: inspect `session_event_block` for the probe's
Session UUID, require at least one block, and check that the sum of block cursor-array lengths plus
ordinary row count equals 162. This also separates live packing from a historical maintenance pass.

## Delta settlement

Each `Store.Append` batch that completes an item drops that
item's streamed delta entries (native frames and their derived deltas) from `session_event`, in
the same transaction, when every frame matches an exact versioned template
(`internal/storage/delta_templates.go`) and the retained completion holds exactly their
concatenation. Malformed frames, failed commands, harness exits and recovery boundaries keep the
span whole. Harness stderr remains stored at its original cursor but does not prevent settlement
of otherwise redundant deltas. The dropped cursors are recorded as a
`SettledDeltas` with its ranges, and read pages report the settlements that cover or complete in
them; the fold and the app's raw-history readers treat a settled cursor as absent. The runner
journal keeps every entry. On by default; setting `ingress.settle_deltas` to false keeps every
stored entry, for debugging. Why and what it drops:
[delta settlement ADR](../docs/adr_delta_settlement.md).

### Historical settlement

The same image supports `history-service settle-history --session UUID --dry-run` and `--apply`.
Use `--all` instead of `--session UUID` to visit retained Sessions in recording order. Both the scope
and mode are required. This command needs only `AGENTPLANE_HISTORY_SERVICE_DATABASE_URL`; it does
not start the service, run migrations, restart runners or call providers.

Each Session is scanned in pages of at most 128 entries / 1 MiB, with an oversized entry alone.
The scan retains completion cursors and the last observation referencing each source cursor, not
event bodies. Memory grows with the number of source references in one Session. Each eligible
completion uses the ordinary settlement checks, including the 20,000-entry span limit. A later
observation citing a chunk keeps that item's deltas. Dry runs use read-only transactions and log eligible logical entries and uncompressed protobuf
payload bytes, including packed entries; these are not physical storage savings estimates.

Apply commits one completion per transaction, with a 30-second deadline and a 1-second lock timeout.
It checks eligibility in a read-only transaction before taking any write lease; ineligible or
already settled completions leave the projector alone.
It acquires the projection lease and locks the Session against appends. A changed prefix or a live
projection lease stops that Session's pass; `--all` visits the other Sessions before exiting nonzero.
Rerun after the Session quiets or the fold catches up. Earlier commits remain applied. Recorded
settlements are skipped on rerun.
The transaction removes the deltas and their projection evidence, records settlement metadata and
cleanup ranges, and wakes History followers. Cleanup ranges correct readers already past the old
completion; item bodies, checkpoints and stderr stay intact. A projector holding an old fetched
page loses its lease fence and cannot restore deleted evidence.

For staging, copy [the manual Job template](ops/settle-history-job.yaml), replace its image with the
deployed History image containing this command, and create it with `kubectl create -f`.
The template starts with a dry run of the measured reasoning Session. Inspect the Job's logs,
then create a new Job with `--apply`. Verify History page/sequence reads, completion/stderr retention,
and projection evidence before replacing the Session scope with `--all`. The Job uses the existing
History ServiceAccount, network-policy label and database Secret; no new RBAC or permanent workload.
It is not included in Flux. Kubernetes retries are safe; cancel by deleting the Job. Cancellation
keeps already committed settlements. Reverting the code does not restore deleted chunk boundaries.
Ordinary PostgreSQL vacuum makes freed space reusable; this command does not shrink relation files.

## Removed ranges

A cleanup that deletes entries from `session_event` records their cursors in
`session_event_removed_range` and keeps nothing of their content, so a reader can tell a removed
cursor from a missing one. Read pages report the ranges (`removed`) that intersect them, and
observation pages fold them into `settled`; readers treat both as covered, and the fold treats
them as cursors with no entry. A short page covers gaps all the way to the end it sought, even
when no entries remain. Forward reads include removals through `last_cursor`, and the fold advances
its checkpoint over such a suffix. A short backward observation page includes gaps back to cursor 1.
A runner replaying a journal that still holds a removed entry is accepted without storing it again.

## Thread fold

A retained authenticated runner attachment can establish a view at cursor zero before any native
Event. The empty view has no Event source or applied controls; the first real Event binds its
source, and subsequent Events must match. A writer binding or catalog entry without an attachment
does not establish a view. This lets the composer submit the first input without starting a
harness merely to render the Thread. Existing/nonempty projections still require their verified
Event prefix.

Every replica folds every retained Session into the thread projection
(`internal/threadfold/` computes it, `internal/projection/` runs it; `thread_*` tables, since a Thread is the projection of a
Session: [layering](../docs/thread_layering.md#authorities-and-representations)), in epoch
`history-v1`, from cursor 0. A `session_history` trigger queues a Session in `session_fold_pending`
when it is created or its committed prefix or feed state changes, so writers of any release mark it;
each cycle claims the queued Sessions no other replica leases (`FOR UPDATE SKIP LOCKED`, then the
per-Session projection lease) and folds a page of each, so work per cycle follows the Sessions that
changed. A Session leaves the queue, and its lease is handed back, once a fold catches it up with no
newer change. The fold writes only those tables and the queue. Cycles run back to back while any
Session is behind, and committed history changes wake a caught-up fold. `fold_interval` bounds the wait when no history-change signal arrives, including while another
replica holds a Session lease. Each cycle logs
how many Sessions it claimed and how many Sessions and events it left behind. A page that carries an item's completion
carries its settlement, so the fold skips the settled cursors and drops evidence it recorded for
them before they settled. Session summaries and `ReadThreadEntities` come from this fold; the browser
folds the thread view itself from Events.

The [History dashboard](https://grafana.allegedly.works/d/agentplane-history) measures age
from the timestamp Sampler assigns while appending each Event. History records new cursors
after PostgreSQL commits, Sampler records receipt of a covering data ACK, and the fold
records retained Events after the Thread transaction commits. Electric delivery and browser
rendering happen later. Concurrent exporters can observe the same ACK coverage, and settlement
can remove Events before projection. Compare the trends without subtracting percentiles.

If a stage stops completing, check both backlog gauges. Sampler's oldest pending age measures
the first Event past each Session's **completed snapshot** checkpoint. A long export can
leave that checkpoint behind even when individual Events are durable. Thread backlog counts
committed cursors ahead of the projection checkpoint, including parked work. The two queues
can overlap. Each replica observes the same database, so the dashboard takes the maximum.

A permanent projection failure, including saved lifecycle JSON that cannot be decoded strictly,
leaves the checkpoint and retained history unchanged. Under its lease, the fold records the generic
stalled diagnostic and `FAILED` operational state at the last verified checkpoint, then logs the
backend cause once and parks that pending version in memory. The lease stays renewed; unrelated
history changes and periodic cycles do not refold the parked version. A new pending version or
lease owner (including a replica restart) attempts it again once. The pending row remains, so a
new reader image can re-evaluate it. A failure before the first materialized checkpoint has only
the backend diagnostic; the fold does not invent a view or Event source to report it.

Lost leases, database failures and failures to retain the diagnostic remain retryable on the next
cycle. Other Sessions advance independently. A panic stops the replica's fold but not its raw
reads: it is logged, and the `grpc.health.v1` service `agentplane.history_service.Fold` turns from
SERVING to NOT_SERVING. Per-Session failures leave that health service SERVING. Probes check only
the whole server; a `Health/Check` for that service on a replica's gRPC port shows it.

Session summaries (`GetSessionSummary`, and `BatchGetSessionSummaries` for up to 200 named Sessions
at once, leaving out any it has no history for) read that fold and report the committed cursor beside
the folded one.

`WatchSessionSummaries` follows up to 200 named Sessions in the caller's read scope. It subscribes
before reading, opens with one `upsert` per Session that History has, then `caught_up`, and then sends
each changed summary as an `upsert` and each Session that leaves the result as `removed`. Each fold
commit and each recorded Session NOTIFYs the history database, and every replica forwards that as a
wakeup to reread the selected rows. The watch fails `UNAVAILABLE` while the listener is disconnected.
An idle stream ends with `reconnect_required` after `watch_lease` or a replica drain; a lease or drain
during a write ends it without another frame. A reconnect opens again, with fresh authorization.

The request's `field_mask` names the `SessionSummary` fields the reader wants (proto field paths such as
`last_event_at` or `attached.spec.model`). The service compares and sends rows reduced to those fields
plus `session_id`, so a change to any other field, such as the cursors that advance with every committed
event, sends nothing. An upsert carries every requested field. An empty set, unknown paths, and paths
through a repeated field are `INVALID_ARGUMENT`.

`ReadThreadEntities` serves a window of a Session's fold rows, by entity index or by key, as typed
`ThreadEntity` values. Common identity and cursor metadata sits on the entity; its oneof identifies
view state, item, confirmed input, lifecycle Event, or command. Payload references keep their
64-bit positions as `uint64`. A caller holding rows of a replaced epoch gets `FAILED_PRECONDITION`.
The entity table has indexed identity, ordering and pending columns; `state` is binary protobuf of
that entity's oneof variant, including its payload references.
`ReadEntityEvidence` pages the observation cursors an entity was folded from, and
`ReadNativeFrames` the native harness frames linked to one of them, read from the raw log.
`native_frame_read_batch_size` (default `200`, set by the YAML key) bounds the linked sequences in each raw-history
query. It is independent of the public `ReadNativeFrames` page limit of `200`: storage chunks for one request
share a repeatable-read snapshot and committed-history watermark.

Bazel targets: `//agentplane/history_service/cmd:history-service` and `//agentplane/history_service:service_image`. All non-secret settings come from the required YAML file named
by `AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE`; [`config.proto`](config.proto) is its schema. Unknown keys are logged and ignored. Generic `AGENTPLANE_HISTORY_SERVICE_*`
environment variables do not override it. The database URL remains an explicit Secret input in
`AGENTPLANE_HISTORY_SERVICE_DATABASE_URL`. For startup on an existing database or an explicit
`--migrate-only` run, check the [History baseline](../postgres/migrate/README.md#postgresql-baselines).
Successful migration startup alone does not establish runtime rollback support.

The read API and journal ingress share `rpc.listen_address`, where `grpc.health.v1.Health` reports NOT_SERVING until the
PolicyService Identity view has completed its first snapshot, and SERVING after that: a workload authenticated earlier
would be refused as UNAVAILABLE. A later PolicyService outage does not change it; the view answers through its grace and
then refuses per request.
The listener accepts TCP addresses or inherited descriptors as documented by
[`agentplane/net/listener`](../net/listener/README.md).

## Optional central producers

`ingress.sampler_service_actor` admits one exact service SPIFFE ID as a central producer and
delegating actor. A direct service push can announce a central Session without an execution Identity.
To push a Session with an Identity, the actor must include typed Session provenance; History checks
that the envelope names the canonical announcement UUID and that its live effective Identity matches
the announcement. `session_history` retains the service SPIFFE ID as writer provenance and the
effective Identity separately. It does not create or rewrite legacy ServiceAccount writer rows.
Central outboxes retain evidence in sampler PostgreSQL while History is unavailable. Raw boundary
and execution-progress observations remain retained evidence; source-linked normalized Events drive
the ordinary Thread fold. History does not own the provider continuation. See the
[sampler contract](../sampler/SPEC.md).

### Versioned event blocks

After every History reader supports versioned blocks, ingress can seal events of
any concrete kind. These YAML fields configure the new writer:

```yaml
ingress:
  event_block_writes: true
  event_block_profile: { target_bytes: 65536, target_entries: 32, compression: EVENT_BLOCK_COMPRESSION_ZSTD, level: 3 }
  event_block_target_bytes_by_kind: { BOUNDARY_RECORD: 2097152 }
```

Events share a block only within one session and kind. Ingress adds the crossing
event before sealing, including an oversized singleton if it fits the decoder
limit. Incompressible groups can remain ordinary rows. Reader behavior is independent of the write settings; changing them does not rewrite existing blocks.
