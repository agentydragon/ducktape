# Native harness interfaces at the Environment Runtime

**Open, unscheduled.** [Decision](task_dag.md#native_harness_interfaces_design--expose-native-harness-interfaces-past-the-runtime)
for the next feature beyond the shared [command set](../proto/command.proto).
One web UI needs a common command layer. Where should it translate Claude
and Codex input and output? The operator asked for two alternatives
(2026-11-14 and 2026-11-16), with (b) the default and no migration planned.

- **(a)** Forward the native protocol from the Runtime. Move the driver to
  Dispatcher and content translation to readers.
- **(b)** Keep translation beside each process. Add typed operations for
  capabilities specific to one harness.

Coordinate with [Journal representation](task_dag.md#journal_representation_design--history-as-stored-journals)
on what History retains. Keep the [managed Thread](../docs/adr_journal_and_thread.md)
independent of harness logs.

## Today

### Commands

[Dispatcher](../controlplane/session_dispatcher/dispatcher/central_delivery.go)
routes input, interrupt, model and reasoning effort through
[HarnessHost](../harness_host/harness_host.proto). The central sampler
implements them directly. Manual `Compact` is a separate
[sampler admin operation](../sampler/api/sampler_admin.proto).

### Output

The Runtime journals [native frames and derived Events](../env/runtime/docs/session_protocol.md#events).
Moving translation must preserve the evidence tying each outcome to its
command. In particular, a Codex `turn/start` reply can confirm settings
while the input is still queued. Wait for the matching `userMessage` item,
including on [recovery](../env/runtime/SPEC.md#durable-state-and-recovery).

### What the Runtime decides beside the process

Preserve [ordering and recovery](../env/runtime/docs/session_protocol.md#commands-and-effects)
under both alternatives.

- Fence Claude interrupts to the active turn. Claude acts on whichever turn
  is current. Account for coalesced inputs and tool-result continuations.
- Match [native requests](../env/runtime/journal/native_requests.go) to
  commands. Hold dependent dispatch until settlement allows it. After
  process loss reconcile continuation files without replaying uncertain effects.
- Route one shared Codex app-server by [thread and request](../env/runtime/internal/harnesses/codex/router.go).
  Keep root and [child evidence](../env/runtime/docs/session_protocol.md#harness-originated-messages) distinct.
- Answer [Claude tool permissions](../env/runtime/internal/harnesses/claude/adapter.go)
  and refuse unsupported requests, including [Codex server requests](../env/runtime/internal/harnesses/codex/adapter.go).
  Keep busy Sessions out of [autosuspend](../env/runtime/session/status.go).

### Who reads the neutral forms

- **Control.** Preserve host status, admission receipts, [mailbox notices](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
  and [turn completion](../action_service/history/wait_for_turn.go). Dispatcher
  [observes activity](../controlplane/session_dispatcher/dispatcher/SPEC.md#harnesshost-activity-observation)
  without driving the native protocol.
- **Content.** Check [History Actions](../action_service/history/executor.go),
  [Thread fold](../history_service/internal/sessionfold/fold.go) and [summaries](../history_service/internal/projection/summary.go).
  [Delta settlement](../history_service/internal/storage/settlement.go) and
  [shell rendering](../frontend/sessions/history/shell_calls.ts) already depend
  on harness details. [Codex image views](task_freezer.md#codex_image_view_item--project-workspace-image-view-lifecycle)
  lack a generic success signal.
- **Storage.** Compare native, semantic and projected copies using the
  [measured tool output](../debug/storage/2026_11_13_growth.md#measured-targets).
  Repeated content alone cannot predict physical savings.

<a id="the-earlier-generic-interface-is-the-current-one"></a>

[Share only behavior proved on both harnesses](../docs/common_protocol.md#harness-differences-remain-evidence). Keep [A2A](../docs/a2a.md)
outside the harness boundary. Revisit [input queues](task_freezer.md#input_delivery--remaining-native-queue-and-recovery-evidence),
[manual compaction](task_freezer.md#harness_manual_compaction--user-triggered-compaction-from-the-frontend),
[interactive controls](task_freezer.md#harness_interactive_controls--durable-park-answer-recovery)
or [child Sessions](task_freezer.md#native_subagent_threads--as-linked-agentplane-threads)
when a caller needs them.

## (a) The Runtime forwards the native protocol

Keep supervision, native frame journaling, History delivery and shared
Codex routing local. Move handshakes, command framing, lifecycle decisions
and Event derivation out of the Runtime.

### Where the shared commands layer would sit

Dispatcher holds the [Session delivery lease](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-delivery-lease)
and routes both native and central commands. Neither Environments nor the
[Runtime Gateway](../runtime_gateway/SPEC.md) serializes Session commands.
Putting a driver in every caller would duplicate translation and leave
fencing and settlement without a single writer.

### What moves to `session_dispatcher`

- Drive handshakes including `initialize`, `thread/start` and `thread/resume`. Read live
  output from Runtime or History. Retain turn state and native request
  correlations in PostgreSQL. Reconcile with the Runtime journal on restart.
- Allowlist requests and fields. Claude's `apply_flag_settings` can carry
  a whole settings object. Answer `can_use_tool` during the turn.
- Maintain a busy hold while work runs. Define how to prevent suspension
  if the hold expires during an outage.

### For and against (a)

Adapter fixes could ship in a Deployment without restarting Sandboxes.
The price is a live dependency on output and on Dispatcher during turns.
Show how to prevent a delayed Claude interrupt hitting the next turn and
how permissions and settlement survive [control-plane rolls](../docs/principles.md#components-roll-and-fail-independently).

## (b) The Runtime translates everything (today)

Keep the adapters and central sampler as the common command boundary.
Add harness-specific commands typed by kind. Dispatcher can reject a kind
mismatch from the Session record. Review content retention independently.

**Held separately.** A proposed `CommandSettled` would carry command ID,
outcome (`EFFECTED`, `FAILED` or `NOOP`), reason and turn ID at the existing
terminal journal write. Keep `HarnessUserMessageConfirmed` as evidence.
Check History, notices, `session_client` and remaining `orchestration_v1`
consumers. Upgrade readers before sampler and Runtime writers. Continue reading earlier
[terminal events](../env/runtime/docs/session_protocol.md#commands-and-effects)
throughout mixed-image operation.

## A feature that leaks further: Agentplane-hosted tools

The operator's example is direct model access to Agentplane tools. Compare
a harness connecting to MCP itself with [driver-hosted tools](../env/native/docs/driver_tools.md#what-this-means-for-the-runner-protocol).
Claude sends `mcp_message` and supports a per-server timeout. Codex fixes
`dynamicTools` at thread start and sends `item/tool/call` with no deadline.
Share only the proven call round trip. Review naming, errors and registry
changes separately. An unanswered Codex request can stall a turn through a
Dispatcher outage under (a). Under (b) the Runtime can enforce a local deadline.

## Which harnesses run in a Sandbox

Prioritize Claude's in-Sandbox adapter (operator, 2026-11-16 06:58 UTC).
The operator expects to use the Claude CLI for subscription quotas and can
use the central sampler for OpenAI models. Preserve existing native Codex use.

## Recommendation

Keep (b) unless a new capability justifies moving the live driver. Adapter
updates require a new Runtime image, but turn fencing, recovery and tool
answers stay beside the process through Dispatcher outages.
