# Session view synchronization

How a Session's rows reach the browser. The browser reads the Session's normalized Events from
History, folds them into rows itself, and keeps what it read on disk. Requirements, with IDs:
[Session sync requirements](session_sync_requirements.md). [Session layering](session_layering.md) owns
command admission, runner identities and execution durability. Endpoints and storage: the
[App README](../app/README.md) and the [History README](../history_service/README.md). Open
acceptance gates: the [conversation acceptance record](../debug/conversation_acceptance.md).

## Requirements

- A Session has one ordered history. Existing items can change anywhere in it, including
  parallel tools completing out of order. Editing earlier user input, forks and branches
  are outside this contract.
- Opening a Session reads its tail and current controls without replaying its history.
  Earlier items load only on demand. Rendering is virtualized.
- Server processes may not require a complete conversation in memory. Server state scales with
  selected windows and content, active execution state and bounded batches, not total conversation
  length or the number of raw frames.
- Text and tool arguments stream when the harness exposes deltas. Completion may replace
  the accumulated value. Tool results update the invocation they identify.
- Reads cost the requested entries and selected content, independent of total conversation
  length apart from indexed lookup. A count limit does not promise a response byte bound.
- The runner persists entries before pushing them; History commits them before serving them.
  Multiple replicas and listeners share committed state. Disconnecting a reader does not interrupt
  execution.
- A reader learns of changes over a held stream, never by asking again on a timer. Only a failed
  request waits before the next.
- Raw capture is independently optional in the target storage model. Retained evidence is
  accessible at the item or turn that produced it, as well as in original chronology.

A short conversation is not a small replay: an eight-turn staging Session (2026-09-15) held 3,091
Events, about 1.79 MB as SSE, for 6,278 bytes of completed text and reasoning, most of it native
frames and streamed deltas. So a view reads only the kinds its fold uses, without the deltas a
completion repeats, under byte budgets.

## Components

```mermaid
flowchart LR
    runner[Runner event stream] -->|push| ingress[History ingress and archive]
    ingress --> db[(History DB: Events and fold rows)]
    db --> reads[History reads]
    reads --> app[App history caller facade]
    app --> window[Browser window and fold]
    window <--> cache[(IndexedDB cache of Events)]
    window --> react[React conversation view]
```

- **History** commits each pushed batch of Events, then serves it. Its Go fold
  (`history_service/internal/sessionfold/`) still writes fold rows: Session summaries come from
  `session_history_summary` and `session_view_checkpoint`, and `ReadSessionViewEntities` and
  `ReadEntityEvidence` read the rows. They go with the History representation change
  ([`JOURNAL_REPRESENTATION_DESIGN`](../plans/task_dag.md#journal_representation_design--history-as-stored-journals)).
- **The App** serves History's reads to the browser over binary Connect under `/upstream/history/`,
  a plain proxy calling History with the App's SVID. Browser-session authorization stays at the
  App. The App sets its `Agentplane-Cache-Account` header on `ListSessionTurns`, the browser's first
  read of a Session.
- **The browser's window** (`frontend/sessions/history_sync/window.ts`) holds Events and folds
  them with `sessions/fold/session_fold.ts` into the same `SessionViewEntity` rows History's fold writes,
  so the row views render either. Both folds are held to `sessionfold/golden.json`.

A fold change ships with the frontend: the cache holds Events, and the new fold reads them. No
projection epoch, refold or cache reset.

## Model

- **Position:** the entry cursor. Cursors are sparse: settlements, removals and filtered kinds leave
  gaps.
- **Turn:** the entries from a `TurnStarted` to its `TurnCompleted`, and the confirmed inputs that
  name it. Each journal block holds one kind and lists its cursors, so History counts a turn's
  entries by kind without decoding payloads. Turn IDs are opaque and come from the translation:
  Codex's adapter passes the app-server's own turn IDs through; Claude Code has none, so its adapter
  mints `turn-<uuid>` per input and ends the turn at Claude's `result` frame; the Sampler uses the
  input command's ID.
- **Item:** the entries sharing an `item_id`: `ItemStarted`, its deltas, `ToolArguments`,
  `ItemCompleted`, and `ConversationReconciled` entries that name it. `ItemCompleted` and
  `ToolArguments` carry the whole content, so a completed item's deltas add nothing. History takes an
  item's kind from its `ItemStarted`; `ItemCompleted` carries none.
- **Watermark:** `through_cursor`: every entry through it has been sent or filtered out.

Entries never change, so a repeated entry is the same entry. Settled and removed ranges delete held
entries. A cut body is replaced by a read of more of it.

History keeps nothing between requests. A stream holds its request and the per-item byte counts it
has sent, so any replica serves any stream (O2). A reconnect repeats the request from the watermark,
saying the reader holds the window there, so History sends none of it again (P6).

## Reads

| Read                | Returns                                                                                                    |
| ------------------- | ---------------------------------------------------------------------------------------------------------- |
| `ListSessionTurns`  | Newest turns first, paged by `before_turn_id`, with first and completing cursors and per-kind entry counts |
| `FollowSession`     | Entries after a cursor, then live, with window context and followed items                                  |
| `ReadSessionEvents` | A page after or before a cursor, or by turn, item or command ID, with page context                         |
| `ReadEventBodies`   | More of cut bodies, from an offset or as their last bytes                                                  |

Every view read names the kinds the fold reads (`VIEW_KINDS` in `history_sync/view.ts`) and one
view filter:

- `skip_superseded_deltas` drops the deltas an item's completion repeats.
- **Body budgets**, the first match applying: reasoning text a 512 B prefix, other text 64 KiB,
  tool arguments 2 KiB, tool output only its size, input 16 KiB. A cut body comes with a `BodyCut`:
  its field, the bytes sent and the full size. A running item's deltas stop at its budget, counted
  from its start.
- `window_context` (streams only) sends, before the first entries, what the window needs from before
  its start: the latest model, effort and harness lifecycle changes, the latest turn start and what
  ended it, the open turn's inputs, items the window continues, and open command admissions. A live
  entry naming an older item or command gets that item's start or that command's admission first.
  With `window_held`, a stream sends only those dependencies and followed items' later entries.
  Page reads return the same context, with continued items as their `ItemStarted` only.
- `follow_items` follows named items whole from their held cursor.

Bounds (`history_service/internal/storage/`): 100 listed turns, 20 turn reads, 32 item or command
reads, 32 followed items, 16 budgets of at most 256 KiB, body reads of 100 bodies and 4 MiB. Stream
frames hold at most 128 entries or 1 MiB.

**Budget sizes.** Staging tails, 2026-12-23: the newest 90 fold rows of each Session active in 30 days
(232 GPT Sessions, 40 Qwen). Tool arguments were p90 1.1 KB (GPT) and 1.5 KB (Qwen), p99 4.0 and
4.6 KB. GPT shows only reasoning summaries (p99 112 B); Qwen streams its reasoning in full (p99
21 KB). Tool output was p99 34 KB and 14 KB, at most 2.6 MB; over all stored revisions, p99 265 KB
and at most 50 MB. An open under these budgets was estimated at about 49 KB (GPT) and 69 KB (Qwen),
against 164 and 196 KB with every body.

## Browser window

- **Open.** List the newest 20 turns, then:
  - fold the Events this browser saved and follow on from their watermark, when the turns since then
    hold at most 1,000 entries, deltas not counted;
  - otherwise follow from the oldest listed turn that, with the newer ones, fills about 90 rows
    (items and confirmed inputs). The window opens at the completion of the turn before it, so a row
    joining the two is whole from the first screen;
  - a newest turn of more than 1,000 entries opens with a page back from the tail, then follows;
  - a Session with fewer turns than listed is followed from its start.

  Rows show once the stream is caught up, or at once from saved Events. A Session History does not
  have yet waits on its summary watch.

- **Scroll back.** A page of 300 entries before the window's start, then item reads for the items
  the page continues.
- **Bodies.** Opening a cut body reads the rest with `ReadEventBodies` from the bytes held. A body
  still streaming is followed instead: the stream reopens with its item in `follow_items`, which
  leave once completed.
- **Commands.** Commands this browser sent are read by ID however old, so their outcomes stay
  visible.
- **Reconnect, roll, lease end.** `reconnect_required` reopens the stream at once from the watermark
  with the same request; a failed stream reopens after a backoff. Once a stream of the window has
  caught up, later ones set `window_held`. Each opening's first stream, saved Events included, asks
  for the whole window, as saved Events may no longer match History. A failed read stops the
  window's reads until it is retried.
- **Leaving a Session** suspends its window, which closes its stream. The 8 most recently left
  windows stay in memory and follow on when the reader returns.

## Browser cache

- The IndexedDB database `agentplane-history-v2` lives in the `agentplane-history` storage bucket,
  which logout clears with `Clear-Site-Data`. One record per account and Session holds binary
  `EventEntry` messages, their `BodyCut`s, the cursors they cover and whether older entries exist.
  Folded rows live in memory only.
- A window saves 2 s after it changes, and when it is suspended or closed.
- Past 90% of the storage quota, the least recently used Sessions go until usage is at 80%.
- The format changed, so the client deletes the retired `agentplane-history-v1` without awaiting it.
  **Gotcha:** never delete object stores in `upgradeneeded`: on 2026-12-22 that most likely held
  every Session before its first window while a 784 MB cache upgraded.

## Fold

`Segment` is the readable unit. Its first-observed runner cursor identifies and orders it
within the source. Later changes preserve that position. Its `revision_cursor` identifies
its latest modification.

An `Item` accumulates assistant text, reasoning, or a tool invocation. Its text, arguments
and output have independent references. Its observed completion is separate from whether
its bodies are loaded. A known turn association stays attached across later updates.
Confirmed input separates its selectable body from harness identity, turn and origin command IDs.
Turn boundaries, model effects and harness lifecycle observations retain their existing Event
types. Command admission/outcome observations produce separate command summaries. Display grouping
is a rule over the loaded items; it does not require an entire turn or an ever-growing group object.

| Observation                             | Projection                                                                                        |
| --------------------------------------- | ------------------------------------------------------------------------------------------------- |
| Confirmed user input                    | Preserve confirmed text and all origin command IDs at confirmation position.                      |
| Item start or first mention             | Establish identity, order and available turn context.                                             |
| Text / argument / output delta          | Append content to that item's named field; preserve other fields' references.                     |
| Complete arguments or item completion   | Replace the field with its authoritative value unless it is the streamed text; keep its position. |
| Command admitted                        | Record pending summary and exact admission provenance.                                            |
| Command effect, failure or noop         | Settle that same command, including one outside loaded history.                                   |
| Turn interrupted / failed, harness lost | Preserve explicit outcome; unfinished items do not become successful completions.                 |
| Native, stderr, test checkpoint         | Advance projection coverage without inventing a conversation item. Keep evidence separately.      |

Updates address item identities, never "the last message". For example, tools A then B
start at cursors 100 and 110; B completes at 120 and A at 130. Their final order remains
A, B, with revisions 130, 120. Partial tool arguments are text until an authoritative
complete JSON value arrives. Do not invent argument streaming for a harness that exposes
only the complete arguments.

Unknown semantic observations halt the affected projection with an explicit diagnostic.
Unknown native traffic remains available when captured. New harness-native kinds need an
adapter decision; treating every unknown item as a tool call is not a domain definition.

`ViewState` carries the folded position, controls and unresolved commands. A runner `Attached`
snapshot can be ahead of the archive and must not seed event-derived controls. An HTTP admission
receipt likewise does not advance the folded position.

A body is whole, cut by a budget, or not yet observed; included empty content is distinct from
each. An actively streaming value is complete at its current revision. Body selection does not
remove item metadata or completion facts.

## Storage and durability

History's fold keeps its own checkpoint over the raw log. Each fold transaction validates its
source and checkpoint, loads the affected prior records, applies a batch and commits changed records
and content. An unrecognized Event or a broken fold stops the fold, never the raw copy; fold lag and
errors are visible to authorized operators, and a fold never advertises a cursor beyond the
committed raw prefix. Work is proportional to incoming observations, touched entities and new
content; neither replay nor rebuild needs a complete conversation in memory.

```text
harness output -> runner commits entries -> runner pushes them to the History Service ingress
               -> ingress commits raw entries + Session checkpoint, then acknowledges
               -> History serves committed entries -> the browser folds them
```

Batching amortizes commits without requiring provisional browser text. Runner-process or History
Service crashes replay from committed checkpoints. An uncommitted runner entry has not been pushed.
Permanent runner-volume loss can lose observations the ingress has not yet acknowledged; committed
history survives under the history database's storage guarantee. Output the runner never received
is outside this guarantee.

Runner restart uses persisted recovery state, indexed pending commands and paged journal reads.
During execution, retain required active state and bounded journal buffers; page historical entries
from disk rather than accumulating them in process memory. Native harness context and resume cost
are separate measurements; bounding Agentplane's memory and work does not prove Claude/Codex's own
execution or resume is bounded.

## A command response is lost

Keep the exact local Command and ID. Query that ID, including settled commands outside the
visible history. `NotObservedThrough` is not a NACK. Retrying uses the same ID and payload;
a different ID risks duplicate work. Admission marks saved intent, while model/interrupt
controls change only on their observed effects. The runner remains the only command queue.

## Raw and debug surface

An item has indexed evidence associations to its producing observations and their native
`source_sequences`. These are many-to-many and demand-paged, never an ever-growing list in
the item's row. Evidence with no item association belongs at its turn/lifecycle
position. Offer both "evidence for this item" and original chronological inspection.
Retained raw identities remain source/sequence pairs independent of projection epoch.

Durable semantic content and execution facts, the browser's cache, and optional raw/native capture
have separate lifetimes. Omitting content from browser reads changes none of these retention
policies.

Initially retain all current Events. Before allowing capture to be disabled, make the
semantic journal/checkpoints sufficient for projection and recovery without native frames.
The existing dense Event stream mixes native and semantic observations: simply dropping
Native rows would violate its contiguous-prefix checks. Define a semantic replication
sequence/checkpoint and independent raw identities first; missing capture must
not look like a corrupted semantic stream. Keep native resume artifacts under their own
ownership, separate from debug capture.

Raw batches may live compressed in object storage with indexed manifests in PostgreSQL,
without one database transaction per packet. Record whether evidence was not captured,
expired, not yet archived or lost. Raw-free recovery cannot reinterpret discarded native
traffic after an adapter bug. Journal compaction must wait for durable downstream uptake
or a sufficient retained checkpoint; it must not delete the only recoverable content.

## Frontend ownership

The window owns the open Session's server state: components read its folded rows rather than copying
them into another mutable store. Drafts, local unconfirmed commands and viewport/disclosure state
retain their distinct local provenance. Logout ends streams and clears user-scoped caches.

Virtualization limits mounted DOM independently of network/cache limits. Unloaded bodies, fetch
failures, empty bodies and incomplete harness output must look different. New output follows the
bottom only while the reader is already there.

**Accepted browser state (D6).** An open window keeps every entry it loaded, including those that
arrive at the tail while the reader is elsewhere; only the disk cache is trimmed. The owner accepts
this growth for now. If D6 is prioritized, keep the tail and the reading window independently and
evict the rest, so that rereading an evicted page reads it afresh; check that held entries and
retained heap stabilize for fixed interests as history grows, while drafts and the visible scroll
anchor survive.

## Rejected designs

- **Electric over the fold tables.** Electric synchronized the fold rows to the browser until
  2026-12, through one shape per Session and per payload field. It went because:
  - a saved shape offset resumes the Session's whole change log since then, including rows the
    reader never loaded, and a streaming row appears once per append; no request asks for the tail
    first;
  - server events retire client positions: on 2026-12-22 History migration 39 held Electric's
    replication slot back until PostgreSQL invalidated it four times, and a switchover invalidated
    it again; each time Electric purged its shapes and open clients re-read their windows;
  - it ran as one `Recreate` replica with its shape logs on a 5 GiB `emptyDir`, and its logical slot
    pinned History's WAL;
  - a fresh window read ahead the bodies of every row it held.
- **History serving fold rows.** A stream over the fold tables with the same budgets opens for about
  35 KB (GPT) and 55 KB (Qwen), 20 to 30% less than Events. It keeps the view in History, with a
  projection epoch and a refold on every fold change. On 2026-12-23 the operator chose the frontend
  fold; the fold "is really kinda a _view concern_".

The harness-to-Event translation still runs in the Runtime adapters and the Sampler. Moving it to
where the fold runs is
[`JOURNAL_REPRESENTATION_DESIGN`](../plans/task_dag.md#journal_representation_design--history-as-stored-journals).
