# Thread sync — what is left

One Electric shape per thread, windowed by subset snapshots, is deployed:
<../../docs/thread_view_sync.md>. What any implementation owes the browser, with the IDs cited
below, is <../../docs/thread_sync_requirements.md>. This plan holds the work still open on the
Electric design, and the path to trying a second implementation beside it.

The Electric work goes as far as Electric goes without working against it. Where it cannot do what
following an agent wants, the work stops and the mismatch goes in
<../../docs/thread_sync_electric_limits.md>; those mismatches are what a second implementation
would be for.

## Open on the Electric design

1. **Older pending History commands.** Electric loads the newest 200 pending projection rows.
   They render inside the scrolling transcript. Dispatcher delivery has a bounded workset and
   paginated [Delivery history](../../app/README.md#replica-safe-command-delivery) for receipts.
   An older admitted command whose effect is still pending in History needs a separate view of
   that History state. If this workflow warrants paging, start from the current transcript and
   Dispatcher surfaces. [#7567](https://github.com/agentydragon/ducktape/pull/7567) explored a
   keyset page against the earlier frontend and schema.
2. **Electric's server memory** under history growth, a restart and a stalled reader is still an
   adoption gate (<../../docs/thread_view_sync.md> § Server memory ownership).
   `agentplane/app/test_electric_window_traffic.py` records Electric's cgroup and RSS counters over
   one finite workload; it cannot show a long-running bound. `test_electric_wal_recovery.py`
   covers restart, lost WAL and resnapshot. Memory under sustained growth and a stalled reader
   still needs measurement (probes were sketched on closed spike PR #7490).
3. **Compacting completed bodies (D5).** A body completed with the text that streamed keeps the
   generation it streamed in: one chunk per appending batch and one manifest per revision.
   Electric's behaviour is pinned (`test_electric_chunk_compaction.py`). Rewriting chunk 0 to the
   whole text and deleting the rest in one transaction needs no client change, since the store
   applies only inserts. Every follower of the field still receives the compacted text once, twice
   under `replica=full`; that cost is Electric's (<../../docs/thread_sync_electric_limits.md>).
   Dropping `replica=full` from the chunk shapes halves it, since nothing reads a chunk update's or
   delete's values. **S1** for intermediate references needs the replaced chunks' lengths, which
   `thread_payload_chunk` has no column for; without them a compacted body answers only its final
   reference.
4. **Measure it on staging.**
   - The live log's traffic for a reader scrolled away from an active tail (**E5**).
     `test_electric_window_traffic.py` measures it against a test Electric, without the app proxy
     or browser compression; no staging number is recorded.
   - Shapes against `ELECTRIC_MAX_SHAPES`: one entity shape per thread, plus one per payload field
     in use.

## A second implementation

The [replacement decision](../task_dag.md#thread_sync_without_electric--replace-electric-with-our-own-thread-stream)
depends on which History representation the operator selects. The measurements above inform the
cost of keeping Electric. [Representation timing and standard sync patterns](representation_timing.md)
compares replacing Electric over the fold now with waiting for the journal decision, and outlines
protobuf, client-cache and recovery contracts to prototype. <seams.md> describes how the fold-based
candidates would run beside Electric:

- <option_window_poll.md> — the client long-polls a range of positions and fetches bodies by
  reference. The cheapest to build.
- <option_moving_window.md> — one watch over a range the client moves, paying only the difference.
- <option_app_push.md> — the same delta, pushed over SSE.

<prior_art/README.md> scores other systems against the requirements; Zero is the one to consider if
a new engine becomes acceptable (**O4**).

Before either windowed candidate trusts `since`, a test must pin that every mutation advances an
entity's `revision_cursor`, a body change included, and that a thread's revisions become visible in
commit order.

### Fit

`+` meets it, `~` meets it with work or a caveat, `−` fails it. Cells are judgements from the option
files, not measurements. Rows where every column is `+` are left out.

| Req / desire             | Electric (deployed) | Window poll | Moving window | SSE push |
| ------------------------ | ------------------- | ----------- | ------------- | -------- |
| P6 disconnect resumes    | +                   | +           | +             | ~        |
| D6 bounded browser cache | − (accepted)        | +           | +             | +        |
| E4 scroll loads new      | +                   | −           | +             | +        |
| E5 no re-transfer        | ~                   | −           | +             | +        |
| O1 bounded/shared        | +                   | +           | +             | −        |
| O2 horizontal scale      | ~                   | +           | +             | ~        |
| O4 few moving parts      | ~                   | +           | +             | ~        |
| D1 no overlap re-sent    | +                   | −           | +             | +        |
| D3 incremental           | +                   | +           | +             | ~        |

The window poll's `−` cells are one omission — the client never says what it holds — and adding it
is the moving window. Electric's `−` on D6 is an accepted tradeoff
(<../../docs/thread_view_sync.md#accepted-browser-cache-state-d6>); its `~` on E5 is
<../../docs/thread_sync_electric_limits.md> § What does not.
