# Thread sync over a History API

**Proposed 2026-12-23, awaiting operator review.** Replace Electric with History-owned thread reads
and one resumable stream per open thread, over today's fold tables. No schema or data change.
Operator, 2026-12-23 20:05 UTC: "probably not bundling this together with a representation change
of the database - we might do that part at some point later". The History representation
([`JOURNAL_REPRESENTATION_DESIGN`](../task_dag.md#journal_representation_design--history-as-stored-journals))
stays a separate step.

Requirement IDs (P*, S*, E*, O*, D*) are from [thread sync requirements](../../docs/thread_sync_requirements.md).
The deployed design is [thread view synchronization](../../docs/thread_view_sync.md); its mismatches
are [Electric limits](../../docs/thread_sync_electric_limits.md).

## Goals

Operator, 2026-12-23 19:59 UTC: streaming, range fetches, filtering ("be able to fetch things
without heavy tool call input and output when not needed"), a cheap jump to the current tail on
reload from stale content, and syncing the on-device cache.

Operator, 21:22 UTC: loading tool output only when asked for "would probably give us most of the
bang for the buck"; maybe a limited load for visible reasoning, which on Qwen "can also be big and
stream a lot of bytes"; and "save the streaming if i'm not looking at a ongoing streaming
reasoning block in expanded view".

| Goal                 | Mechanism                                                                                             |
| -------------------- | ----------------------------------------------------------------------------------------------------- |
| Streaming            | `WatchThread` pushes row changes and budgeted body appends after each fold commit                     |
| Range fetches        | `ReadThreadEntities` by position range, keys or tail                                                  |
| Filtering            | byte budgets per field and item kind: a body comes whole, as a capped prefix, or as a sized reference |
| Tail jump from stale | the open sends the tail, then only held rows that changed; it never replays a change log              |
| On-device cache sync | the cache stores exactly what `WatchThread` takes as `held`, valid for the projection epoch           |

## Why replace Electric

- **Reload replays.** A saved shape offset resumes the thread's whole change log since then,
  including rows the reader never loaded ([limits](../../docs/thread_sync_electric_limits.md#what-does-not), item 1).
  A streaming row appears once per append. No request can ask for the tail first.
- **Server events retire client positions.** On 2026-12-22, History migration 39 held Electric's
  slot back until Postgres invalidated it four times, and the 05:16 UTC switchover invalidated it
  again. Each time Electric purged its shapes and open clients re-read their held windows.
- **Operational weight.** A single-replica `Recreate` Deployment with a 5 GiB `emptyDir`
  ([exception](../../docs/electric_single_replica.md)), a logical slot pinning History WAL, and
  `@electric-sql/client` workarounds (limits, item 4).
- **Eager bodies.** A fresh window reads ahead the bodies of every row it holds. A folded tool-call
  line reads the call's whole arguments (`TODO` in `app/frontend/sessions/thread_cards.tsx`).

## Staging sizes

Read-only samples of the History database on the standby, 2026-12-23 21:36 UTC: the newest 90 rows
of each thread active in the last 30 days, uncompressed body bytes per 90 rows. The model family
comes from the model ids in each thread's lifecycle rows: 232 GPT threads, 40 Qwen (local), 4 Claude,
2 Gemini, 10 unknown. GPT shows only reasoning summaries; Qwen streams its reasoning in full.

| Body           | GPT    | Qwen   | GPT p50 / p90 / p99     | Qwen p50 / p90 / p99    |
| -------------- | ------ | ------ | ----------------------- | ----------------------- |
| Tool output    | 124 KB | 69 KB  | 778 B / 6.4 KB / 34 KB  | 719 B / 5.2 KB / 14 KB  |
| Tool arguments | 20 KB  | 25 KB  | 333 B / 1.1 KB / 4.0 KB | 482 B / 1.5 KB / 4.6 KB |
| Reasoning text | 0.5 KB | 81 KB  | 0 B / 41 B / 112 B      | 835 B / 5.7 KB / 21 KB  |
| Reply text     | 3.3 KB | 5.9 KB | 229 B / 783 B / 2.4 KB  | 129 B / 2.4 KB / 5.9 KB |
| Command input  | 0.9 KB | 0.3 KB | 139 B / 141 B / 1.2 KB  | 124 B / 139 B / 506 B   |
| All bodies     | 149 KB | 181 KB |                         |                         |

The largest tail bodies are a 2.6 MB GPT tool output and a 54 KB Qwen reasoning block.

From an earlier sample (20:03 UTC): an item row's stored state averages 165 bytes (p99 331), so 90
rows are about 15 KB. The newest position across 498 threads is p50 904, p90 7,446, p99 41,147 and
at most 115,898. Over all stored revisions, output is p99 265 KB and at most 50 MB, so body reads
need byte bounds.

## Model

Every piece exists in the fold today.

- **Position:** `entity_index`, dense from 0 over every kind, stable and never deleted within an
  epoch. A page is a range of positions; no page tokens.
- **Revision:** `revision_cursor`, the event that last changed a row. A body append moves the row's
  reference, so it moves the revision too.
- **Watermark:** the fold's `through_cursor`. One fold writer holds each Session's projection lease,
  so commits become visible in watermark order. Step 2 pins this with a test, together with "every
  change advances `revision_cursor`", before anything relies on it.
- **Held state:** the epoch, the watermark it is current to, at most 8 dense position ranges, keyed
  rows outside them (the client's commands) and body prefixes.
- **Bodies:** append-only text per generation; the manifest has `content_bytes` per revision. A
  holder of a shorter prefix of the same generation needs only the missing bytes. A new generation
  is a new body.

Client rules: a row replaces a held row only with a higher `revision_cursor`, so unary reads and the
stream can interleave in any order. A body renders only as far as its row's reference reaches (S1).

The server keeps nothing between requests. A stream holds its request and the body offsets it has
sent, so any replica serves any stream (O2), and a reconnect is the same request as a reload (P6).

## API

Changes to `history_service/api/history/history_service.proto`; RPCs not shown are unchanged.
`FollowSession` is not reused: it streams raw runner entries, so its reader would fold from cursor 0
to draw the tail.

```proto
service HistoryService {
  // Changed: a tail window, bodies with the rows, and the tail position.
  rpc ReadThreadEntities(ReadThreadEntitiesRequest) returns (ReadThreadEntitiesResponse);
  // New: opens a thread from what the client holds, then follows it.
  rpc WatchThread(WatchThreadRequest) returns (stream WatchThreadResponse);
  // New: body text by reference, in byte-bounded parts.
  rpc ReadThreadBodies(ReadThreadBodiesRequest) returns (ReadThreadBodiesResponse);
}

message ReadThreadEntitiesRequest {
  string session_id = 1;
  string projection_epoch = 2;
  oneof window {
    EntityRange range = 3;
    EntityKeys keys = 4;
    // New: the newest rows, at most 200.
    uint32 tail = 5;
  }
  // New: bodies to return with the rows.
  repeated BodyBudget bodies = 6;
}

message ReadThreadEntitiesResponse {
  string projection_epoch = 1;
  uint64 through_cursor = 2;
  repeated ThreadEntity entities = 3;
  // New: the budgeted bodies of these rows, whole.
  repeated ThreadBody bodies = 4;
  // New: the newest position at this read.
  uint64 tail_entity_index = 5;
}

message ThreadPayloadReference {
  // Fields 1 to 7 unchanged.
  // New: UTF-8 bytes of this revision, from the manifest's content_bytes.
  uint64 content_bytes = 8;
}

// Which bodies come with rows. The first budget matching a body's field and item kind
// applies; a body no budget admits arrives only as its reference.
message BodyBudget {
  ThreadPayloadField field = 1;
  // Empty matches every item kind.
  repeated agentplane.proto.ItemKind item_kinds = 2;
  // Bodies up to this size come whole. At most 256 KiB.
  uint32 max_bytes = 3;
  // Longer bodies come as their first prefix_bytes, cut on a character boundary, and
  // stream no further: enough for a folded reasoning line. 0 sends only the reference.
  // At most max_bytes.
  uint32 prefix_bytes = 4;
}

// Text of one body revision from offset on. It reaches the reference's
// content_bytes unless a byte bound or a prefix budget cut it short.
message ThreadBody {
  ThreadPayloadReference reference = 1;
  uint64 offset = 2;
  string text = 3;
}

message WatchThreadRequest {
  string session_id = 1;
  // Absent on a first open.
  ThreadHeld held = 2;
  // The newest rows to send in full beside what is held. At most 200.
  uint32 tail = 3;
  repeated BodyBudget bodies = 4;
  // Bodies to stream as they grow whatever their budget: disclosures the
  // reader has open. Each names the prefix already held. At most 32.
  repeated ThreadPayloadReference follow_bodies = 5;
}

message ThreadHeld {
  string projection_epoch = 1;
  // The last through_cursor the client applied.
  uint64 through_cursor = 2;
  // Position ranges held in full. At most 8, not overlapping.
  repeated EntityIndexRange ranges = 3;
  // Rows held outside the ranges, such as commands this client sent. At most 200.
  repeated EntityKey keys = 4;
  // Body prefixes held for those rows, so a changed body sends only new text. At most 200.
  repeated ThreadPayloadReference bodies = 5;
}

message EntityIndexRange {
  uint64 first = 1;
  // Inclusive.
  uint64 last = 2;
}

message WatchThreadResponse {
  oneof frame {
    // Rows to apply and body text to append.
    ThreadChanges changes = 1;
    // Everything through through_cursor has been sent. The first one ends the open.
    google.protobuf.Empty caught_up = 2;
    // Only as the first frame: the held epoch is gone or the held watermark is ahead
    // of the fold. Keep showing held rows until the open replaces them.
    ThreadReset reset = 3;
    // Lease expiry or replica drain: reopen with what is held now, under fresh authorization.
    google.protobuf.Empty reconnect_required = 4;
  }
  uint64 through_cursor = 5;
}

message ThreadChanges {
  repeated ThreadEntity entities = 1;
  repeated ThreadBody bodies = 2;
}

message ThreadReset {
  string projection_epoch = 1;
}

message ReadThreadBodiesRequest {
  string session_id = 1;
  // At most 100.
  repeated BodyRead reads = 2;
  // The response stops at this many bytes of text, on a character boundary. At most 4 MiB.
  uint32 max_bytes = 3;
}

message BodyRead {
  // The revision wanted.
  ThreadPayloadReference reference = 1;
  oneof from {
    // Bytes already held.
    uint64 offset = 2;
    // Only the end, for a long command output.
    uint32 last_bytes = 3;
  }
}

message ReadThreadBodiesResponse {
  // A body cut short by max_bytes ends before its content_bytes; read on from there.
  repeated ThreadBody bodies = 1;
}
```

`WatchThread` sends, in order:

1. `reset`, only if the held epoch is gone or the held watermark is ahead of the fold (P7). The open
   then treats the client as holding nothing.
2. The tail: the newest `tail` rows the client does not hold, whole, with their budgeted bodies.
3. The view state row and the newest 200 pending command rows, where not held or changed (P9).
4. Held rows whose `revision_cursor` passed the held watermark, with the new text of held bodies that
   grew, up to their budget (S4, D1).
5. `caught_up` at the watermark of the open's single database snapshot (S3).
6. Live, after each fold commit for the Session: every changed row, then `caught_up`. A body comes
   with its row only if the row is at or after the open's tail start and its budget admits it, or it
   is in `follow_bodies` (D4). A body that grows past its budget stops streaming, at its prefix if
   the budget has one; its row updates still arrive. So a running reasoning block or tool output
   streams in full only while it is open in the expanded view.

Live rows outside the held ranges arrive as metadata only. They are rare and small, and they keep a
page the client reads later current without reopening the stream. Rows are never removed within an
epoch, so there is no removal frame.

Errors follow the other History reads: `NOT_FOUND` for a missing or out-of-scope Session,
`INVALID_ARGUMENT` for a bound or an overlapping range, `FAILED_PRECONDITION` for a unary read
naming a replaced epoch.

## Cases

Byte figures use the staging sample above, uncompressed.

- **Fresh open.** `WatchThread` with `tail = 90`, budgets reply text 64 KiB, reasoning a 512 B
  prefix, arguments 2 KiB, input 16 KiB, output none, in one request. Rows and bodies come to about
  35 KB for a GPT thread instead of 164 KB with every body, and about 55 KB for a Qwen thread instead
  of 196 KB (estimated from the percentiles for bodies over budget). It also
  carries the epoch, so the scope read and summary watch of the Electric path go away.
- **Reload from a stale cache.** Cached positions 1,000 to 1,089 at watermark W; the agent has added
  2,000 rows. Cached rows show at once, marked as not yet current. The open sends positions 3,000 to
  3,089, then the rows of 1,000 to 1,089 that changed since W, typically the item that was streaming
  and its body's new text. The client now holds two ranges; positions 1,090 to 2,999 load only if the
  reader scrolls there (E2, E5).
- **Scroll back.** `ReadThreadEntities` for the next 30 positions with the same budgets (E4). The
  stream already carries every row change, so no reopen. Adjacent ranges merge.
- **Open a large tool output.** The folded row shows its size from `content_bytes`. Opening reads
  the first 64 KiB with `ReadThreadBodies`; "show more" reads on from the returned offset;
  `last_bytes` shows the end of a long command first. A still-running call reopens the stream with
  that body in `follow_bodies`.
- **Streaming reasoning.** Folded, a visible reasoning block such as Qwen's streams its first
  512 B, enough for its folded line, then only row updates. Expanding it reopens the stream with it
  in `follow_bodies`, which sends the rest and follows it; collapsing it reopens without it.
- **Reconnect, roll, lease end.** Reopen with everything held at the last `through_cursor`. Same
  request as a reload.
- **Fold-format deploy.** The open answers `reset`, then a fresh tail; old rows stay on screen until
  the first `caught_up` (P5, P7).
- **Background refresh.** When the sidebar's summary watch shows a cached thread changed, the client
  may open `WatchThread` and close it at the first `caught_up`. Client policy; off on a metered
  connection.

## Browser cache

- An entry stores the epoch, the watermark, held ranges and keyed rows as binary `ThreadEntity`, and
  bodies by owner, field and generation as a text prefix with its byte length. No Electric handle or
  offset.
- One IndexedDB transaction writes a set of rows with the watermark they are current to, so a saved
  watermark never claims rows the cache lacks.
- An entry stays valid for its epoch; only a fold-format deploy changes it, answered by `reset`.
- The format changes, so the client opens a new IndexedDB database and deletes
  `agentplane-history-v1` without awaiting it. Never delete object stores in `upgradeneeded`: on
  2026-12-22 that most likely held every thread on "Loading thread…" while a 784 MB cache upgraded.
- Eviction stays as it is (bodies first, then threads, least recently used) in the
  `agentplane-history` bucket that logout clears. A client may drop a held range far from the reader.
  D6 stays deferred.

## App and authorization

- The App adds `WatchThread` and `ReadThreadBodies` to its `history` upstream binding, the caller
  facade that forwards `ReadThreadEntities` and `WatchSessionSummaries`. No App handler, cache or RPC.
  It also sets its `Agentplane-Cache-Account` header on `WatchThread`, as on `ReadThreadEntities`.
  The browser uses binary Connect through `followConnect`.
- History applies the caller's Identity scope in SQL before reading, as for every thread read.
  `WatchThread` ends with `reconnect_required` at `watch_lease` or a drain, so a revoked reader is
  refused at its next open.
- Bounds per open: 200 tail rows, 8 ranges, 200 keyed rows, 200 held bodies, 32 followed bodies.
  Frames stay under 1 MiB like `FollowSession`'s. Budgets are at most 256 KiB, body reads 4 MiB.
- Wakeups use History's wakeup hub keyed by Session ID, as `FollowSession` does; the fold's commit
  notification gains the Session ID. Each wake runs one query for rows past the last watermark on the
  existing `ix_thread_entity_scope_revision` index.

## Rollout

Each step ships alone. Electric keeps serving until step 5, which removes the rollback. Operator,
2026-12-23 21:44 UTC: "happy with this change invalidating the frontend's cache, and it can be an
incompatible cutover that requires a frontend reload", so the frontend switches in one change with
no side-by-side period.

1. **History unary reads:** `content_bytes`, the `tail` window and inline bodies on
   `ReadThreadEntities`, `ReadThreadBodies`. Go component tests over Postgres; no k3s.
2. **History `WatchThread`** and the keyed fold notification. Tests: an open racing a concurrent
   append shows it once; an edit to an old held row arrives; a stale epoch answers `reset`; a lease
   end reconnects; a revoked Identity is refused on reopen; every change advances `revision_cursor`
   in commit order. Tests cause lease expiry rather than wait it out.
3. **App routing** of the two procedures and the cache-account header.
4. **Frontend cutover:** `sessions/history_sync/` replaces `sessions/electric/` as the `ThreadSync`
   implementation (`sessions/thread_sync.ts`), with the new IndexedDB database; the thread browser
   tests move with it. The old cache is discarded. A tab opened before the deploy keeps using
   Electric until the new-version notice gets it reloaded. On staging, measure reload bytes and time
   to a usable tail under a slow mobile profile, before and after. Rollback: revert the frontend
   image while Electric is still deployed.
5. **Remove Electric** after a short rollback window: the App's `electricproxy` and
   `/threads/{id}/sync/` route, the Deployment, replication slot and publication, settings and tests. Rewrite
   `docs/thread_view_sync.md`, delete the Electric limits doc and this plan, close
   `THREAD_SYNC_WITHOUT_ELECTRIC`, update the system overview and README diagrams. Dropping the slot
   is a staging database change, so that PR states its rollback.

No step migrates data. The running History response-summary rewrite changes raw event rows and
blocks, not the fold tables these steps read.

## Out of scope

- The History representation change; `ThreadEntity` may change with it.
- Sending streamed text before the fold commits it (limits, item 2).
- Run-exact body loading. Steps inside a closed run still get their arguments and reasoning prefix:
  at most about 15 KB of a 90-row GPT open and 35 KB of a Qwen one on staging. Sending only lone
  steps' bodies needs an extra round trip or the UI's folding rule in History.
- Compacting finished bodies (D5). Without Electric it sends followers nothing, so it becomes cheap
  to do later.

## Open questions

- **Default budgets.** Proposed client constants: reply text 64 KiB, reasoning a 512 B prefix, tool
  arguments 2 KiB, input 16 KiB, tool output none; tuned per model family after step 4's
  measurement, since visible reasoning (Qwen) and hidden reasoning (GPT) differ in size.
- **Folded tool-call line.** A 2 KiB argument budget covers most calls (p90 1.1 KB for GPT and
  1.5 KB for Qwen; p99 4.0 and 4.6 KB, so a few spill over). A large argument such as a file write
  shows the tool name and size until opened. A fold-computed summary would avoid even that, but changes what the fold stores.
- **Reopening for `follow_bodies`.** Opening a still-running output costs one stream reopen; step 4
  measures whether that is noticeable on a phone.
- **Older pending commands.** The open carries the newest 200 pending command rows, as Electric's
  subset does. An older admitted command still pending in History needs a separate view if that
  workflow warrants it.
