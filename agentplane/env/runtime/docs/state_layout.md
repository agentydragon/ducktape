# Proposal for durable Codex and Claude state

**Status** — Design only. The [current storage contract](../SPEC.md#durable-state-and-recovery)
continues to apply. This proposal covers Environment-hosted Sessions. Central sampler
storage and the workspace volume have different owners.

## Decision

Keep the journal and Claude home where they are. Give each **new** Codex Session its
own app-server and `CODEX_HOME`. A Session keeps its native home when its Environment
changes. Keep existing Codex conversations on their original shared server and home
until they retire or a supported single-thread transfer can preserve their identities.

Today [one host](../internal/coordinator/session_components.go) multiplexes threads.
[Server startup](../internal/harnesses/codex/server.go) sets one process-wide home.
Changing a path per request cannot isolate the threads. Codex needs the original home
to find a thread and its dependent native state. Runtime has no supported way to
partition the private indexes, rollouts and related files in that home. Copying it
into every Session would expose other conversations and multiply storage use.

Share immutable binaries, provider configuration and model catalogs. Supply credentials
from the current launch at process start. Keep mutable indexes, transcripts, settings,
history, caches and native IDs private to their owning home. A private Codex host
starts on demand, has its own readiness, router, drain and process supervision, and
can stop when idle. Bound concurrent hosts by measured Pod and VM memory and PID
budgets before enabling this mode. Queue demand when full. Never fall back to another
home. Measure cold start, peak memory and reconnect latency with several active
Sessions before choosing rollout limits.

## Owners and paths

All paths below are relative to the mounted `StateDir`. Use the exact HarnessStore
Volume UID when attached. For an Environment-owned claim, the controller pins the
claim UID and Runtime uses the launch Environment UID. A reused name confers no rights.

| Path                                                  | Writer and readers                                                                                                                        | Lifetime                                                                                                             |
| ----------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `session-resources.db`                                | Runtime for an unscoped launch. Contains Session reservations, native IDs, ingress acknowledgements and Environment seals.                | Original Environment, including same-UID replacements. Keep the legacy path.                                         |
| `environments/<environment-uid>/session-resources.db` | One scoped Runtime. A successor inspects the sealed predecessor under its lock.                                                           | Retain on the HarnessStore through handoff, uncertain receipts and outstanding exports.                              |
| `sessions/<id>/journal.sqlite` and SQLite sidecars    | One Session writer. Recovery and export use its original event source.                                                                    | Through suspend, handoff and final retention. Never rotate on placement change.                                      |
| `sessions/<id>/claude/`                               | Claude's `CLAUDE_CONFIG_DIR` and the [continuation reader](../internal/harnesses/claude/history.go).                                      | One Session, including its project paths and native resume ID.                                                       |
| `sessions/<id>/codex/`                                | Proposed private app-server home. Only that Session may start or resume its thread here.                                                  | Same as the Session journal.                                                                                         |
| `codex/`                                              | One compatibility app-server for previously shared threads on this store.                                                                 | Until the last dependent continuation and rollback reference retire. Never delete as part of single-Session cleanup. |
| `execution/`, `commands/` and supervision records     | Runtime and executor lifecycle owners.                                                                                                    | Fence the previous processes before reuse. Exclude from Session transfer and migration.                              |
| `home/` and `workspaces/`                             | VM user home and separately mounted workspace, shared as specified by the [template](config.md#shared-layout). Pod home can be ephemeral. | Follow their own storage policies. Neither locates a continuation. Never traverse them during cleanup.               |

A HarnessStore can contain Sessions from several placements. Only records admitted
for the current Environment can become runnable. An attached store does not grant
access to every Session. Bind each native thread to one Session, harness, execution
Identity UID and event source. Reject duplicate ownership, mismatched IDs and
requests for an unbound thread, including on the compatibility server. Do not expose
a shared thread listing. Keep the [Sandbox security boundary](harness_tool_memory_isolation.md)
explicit. Separate directories prevent accidental reuse but processes with the same
UID and mount can still read one another's files. For mutually untrusted workloads,
use separate Sandboxes and stores. Expose only the selected home to a private harness
and keep the state root out of tool mounts before claiming filesystem isolation.

## One resolver and one writer

Introduce one Runtime path resolver used by startup, reservation, adapter launch,
recovery, handoff inspection and cleanup. Construct it from the trusted launch and
opened root. Derive the lifecycle database from `scope_runtime_state` and a canonical
Environment UUID. For a Session use [ValidateSessionID](../internal/retained/retained.go),
the retained harness and a versioned home selection in its COSI Session record.
Return fixed relative paths, never a caller-provided path or a path derived from a
native thread ID. Use directory-relative opens beneath the root, reject symlinks,
unexpected mounts and aliases, and create private directories with the service owner.
Reject an unknown selection, a missing required file or a conflicting destination.
Only a fresh reservation may initialize an empty home. Never discover Sessions by
scanning directories or guessing which copy is newest.

Add a store-wide lock at a stable path outside the trees being migrated. Take it
before opening any lifecycle database, then take the current Environment lock and,
for handoff, the predecessor lock. Hold through native shutdown, worker joins,
journal closure and final sync. A maintenance process takes the same locks with
admission disabled. A second contender fails closed. Also require exclusive volume
assignment, verified termination of prior containers or systemd scopes and a storage
backend with tested locking and sync semantics. Neither RWO nor an unlocked database
alone fences escaped processes. Older binaries ignore a new lock, so the controller
must exclude them from upgraded stores.

## Resume and handoff

A writable native home can supply executable input through hooks, plugins or
settings. Before starting a harness, verify that the store came from a trusted
source and that all previous writers belong to the destination's trust domain.
Matching Identity UIDs alone cannot establish this. Refuse handoff if provenance
is unknown or an untrusted sibling could have modified the home.

On restart load reservations under lock, resolve paths, open each journal with its
recorded event source, and reconcile committed configuration, receipts, native
evidence and export progress before accepting work. Preserve uncertain outcomes and
interrupted setup. Never repeat a command to find out whether it ran. Resume Claude
by the recorded native ID and original working directory and Codex by the recorded
thread ID. Validate the returned identity. Missing continuation evidence must not
silently create a new conversation. Keep ambiguous item outcomes unknown as in
[retained recovery](retained_state.md).

Suspend closes admission, drains native workers and seals journals. A replacement
of the same Environment must prove a fresh incarnation, retain the same state and
workspace bindings and reopen only after the existing seal and delivery checks.
Do not advance placement generation on an ordinary resume.

For a different Environment use the [existing handoff](../internal/coordinator/session_admission.go).
Check the exact destination, previous Environment, store UID, Session, execution
Identity, harness, native ID, placement generation, event source, incarnation seal
and journal end. Preserve the distinction between acknowledged legacy seals and
local closure with placement export. The former requires History transfer. The
latter preserves pending export and its cursor. Carry the home selection into the
successor record unchanged. Keep predecessor records fenced. A retry of the
[same transfer](../../../controlplane/session_dispatcher/dispatcher/attach.go)
must return the same receipt at generation `g + 1`. Reject redirects, stale generations
and changed bindings. Resolve the workspace separately and refuse continuation if
the required working directory or binding is unavailable. Never migrate during an
unfinished handoff.

## Upgrade and rollback

1. **Readers first.** Ship the resolver and both host modes with existing writes
   unchanged. An absent home selection means the historical layout for that harness.
   Reject unknown versions. Inventory active, suspended and recovery images, including
   retained VM checkpoints. Require a compatible minimum reader for every possible
   new attachment before allowing new writes. Persist the minimum reader version
   against the store UID in the control plane. Enforce it on start, resume, attach
   and checkpoint restore, including during controller rollback. Block a controller
   downgrade that would skip the check and reject checkpoints with older readers.
   Keep a compatible rollback image.
2. **Pin existing records in place.** With the store quiesced and exclusively held,
   verify its bindings, records, journals, seals and native IDs. Record the existing
   Claude or shared Codex selection by a revision-checked COSI update. Preserve all
   other fields and unknown data. A crash leaves an old or explicit equivalent
   selection. Reread it before retrying. No journal, SQLite sidecar or native file
   needs to move. New reservations select the private home in their initial durable
   write before launching a process. A reservation without a committed native ID
   follows ordinary uncertain-start recovery.
3. **Optional conversion of an existing Codex thread.** Block conversion until the
   pinned harness supports exporting and importing just that thread, preserving
   its ID, recovery evidence, compaction and tool context. Never parse private
   Codex databases or reconstruct a thread from History. If the capability is
   unavailable, keep the original binding. A Claude conversion is unnecessary.
4. **Retire old data separately.** Check all scoped and unscoped records, pending
   transfers, export obligations and rollback pins before collecting anything.
   Quarantine orphans for review. Require explicit retention authorization for
   deletion. A closed Session, detached Environment or missing directory alone
   never authorizes it.

For a future conversion use the following protocol under the same exclusive fence.
Check capacity for both copies. Persist a migration intent with a unique operation
ID, expected record revision, store and Session identities, source selection, native
ID, journal end and destination. Use a versioned binary record and sync the file
and parent directory before proceeding. Never include credentials or transcript
contents in progress logs.

| Last durable step                          | Action on restart                                                                                                                                                                                                                                                     |
| ------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Intent only or incomplete private copy     | Source remains authoritative. Discard only an incomplete staging directory proven to belong to this operation, then retry the isolated export.                                                                                                                        |
| Verified copy                              | Validate the exact ID and recovery evidence with the pinned native API, including absence of sibling threads. Sync files and directories, publish by same-filesystem no-replace rename and sync the parent. Revalidate an already published destination before reuse. |
| Destination published, selection uncertain | Reopen COSI and read the selection. Commit the new selection and operation ID together by compare-and-swap only if the source revision and seal still match. A conflicting update stops migration.                                                                    |
| New selection committed                    | Use only the new home. Finish bookkeeping idempotently. An unreadable target blocks admission. Never revert by path existence.                                                                                                                                        |

The COSI selection is the commit point. Before it, rollback retains the source
and abandons the staged copy under lock. Afterwards, disable new conversions and
run the compatible rollback image against the selected home. Once a new writer
could have run, the old copy can be stale. Returning to the original format would
require a separately verified reverse transfer under the same fences. Never restore
a stale journal, downgrade a writer onto an unknown layout or merge two trees.

## Acceptance before enabling writes

Run the following with both pinned harnesses, a scripted model, real History and
Dispatcher, and two Sessions with distinct markers in the same working directory.
Include two concurrent Codex threads in the old shared home. Compare native IDs,
event source, journal prefix, unique cursors and command receipts across every step.

- **Migration faults.** Kill the migrator around each sync, rename and COSI commit,
  including a lost commit reply. Inject disk-full, unreadable state, a conflicting
  destination and a second writer. Crash after publishing the destination but
  before committing its selection. Advance the source revision and verify that
  replay refuses to select the stale copy. Reopen twice. Require one authoritative home,
  the original continuation and no leaked sibling marker. Exercise rollback before
  publication and after a successful new turn. Unsupported export must leave the
  shared home usable.
- **Suspend.** Complete a turn, interrupt another with a pending tool result, seal,
  remove the Pod or halt the VM and resume on the same PVC UIDs with a fresh
  credential and incarnation. Verify the sealed prefix, dormant inventory, exact
  receipt replay, no duplicate tool effect and a successful next turn recalling only
  its own marker. Repeat after each interrupted upgrade step and with no Runtime PVC.
- **Handoff.** Move the HarnessStore to a different Environment and attach only one
  Session. Exercise both export modes and lose a reply after each durable handoff
  step. Verify one generation advance, one continuation, no sibling admission and
  rejection of the old host. Try a different store, Identity, native ID, workspace,
  destination and same-name replacement. Fail without changing either copy.
- **Cleanup.** Expire one Session while its sibling remains resumable. Verify the
  shared legacy home, workspace, predecessor evidence and pending exports survive.
  Check that a path traversal, symlink or unexpected mount blocks cleanup.
