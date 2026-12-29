# Runtime retained state and test evidence

Runtime owns Session journals, recovery checkpoints, native continuation evidence, and History
ingress delivery. The Environment state volume is durable user data and remains at its existing paths.

## Native continuation evidence

[Journal recovery](../journal/recovery.go) reconstructs observed item content from indexed turn boundaries.
The adapters compare it with native continuation evidence and emit `ConversationReconciled`.
The app only folds that neutral report.

- The [Claude reader](../internal/harnesses/claude/history.go) walks the persisted main parent
  chain and correlates split assistant blocks. Like Claude's resume loader, it drops messages with
  unresolved tool calls, then thinking-only messages with no remaining sibling under the same
  message ID. This excludes thinking before an unanswered tool even if it survives on disk.
  Ordinary interrupts use the native terminal item observations, and the same rule for thinking from the
  turn's journaled assistant frames. A completed thinking block is retained only if another block
  of its message was written, and thinking that would otherwise be absent is unknown when a native
  line of the turn could not be parsed. Compacted or missing history and unfinished live tool outcomes
  remain unknown. The reader is tested against Claude Code 2.1.252.
- The [Codex reader](../internal/harnesses/codex/history.go) uses paginated `thread/items/list`
  over the shared app-server connection. For [item reconciliation](../internal/harnesses/codex/history_test.go)
  it fetches only selected recovery turns and the original owning turns of
  items that finish later, follows opaque cursors with limit 100, and shares one snapshot across
  a resume. A turn without observations can still carry a compaction barrier for an earlier item.
  An entirely empty recovery window needs no RPCs. Assistant text, visible reasoning summaries and
  fully observed completed command output are compared by native item ID. Legacy/unsupported
  history, incomplete page sequences, compaction barriers and uncertain tool context stay unknown.
  There is no private Codex file/database reader or synthetic tool-output reconstruction. The
  [protocol characterization](../../../debug/codex_app_server_history_apis.md) records what the pinned
  0.157.0 API exposes and the real Runtime/model tests that support the comparison.

Codex also reads history to [recover a lost input reply](../internal/harnesses/codex/adapter_test.go).
`RecoverInputs` scans the whole thread for pending submissions. It requires a unique matching client
ID and matching content. Identical text alone cannot identify the submission. Incomplete pages or a
compaction barrier prevent confirmation from that scan. Recovery never resubmits the input.

Unreadable, malformed, or unsupported native evidence produces an explicit unknown reconciliation report.
These adapters depend on the pinned native protocols and must be checked with the
[app recovery matrix](../../../app/test_bridge.py) (`//agentplane/app:test_bridge`) when upgrading a
harness. It covers interrupt, graceful shutdown/resume and process-group kill/resume during text
streaming, during tool execution and while streaming after a completed tool.
The mock reads tool results throughout each request, including older user messages.
Both harnesses retain the tested completed results.

## SQLite storage

The connection uses `journal_mode=DELETE` and `synchronous=EXTRA`; publication relies on SQLite's
[durable rollback-journal commits](https://sqlite.org/pragma.html#pragma_synchronous) and storage honoring sync.
A journal mutex owns each complete transaction, including batch publication.
Explicit `BEGIN IMMEDIATE` reserves the writer before reading ids/cursors; no transaction spans
harness or network I/O. One retained connection serves the single Session writer.
Runtime opens the COSI backing database and retains its exclusive lock through Host cleanup and
journal close.
The outer container runtime fences escaped descendants before an abnormal replacement. In VMs
systemd owns each component's distinct scope. Runtime opens its lifecycle store before publishing
COSI scope intent; process starts wait for the scope controller to fence prior owned services.
See <../SPEC.md#durable-state-and-recovery> for storage, startup barriers and containment boundaries.

Use History APIs to inspect live Session events. A read-only SQLite connection with an unfinished
`SELECT` still holds a `SHARED` lock: decoding a full journal while its cursor remains open can block
a DELETE-mode `COMMIT` until the writer fails. SQL diagnostics belong on a consistent offline copy,
not a live Runtime journal. An ordinary file copy of an actively written database and its sidecars
does not establish a consistent snapshot.

On a latched storage failure, find the first `Session journal failed` log entry. Its `phase`
distinguishes writer reservation (`begin`), callback writes (`operation`), batch callback failure
(`batch_callback`), savepoint creation/release, and `commit`. A `SQLITE_BUSY` at `begin` points to a
competing writer; at `commit`, a reader can suffice. `sqlite_code` retains the driver's error code.
`open_path_device`/`open_path_inode` and `failure_path_device`/`failure_path_inode` are pathname stats,
not descriptor or lock-owner evidence; a stat failure is recorded instead. Combine these with
contemporaneous descriptors and SQLite byte-range locks to identify a holder. Repeated `ErrFailed`
messages report the latched failure, not continuing lock contention.

Set the Runtime configuration's optional `log_level` to `debug` before startup to include the
first failure's caller stack in a separate `Session journal failure caller` entry. The default
`info` threshold keeps the failure record without the stack. New configuration fields require an
image that understands them: pin the supporting runner-disk before setting `log_level`, and remove
the field before rolling back to an older parser. Existing configuration needs no change.

The stdout reader commits in groups (`Journal.WithBatch`): the lines one pipe read delivered and the
Events derived from them share a transaction, so a burst of output costs one commit rather than one
per Event. It commits early before writing to the harness, so the record precedes the write, and
before waiting on the session lock.

The adapter's `OnFrame`, called by the reader in frame order, records every Event derived from the
harness's output, and each such Event names its Native sources. A command whose effect a reply
proves (Codex's `turn/start`, Claude's `set_model`) keeps what the reply means under the request's
native id before sending it, and `OnFrame` records the effect when the reply arrives. The requester
still waits for the reply, only to dispatch normal commands one at a time; it gets the reply once
the batch recording it and its translation commits.

Keep `journal.sqlite` and any recovery journal together on the surviving state volume. The checked-in
staging/testing templates mount `/state` from `piraeus-hdd-local` PVCs. Network filesystems
and deleting the only state volume are not supported recovery paths. That node-local `ReadWriteOnce`
mount is the required ownership assumption; RWO alone does not prevent two processes on its node
from opening it. Session metadata and native resume files remain beside the database.

### Bounded session history

The SQLite journal stores a recovery checkpoint in the same transaction as each event.
Starting or resuming native execution reads that checkpoint and validates the last event, without decoding
historical frames. Journal follows, such as a session's ingress push, query exclusive-cursor pages of
128 events on the retained journal connection under its transaction lock, limited to the published
cursor. Reads close their SQL rows before releasing that lock to a native callback. A slow
follow retains one page.
Completed command IDs and debug checkpoint identities are looked up by their indexed
keys rather than retained in process-lifetime sets. Outstanding commands remain in memory.

The native harness's own history and memory usage are separate from the Runtime journal's bounds.

Historical adapter item identities and Claude per-message block counts use connection-local
SQLite temporary tables with `temp_store=FILE` and a 2 MiB temporary page cache. Each adapter
instance has its own scope, preserving reset-on-new-harness behavior. These lookup tables are
scratch state: they disappear when the journal connection closes and are not recovery evidence.
The current Claude message's block map and unconfirmed inputs remain in memory.
