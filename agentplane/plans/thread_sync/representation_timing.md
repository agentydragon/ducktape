# Thread sync: standard patterns and when to replace Electric

This is a design comparison, not a decision to start a replacement. The operator's open questions
are [whether and when to replace Electric](../task_dag.md#thread_sync_without_electric--replace-electric-with-our-own-thread-stream)
and [what History should store and render](../task_dag.md#journal_representation_design--history-as-stored-journals).
The [thread requirements](../../docs/thread_sync_requirements.md) and [moving-window candidate](option_moving_window.md)
remain the contracts and detailed fold-based design to evaluate. The alternatives below use
protobuf for an in-house protocol, as the operator expects; this does not prescribe protobuf binary
as the browser's HTTP encoding.

## The standard shape

Progressive loading is an established composition of **cursor-paged reads, a versioned snapshot,
and a resumable change feed**. Kubernetes' [list and watch](https://kubernetes.io/docs/reference/using-api/api-concepts/#efficient-detection-of-changes)
is one example: a list establishes a resource version, a watch follows changes after it, and an
expired version requires a fresh list. Cursor pagination and an opaque continuation token avoid
using a changing row count as the reader's position. This is a pattern to adapt, not proof that
History already implements Kubernetes' snapshot or watch semantics.

In Agentplane, History could own generated protobuf page and watch RPCs, called over native gRPC
by the app. The app already exposes generated HTTP/ProtoJSON facades, and
[`followWatch`](../../app/frontend/transport/watch_stream.ts) consumes their newline-delimited
server streams. History's existing [`FollowSession`](../../history_service/README.md#read-and-follow-one-session)
is a resumable raw-event gRPC stream, useful prior art; it is not yet the proposed journal-view
contract and has no generated browser facade today. A protobuf message schema and gRPC server
stream do not require a custom binary
browser protocol. [Connect for Web](https://connectrpc.com/docs/web/getting-started/) is another
standard protobuf browser transport with server streaming, but switching the existing app boundary
would be a separate decision; browsers do not generally offer client-streaming fetch.

The client can use established state-management machinery as well. Agentplane already uses
[TanStack Query's infinite queries](https://tanstack.com/query/latest/docs/framework/react/guides/infinite-queries)
in [`thread_evidence.tsx`](../../app/frontend/sessions/thread_evidence.tsx) for pages. Prototype
that existing library for the thread's page cache, request cancellation, retries and background
refresh before writing another page manager. Its shared infinite-query cache needs deliberate
coordination between page fetches and refreshes. [TanStack DB](https://tanstack.com/db/latest/docs/overview)
is another candidate for normalized collections and on-demand subsets; its
[query-collection rules](https://tanstack.com/db/latest/docs/collections/query-collection) require
particular care about whether a response replaces a whole collection or just a subset. It is not
currently an Agentplane dependency and warrants a measured prototype, not automatic adoption.

Neither a query cache nor protobuf supplies the snapshot-to-watch consistency contract. The server
and the integration with the client must still establish and test it. Generic cache persistence
also does not by itself prove that a saved set of rows and its resume token were committed together.

A candidate protobuf exchange, with names and fields to review rather than a committed API, is:

```text
ReadPage(thread, before, limit) -> rows, next_page, view_epoch, through
WatchWindow(thread, range, after=through) -> upsert | remove | caught_up | reset_required
ReadBodies(references, held_chunks) -> missing chunks
```

`next_page` is a position in the ordered view; `through` is a change-feed watermark. They are
different tokens and need not be integers. A watch can be a server-streaming RPC or a long-polling
unary RPC; changing a range may mean replacing the request rather than browser-to-server streaming.
The initial page and watermark must refer to the same server state. A later page must be reconciled
with changes that arrived while it was loading; an epoch or retention failure requires an explicit
reset, not guessing from an error message. The examples in the candidate files use JSON/HTTP to
illustrate the exchange; they do not decide the protobuf schema or browser transport.

Today, History's `ReadThreadEntities` protobuf RPC reads an epoch-fenced range or explicit keys,
with a maximum of 200 entities. It does not supply this tail selector, range-delta/watch contract,
or a body-chunk read/watch RPC. `FollowSession`'s cursor describes raw runner entries; it is not a
resume token for changes to folded rows. A fold-based prototype must add and test those pieces,
including the commit-order property, rather than assuming the existing RPCs already provide them.
The current fold holds each entity's latest row, not a retained log of all its revisions. A
revision-based reconnect can converge a reader to current state without replaying every intermediate
edit, provided that the watermark and commit-order guarantees make that delta complete.

## Load heavy content on demand

Pages and watches should carry enough lightweight row information to draw the conversation and
identify a tool call without transferring its full arguments or output. A body reference should
also report its size or another bounded cost estimate so the client can make a prefetch decision.
The reader's policy can eagerly load ordinary visible text and small bodies, and request a large
tool call or output when its disclosure opens. A compact summary must not require downloading the
full body; whether existing summaries have enough information needs a UI and data audit. Individual
tool calls, results, and fields should be selectable independently, including in an older page.

This builds on an existing distinction, but is not the current download behavior: the frontend
[`TODO`](../../app/frontend/TODO.md#bound-reading-thread-bodies-ahead-by-size) records that a fresh
window reads bodies ahead even when a large output is never opened. Restored windows limit that
read-ahead to mounted readers. The fold manifest already records `content_bytes`, but today's
`ThreadPayloadReference` exposes chunk count rather than byte size. Account for body size when designing
the replacement API. Defer tuning browser prefetch and retention until after the migration.

The protocol and client must preserve these properties:

- **Explicit demand and bounded work.** A collapsed heavy body causes no full-body fetch or live
  subscription merely because its row is in a loaded page. Batch nearby requests and use byte and
  concurrency budgets for optional prefetch; prioritize a body the reader has opened. An individual
  huge body needs bounded chunk/range reads as well, not just a limit on the number of bodies.
- **Consistent versions.** A request names an authorized thread, body, field and immutable revision,
  with any held chunks. Fetch only missing chunks up to the extent that reference names; do not
  combine chunks from another generation or show later bytes under an older row's reference. A row
  watch still updates references while a body is collapsed. On expansion, resolve the current
  reference; if it changes during a fetch, reconcile or restart against the new reference.
- **Live only where wanted.** An expanded, still-growing body receives incremental changes without
  retransferring its prefix. Closing it may release body interest while the row remains watched;
  reopening catches up from held chunks or fetches the new revision. Switching threads, closing the
  disclosure, errors, authorization revocation, and unavailable or expired references need explicit
  cancellation or recovery behavior. Body access is authorized independently of the page response.
- **Useful under load.** Show a loading or retry state inside the opened item without blocking other
  rows, page loading, or live updates. Retain scroll anchoring as content appears. Cache complete
  revisions subject to a budget and eviction policy; body eviction must not discard rows or drafts.
  Search, export, and copy-all need explicit full-content behavior rather than silently treating
  unloaded content as absent.

These are reader-visible goals for either representation; they do not require a particular protobuf
wire encoding, fold identity, or a blanket rule that every tool call is lazy. A standard query cache
can manage requests and cancellation, but cannot supply revision matching or authorization by itself.

## Two migration points

|                         | Build over the fold now                                                                                                                                                                                                                        | Wait for the journal decision                                                                                                                                                                                                              |
| ----------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| First delivery          | Replace Electric while the current Thread entity and payload projections still exist.                                                                                                                                                          | Keep the deployed Electric path until the chosen journal/view representation can be served.                                                                                                                                                |
| Value                   | Removes the Electric shape/offset integration and its deployment and replication costs sooner; an independent protobuf path gives an A/B rollback.                                                                                             | Avoids making a temporary fold-specific delta API the long-term contract; may avoid maintaining two projection pipelines.                                                                                                                  |
| Cost and risk           | Must build and operate the missing delta/watch contract now; the current row and body schema may later be replaced. A proto wrapper alone does not make the protocol representation-neutral.                                                   | The timing and outcome of the journal decision are unscheduled; Electric's sync constraints and operational costs continue in the meantime. Native journals exist today, but a per-kind read-time journal view and fold retirement do not. |
| Work reusable in either | Browser paging and scroll behavior, transport adapter, identity/auth boundary, reconnection and expiry semantics, contract tests, and operational measurements can carry forward **if** their messages do not encode fold-specific identities. | The same work can be specified and tested against a small prototype now, without deciding storage or rolling out a replacement.                                                                                                            |

**Recommendation:** do a bounded prototype now, before committing to either migration date. Use
protobuf messages and the existing app facade, and compare the current fold plus a standard
TanStack Query client against a journal-backed mock at the same reader boundary. Then decide whether
its measured Electric savings justify shipping over the fold before the journal decision. This
keeps an earlier migration available without assuming that the eventual journal view has the same
rows, cursors, or body references. Until that evidence changes the decision, retain the DAG's
recommendation to build the production replacement once against the chosen History representation.
If Electric incidents or its measured cost make waiting unacceptable, the fold implementation is
a reasonable intermediate deployment with explicit retirement criteria; a journal rewrite is not a
prerequisite to the prototype.

## Contract the prototype must prove

1. **Page and position.** Fetch a bounded tail and older pages in stable order, with opaque page
   cursors. State the page's scope and snapshot watermark, cursor lifetime, and behavior when a
   projection epoch or representation changes. A token is scoped to the authorized thread and view.
2. **No snapshot/watch gap.** Establish a snapshot and a resumable watch from its watermark such
   that a concurrent append or edit appears exactly once in the resulting state (duplicate delivery
   must be harmless). A watermark is sound only if changes become visible in the order it implies;
   the existing fold candidate specifically needs a commit-order/revision test. Page extension,
   current-window edits, and tail updates must not skip the join between reads and watch.
3. **Resume and recovery.** Persist a resume position only with the state it describes. On ordinary
   reconnect or process roll, replay from the last applied position; on an expired token, epoch
   replacement, missing cache, or detected inconsistency, obtain a new snapshot while retaining
   already displayed rows until replacement is ready. Bound server and browser memory, replay,
   retries and slow-reader buffering; test cancellation and overlapping reloads.
4. **Payloads and commands.** Preserve lazy, incremental body reads, live updates to old rows,
   selected/pending command state, ordering, and scroll anchoring. Keep command admission at its
   existing service boundary. A native journal may need different rendering and body identity;
   do not promise it can reuse the fold's `ThreadEntity` or `revision_cursor` semantics unchanged.
   Exercise a collapsed large tool result, opening and closing it, streaming while expanded,
   revision changes during a fetch, chunk reuse, cancellation and body-cache eviction.
5. **Authorization and rollout.** The app remains a client of History, not a backend dependency;
   backend authorization, revocation and cancellation still apply to every read/watch. Run the
   implementations side by side at the existing `ThreadSync` seam, exercise the same browser
   contract, and select a deployment default with a rollback. Retire Electric's slot, shapes and
   deployment only after the replacement is selected and rollback is no longer needed.

A useful first experiment is one thread with a tail page, an older page, an update to the older
page, a tail append during paging, a disconnected resume, and an expired-token rebuild. Compare
bytes transferred, time to first usable tail, server memory and connection cost, and client code
that remains specific to synchronization. Include a cached-window hole and a slow reader; a
snapshot checksum or count is useful only if it covers the exact scope and watermark claimed.
Measure bytes and requests for the initial tail with a large collapsed tool output, and the latency
and incremental bytes when it is opened and when it grows.
