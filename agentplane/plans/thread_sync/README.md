# Thread sync over History events

**Accepted 2026-12-23 22:53 UTC.** Replace Electric with History's event stream, filtered per
item, and fold the thread view in the frontend. History stops serving the fold to the browser. No
schema or data change: the fold tables and their writer stay until the History representation
change
([`JOURNAL_REPRESENTATION_DESIGN`](../task_dag.md#journal_representation_design--history-as-stored-journals)).
Operator, 2026-12-23 20:05 UTC: "probably not bundling this together with a representation change
of the database - we might do that part at some point later". At 22:11 UTC the operator chose
folding in the frontend over a History API serving fold rows.

Operator, 22:53 UTC: "okay, i will accept this. it's not super optimized, but it does gets us closer
to being sane". History still persists "this artificial format", but sending it only raw harness
events would move the conversion "from env runtime into history or into frontend / history's
clients, and that would be painful. so we will just get rid of electric, and accept the new rpc's
for now speaking a language that we might want to get rid of later."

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

| Goal                 | Mechanism                                                                                                           |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- |
| Streaming            | `FollowSession` with a view filter: Events as they commit, deltas only for items still running                      |
| Range fetches        | `ReadSessionEvents` by turn ID, item ID or cursor, under the same filter                                            |
| Filtering            | superseded deltas dropped; byte budgets per field and item kind: whole, a capped prefix, or only a size             |
| Tail jump from stale | list the newest turn IDs, then read them with the window's context first; then only items the cache held as running |
| On-device cache sync | the cache holds Events by cursor; it syncs by `after_cursor` and drops settled and removed ranges                   |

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

## Why fold in the frontend

Operator, 21:53 UTC: "i'm considering maybe actually moving the fold into the frontend". 22:02 UTC:
the fold "is really kinda a _view concern_", and "i am still thinking of eventually having history as
it exists today mostly becoming a debug affordance", where "the relatively raw harness json" matters
more and friendly display lives mainly in the authored-thread view.

- **A fold change ships with the frontend.** No projection epoch, refold or cache reset: the cache
  holds Events, and a new fold reads them.
- **Debugging needs Events near at hand.** An item's Events are already in the cache, and its native
  frames are one read away.
- **One fold.** The browser's is the only one. Operator, 22:19 UTC: "it's not good to try to do
  fold-like jobs in two places (actions service and history, be that history's frontend or
  backend)", and Action Service actions should be "thin wrappers around history grpcs". So
  `history/read_turns` and its `TurnProjection` go. Agents list turn IDs and read them through thin
  wrappers of the History RPCs below. They still read one format across harnesses: normalized Events
  are one schema for Codex, Claude and the Sampler.
- **Cost.** About 1.3 to 1.4 times the bytes of a fold-row API per open (below), and a TypeScript port
  of `threadfold`: 1,308 lines of Go plus 1,231 of tests. Its `golden.json` corpus already carried one
  port, from the Python fold to Go.

**Considered: History serving fold rows.** A `WatchThread` stream over today's fold tables, with the
same byte budgets, opens for about 35 KB (GPT) and 55 KB (Qwen), 20 to 30% less than this plan. It
keeps the view in History, with a projection epoch and a refold on every fold change. The operator
chose the frontend fold at 22:11 UTC.

**Later: the translation joins the fold.** Today the Runtime adapters and the Sampler translate
harness JSON into normalized Events, and History folds those into rows. Operator, 22:44 UTC: producing
that "universal language" is part of the same "fold these N different harnesses into a roughly
similar representation shape", "whether it happens in the history backend or if it happens inside
the app frontend", and "eventually we should send into history basically _just_ the harness-specific
events". But "actually moving all of this into one place, that would be too big a project. let's
keep that part for later". So this plan moves only the row fold, and the adapters keep emitting
Events.

## Staging sizes

Read-only samples of the History database on the standby, 2026-12-23: the newest 90 fold rows of each
thread active in the last 30 days, uncompressed bytes per 90 rows. The model family comes from the
model ids in each thread's lifecycle rows: 232 GPT threads, 40 Qwen (local), 4 Claude, 2 Gemini,
10 unknown. GPT shows only reasoning summaries; Qwen streams its reasoning in full.

Journal entries covering those rows, by kind (22:00 UTC):

| Kind                       | GPT     | Qwen    | Per entry, p50 GPT / Qwen |
| -------------------------- | ------- | ------- | ------------------------- |
| `BoundaryRecord`           | 5.89 MB | 9.05 MB | 472 B / 460 B             |
| `Native`                   | 4.66 MB | 109 KB  | 366 B / 366 B             |
| `ExecutionProgress`        | 909 KB  | 3.01 MB | 152 B / 152 B             |
| `ToolArgumentsDelta`       | 406 KB  | none    | 116 B / none              |
| `TextDelta`                | 73 KB   | 1.65 MB | 133 B / 126 B             |
| `ItemCompleted`            | 129 KB  | 162 KB  | 286 B / 793 B             |
| `ToolArguments`            | 23 KB   | 29 KB   | 443 B / 590 B             |
| `ItemStarted`              | 9 KB    | 9 KB    | 128 B / 113 B             |
| Output deltas and the rest | 16 KB   | 5 KB    |                           |

The view needs none of the first three kinds. The rest comes to 656 KB for GPT and 1.86 MB for Qwen,
mostly deltas that the item's completion repeats in full.

Bodies in the fold rows of the same tails (21:36 UTC):

| Body           | GPT    | Qwen   | GPT p50 / p90 / p99     | Qwen p50 / p90 / p99    |
| -------------- | ------ | ------ | ----------------------- | ----------------------- |
| Tool output    | 124 KB | 69 KB  | 778 B / 6.4 KB / 34 KB  | 719 B / 5.2 KB / 14 KB  |
| Tool arguments | 20 KB  | 25 KB  | 333 B / 1.1 KB / 4.0 KB | 482 B / 1.5 KB / 4.6 KB |
| Reasoning text | 0.5 KB | 81 KB  | 0 B / 41 B / 112 B      | 835 B / 5.7 KB / 21 KB  |
| Reply text     | 3.3 KB | 5.9 KB | 229 B / 783 B / 2.4 KB  | 129 B / 2.4 KB / 5.9 KB |
| Command input  | 0.9 KB | 0.3 KB | 139 B / 141 B / 1.2 KB  | 124 B / 139 B / 506 B   |
| All bodies     | 149 KB | 181 KB |                         |                         |

The largest tail bodies are a 2.6 MB GPT tool output and a 54 KB Qwen reasoning block. Over all
stored revisions, output is p99 265 KB and at most 50 MB, so body reads need byte bounds. The newest
fold position across 498 threads is p50 904, p90 7,446, p99 41,147 and at most 115,898.

## Model

- **Position:** the entry cursor. Cursors are sparse: settlements, removals and filtered kinds leave
  gaps.
- **Turn:** the entries from a `TurnStarted` to its `TurnCompleted`, and the confirmed inputs that
  name it. Turns are what a reader lists and reads by ID. Each journal block holds one kind and lists
  its cursors, so History counts a turn's entries by kind without decoding payloads; the frontend
  sizes unread turns from those counts. Turn IDs are opaque and come from the translation: Codex's
  adapter passes the app-server's own turn IDs through; Claude Code has none, so its adapter mints
  `turn-<uuid>` per input and ends the turn at Claude's `result` frame; the Sampler uses the input
  command's ID.
- **Item:** the entries sharing an `item_id`: `ItemStarted`, its deltas, `ToolArguments`,
  `ItemCompleted`, and `ConversationReconciled` entries that name it. `ItemCompleted` and
  `ToolArguments` carry the whole content, so a completed item's deltas add nothing. History takes an
  item's kind from its `ItemStarted`; `ItemCompleted` carries none.
- **Watermark:** `through_cursor`, as `FollowSession` reports it today.
- **Held state:** the turn list, the turns held in full under one view filter, their entries, and
  the items in them that had not completed.

Client rules: entries never change, so a repeated entry is the same entry. Settled and removed
ranges delete held entries. A cut body is replaced by a read of more of it.

The server keeps nothing between requests. A stream holds its request and the per-item byte counts
it has sent, so any replica serves any stream (O2), and a reconnect is the same request (P6).

## API

Changes to `history_service/api/history/history_service.proto`; RPCs not shown are unchanged.
`FollowSession` gains `BROWSER_ACCESS_CALLER`. Reads name absolute IDs. Operator, 22:28 UTC: "the
api should be more like "give me ID 123456" or "tell me last 20 turn IDs"", not "give me whatever
turn is 3 turns ago from the current one". So `StartBack` goes; it has no caller outside History's
tests.

```proto
service HistoryService {
  // Changed: a view filter, window context, browser access; no back start.
  rpc FollowSession(FollowSessionRequest) returns (stream FollowSessionResponse);
  // Changed: a view filter, and reads by turn, item or end cursor.
  rpc ReadSessionEvents(ReadSessionEventsRequest) returns (ReadSessionEventsResponse);
  // New: the Session's turn IDs, newest first.
  rpc ListSessionTurns(ListSessionTurnsRequest) returns (ListSessionTurnsResponse);
  // New: body text of entries, in byte-bounded parts.
  rpc ReadEventBodies(ReadEventBodiesRequest) returns (ReadEventBodiesResponse);
}

message FollowSessionRequest {
  // Fields 1, 2 and 4 to 6 unchanged.
  // Removed: the StartBack start.
  reserved 3;
  // New: filters for a thread view. Absent keeps today's stream.
  ViewFilter view = 7;
}

message ReadSessionEventsRequest {
  string session_id = 1;
  // Changed: one selection. after_cursor keeps its number.
  oneof select {
    uint64 after_cursor = 2;
    // New: the newest limit matching entries before this cursor.
    uint64 before_cursor = 6;
    // New: these turns' entries. At most 20.
    TurnIds turns = 7;
    // New: these items' entries wherever they are, with the ConversationReconciled
    // entries that name them. At most 32.
    ItemIds items = 8;
  }
  // Fields 3 and 4 unchanged.
  ViewFilter view = 5;
}

message TurnIds {
  repeated string turn_ids = 1;
}

message ItemIds {
  repeated string item_ids = 1;
}

message ReadSessionEventsResponse {
  // Fields 1 to 5 unchanged.
  // New, with a view filter.
  repeated BodyCut cuts = 6;
  // New: with view.window_context.
  WindowContext context = 7;
}

message ListSessionTurnsRequest {
  string session_id = 1;
  // At most 100.
  uint32 limit = 2;
  // Absent lists from the newest turn.
  string before_turn_id = 3;
}

message ListSessionTurnsResponse {
  // Newest first.
  repeated SessionTurn turns = 1;
  uint64 through_cursor = 2;
}

message SessionTurn {
  string turn_id = 1;
  // Its TurnStarted entry.
  uint64 first_cursor = 2;
  // Its TurnCompleted entry; absent while the turn runs.
  optional uint64 completed_cursor = 3;
  agentplane.proto.TurnStatus status = 4;
  // The turn's entries by kind, to size it before reading it.
  repeated KindCount counts = 5;
}

message ViewFilter {
  // Drop TextDelta, ToolArgumentsDelta and ToolOutputDelta entries of an item whose completion
  // (ItemCompleted, or ToolArguments for argument deltas) the read covers. History reads the
  // range's completions first, so a page never sends deltas its range supersedes.
  bool skip_superseded_deltas = 1;
  // The first budget matching a body's field and item kind applies. A body no budget
  // matches comes whole.
  repeated BodyBudget bodies = 2;
  // Items whose bodies and deltas come whole whatever their budget: disclosures the reader
  // has open. Each names the bytes already held; an open first sends the item's later
  // deltas past them. At most 32.
  repeated FollowedItem follow_items = 3;
  // Send what the view needs from before the read's first entry: a context frame on
  // FollowSession, the context field on ReadSessionEvents.
  bool window_context = 4;
}

enum BodyField {
  BODY_FIELD_UNSPECIFIED = 0;
  // ItemCompleted text and TextDelta.
  BODY_FIELD_TEXT = 1;
  // ToolArguments and ToolArgumentsDelta.
  BODY_FIELD_TOOL_ARGUMENTS = 2;
  // ItemCompleted tool output and ToolOutputDelta.
  BODY_FIELD_TOOL_OUTPUT = 3;
  // CommandAdmitted input and HarnessUserMessageConfirmed text.
  BODY_FIELD_INPUT = 4;
}

message BodyBudget {
  BodyField field = 1;
  // Empty matches every item kind.
  repeated agentplane.proto.ItemKind item_kinds = 2;
  // Bodies up to this size come whole. At most 256 KiB.
  uint32 max_bytes = 3;
  // Longer bodies come as their first prefix_bytes, cut on a character boundary, and a
  // running item's deltas stop there. 0 sends no text. At most max_bytes.
  uint32 prefix_bytes = 4;
}

message FollowedItem {
  string item_id = 1;
  uint64 held_bytes = 2;
}

// A body a budget cut short.
message BodyCut {
  uint64 cursor = 1;
  BodyField field = 2;
  uint64 full_bytes = 3;
  uint64 kept_bytes = 4;
}

message KindCount {
  EventKind kind = 1;
  uint64 count = 2;
}

message Entries {
  // Field 1 unchanged.
  // New, with a view filter.
  repeated BodyCut cuts = 2;
}

message FollowSessionResponse {
  oneof frame {
    // Fields 1 to 5 unchanged.
    // New: only as the first frame, with window_context.
    WindowContext context = 7;
  }
  // Field 6 unchanged.
}

// What the view needs from before the window, in ascending cursor order and under the
// request's filter.
message WindowContext {
  // The latest entry of each view-state kind (model, reasoning effort, harness lifecycle),
  // the TurnStarted and confirmed inputs of the turn the window starts in, the ItemStarted
  // of items the window continues, and CommandAdmitted entries still open at the window
  // start: no confirmation, failure or no-op names them yet.
  repeated .agentplane.proto.EventEntry entries = 1;
  repeated BodyCut cuts = 2;
}

message ReadEventBodiesRequest {
  string session_id = 1;
  // At most 100.
  repeated BodyRead reads = 2;
  // The response stops at this many bytes of text, on a character boundary. At most 4 MiB.
  uint32 max_bytes = 3;
}

message BodyRead {
  // ItemCompleted or ToolArguments entry, or an item's first delta for a running item.
  uint64 cursor = 1;
  BodyField field = 2;
  oneof from {
    // Bytes already held.
    uint64 offset = 3;
    // Only the end, for a long command output.
    uint32 last_bytes = 4;
  }
}

message ReadEventBodiesResponse {
  repeated EventBody bodies = 1;
}

message EventBody {
  uint64 cursor = 1;
  BodyField field = 2;
  uint64 offset = 3;
  string text = 4;
  uint64 full_bytes = 5;
}
```

With `skip_superseded_deltas`, a live stream still sends a running item's deltas up to its budget,
then its completion. Errors follow the other History reads: `NOT_FOUND` for a missing or
out-of-scope Session or turn, `INVALID_ARGUMENT` for a bound, `OUT_OF_RANGE` for a cursor past the
tail.

## Cases

Byte figures use the staging sample above, uncompressed, with these budgets: reply text 64 KiB,
reasoning a 512 B prefix, arguments 2 KiB, input 16 KiB, output only its size.

- **Fresh open.** `ListSessionTurns` for the newest 20 turns, then `FollowSession` from the first
  cursor of the oldest turn that, by the counts, fills about 90 rows, with the view kinds, the budgets,
  `skip_superseded_deltas`, `window_context` and `follow`. About 49 KB for a GPT thread and 69 KB for
  a Qwen one (estimated from the per-kind sizes), against 35 and 55 KB for a fold-row API and 164 and
  196 KB with every body. An item costs two envelopes, start and completion, where a fold row is one.
  The list costs one more round trip. A newest turn too long to show whole is read from its end with
  `before_cursor`, then followed.
- **Reload from a stale cache.** Cached turns at watermark W; the agent has run on. Cached Events
  fold and show at once, marked as not yet current. `ListSessionTurns` names the new turns; the open
  follows from the oldest of them it shows. Items the cache held as running come by item ID. Turns
  between the cache and the tail are sized from their counts and load only if the reader scrolls
  there (E2, E5).
- **Scroll back.** `ReadSessionEvents` for the next turn IDs in the list, with the same filter (E4),
  listing further back with `before_turn_id` when the list runs out. An item split across turns
  joins in the cache.
- **Open a large tool output.** The folded row shows its size from `BodyCut`. Opening reads the first
  64 KiB with `ReadEventBodies`; "show more" reads on from the returned offset; `last_bytes` shows
  the end of a long command first. A still-running call reopens the stream with it in
  `follow_items`.
- **Streaming reasoning.** Folded, a visible reasoning block such as Qwen's streams its first 512 B,
  enough for its folded line, then only its completion. Expanding it reopens the stream with it in
  `follow_items`, which sends the deltas past the held bytes and follows it; collapsing it reopens
  without it.
- **Reconnect, roll, lease end.** Reopen from `through_cursor` with the same filter, as
  `FollowSession` callers do today.
- **Fold change.** A frontend deploy. The new fold reads the cached Events; nothing on the server.
- **Background refresh.** When the sidebar's summary watch shows a cached thread changed, the client
  may open the stream and close it at the first `caught_up`. Client policy; off on a metered
  connection.

## Frontend fold

- `sessions/fold/` ports `threadfold` to TypeScript and emits the same `ThreadEntity` messages, so
  `thread_cards.tsx` and the row views render unchanged. Vitest specs run the `golden.json` scenarios
  against it.
- The fold is incremental: entries apply in cursor order, and an entry outside the held turns (an
  item read, a window context) applies as the Go fold applies an out-of-order batch.
- The evidence view takes an item's cursors from the fold. `ReadNativeFrames` reads by observation
  cursor; its entity key and epoch fields go when `ReadEntityEvidence` does.

## Browser cache

- An entry per Session stores the turn list, the held turns and the view filter they were read with,
  entries as binary `EventEntry`, body cuts, extra body text read by offset, and the watermark.
  Folded rows live in memory only.
- One IndexedDB transaction writes a frame's entries with the watermark they are current to, so a
  saved watermark never claims entries the cache lacks.
- A changed default budget leaves held entries valid: a cut body reads more on demand.
- The format changes, so the client opens a new IndexedDB database and deletes
  `agentplane-history-v1` without awaiting it. Never delete object stores in `upgradeneeded`: on
  2026-12-22 that most likely held every thread on "Loading thread…" while a 784 MB cache upgraded.
- Eviction stays as it is (bodies first, then threads, least recently used) in the
  `agentplane-history` bucket that logout clears. A client may drop held turns far from the reader.
  D6 stays deferred.

## App and authorization

- The App adds `FollowSession`, `ListSessionTurns` and `ReadEventBodies` to its `history` upstream
  binding, the caller facade that forwards `ReadSessionEvents` and `WatchSessionSummaries`. No App
  handler, cache or RPC. It sets its `Agentplane-Cache-Account` header on `ListSessionTurns`, the
  browser's first read of a thread, as on `ReadThreadEntities`. The browser uses binary Connect
  through `followConnect`.
- History applies the caller's Identity scope as for `ReadSessionEvents`. `FollowSession` already
  ends with `reconnect_required` at its lease or a drain, so a revoked reader is refused at its next
  open.
- Bounds: 100 listed turns, 20 turn reads, 32 item reads, 32 followed items, budgets at most
  256 KiB, body reads 4 MiB. Frames stay at 128 entries or 1 MiB, as today.

## Rollout

Each step ships alone and is a [task DAG](../task_dag.md#11-history-reads-and-follows) node.
Electric keeps serving until step 5, which removes the rollback. Operator,
2026-12-23 21:44 UTC: "happy with this change invalidating the frontend's cache, and it can be an
incompatible cutover that requires a frontend reload", so the frontend switches in one change with
no side-by-side period.

1. **History reads** (`HISTORY_VIEW_FILTERED_READS`): `ViewFilter` on `FollowSession` and `ReadSessionEvents`; turn, item and
   `before_cursor` reads; `ListSessionTurns`; `WindowContext`; `ReadEventBodies`; `StartBack`
   removed. Go component tests over Postgres; no k3s. Tests: a delta is dropped only when its
   completion is covered; a running item stops at its prefix and resumes with `follow_items`; the
   window context carries open commands and continued items; a turn read includes its confirmed
   inputs; turn counts match the turn's entries.
2. **App routing** (`HISTORY_READS_APP_ROUTES`) of the three procedures. The cache-account header
   moves to `ListSessionTurns` with step 4.
3. **Agent reads** (`AGENT_HISTORY_THIN_READS`): `history/read_session_events` passes the new selection and view filter through
   and returns History's response as is; a new `history/list_session_turns` wraps
   `ListSessionTurns`. Remove `history/read_turns` and
   its `ReadTurns` and `TurnProjection` (`action_service/internal/sessionclient/`); the agent guides
   (`action_service/docs/agents/session_delegation.md`, `action_service/session_delegation/README.md`)
   and the App's `read_turns` notification and rendering move to `read_session_events`.
   `wait_for_turn` already wraps `FollowSession`.
4. **Frontend fold and cutover** (`THREAD_SYNC_WITHOUT_ELECTRIC`): the fold in `sessions/fold/`, passing
   the golden scenarios, and `sessions/history_sync/`, which replaces `sessions/electric/` as the
   `ThreadSync` implementation (`sessions/thread_sync.ts`) and folds with it, with the new IndexedDB
   database; the thread browser tests move with it. The fold may be written first but lands in the
   same merge as the code that uses it. Operator, 2026-12-23 23:28 UTC: "i'd like to not land an unwired ts api first". The old cache is discarded. A tab opened before the deploy
   keeps using Electric until the new-version notice gets it reloaded. On staging, measure reload
   bytes and time to a usable tail under a slow mobile profile, before and after. Rollback: revert
   the frontend image while Electric is still deployed.
5. **Remove Electric** (`ELECTRIC_REMOVAL`) after a short rollback window: the App's `electricproxy` and
   `/threads/{id}/sync/` route, the Deployment, replication slot and publication, settings and tests.
   Rewrite `docs/thread_view_sync.md`, delete the Electric limits doc and this plan, remove the last
   DAG node, update the system overview and README diagrams. Dropping the slot
   is a staging database change, so that PR states its rollback.

No step migrates data. The running History response-summary rewrite changes boundary-record entries,
which the view filter leaves out.

## Out of scope

- The History representation change. With it, `thread_entity`, the payload tables,
  `ReadThreadEntities` and `ReadEntityEvidence` go. The fold writer stays until then anyway:
  Session summaries come from its `thread_history_summary` and `thread_checkpoint` rows. The Sampler
  test helper `assert_history_ready` moves off `ReadThreadEntities` with it.
- Sending streamed text before History commits it (limits, item 2).
- Run-exact body loading. Steps inside a closed run still get their arguments and reasoning prefix:
  at most about 15 KB of a 90-row GPT open and 35 KB of a Qwen one. Sending only lone steps' bodies
  needs an extra round trip or the UI's folding rule in History.
- Merging an item's start and completion into one message to save an envelope per item.
- Sending History only harness-specific events, with their translation to normalized Events moved
  to where the fold runs. The operator deferred it (above);
  [`JOURNAL_REPRESENTATION_DESIGN`](../task_dag.md#journal_representation_design--history-as-stored-journals)
  holds it.

## Open questions

- **Default budgets.** Proposed client constants as in Cases; tuned per model family after step 4's
  measurement, since visible reasoning (Qwen) and hidden reasoning (GPT) differ in size.
- **Folded tool-call line.** A 2 KiB argument budget covers most calls (p90 1.1 KB for GPT and
  1.5 KB for Qwen; p99 4.0 and 4.6 KB). A large argument such as a file write shows the tool name and
  size until opened.
- **Reopening for `follow_items`.** Opening a still-running output costs one stream reopen; step 4
  measures whether that is noticeable on a phone.
- **Gap sizing.** Counts by kind estimate the rows in a gap; the scroll position may shift when the
  gap loads. Step 4 checks whether that is visible.
