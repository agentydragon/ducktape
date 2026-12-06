# Orchestration Actions (v1)

**A stopgap, not the long-term design.** It fills the immediate need for an agent to start and
drive other agents, and it has to work, but its authority model is the one to replace: the Action
Service acts with its own account where each backend should check the caller, and launcher grants
match argument shapes where they should be typed permissions on the Sandbox. The `_v1` in its name
leaves room for that replacement. Why it is built this way: the
[ADR](../../docs/adr_orchestration_v1.md).

An Action group that lets a caller launch Session Sandboxes and drive their Sessions: an MCP client
such as claude.ai through the MCP edge, or an in-cluster agent with `agentplane actions`. Its
Actions are `list_launch_presets`, `launch_sandbox`, `create_session`, `submit_input`,
`interrupt_turn`, `change_model`, `change_reasoning_effort`, `get_session`, `list_sessions`, `read_turns` and `wait_for_turn`.

## The contract

**The Decision is the authority.** Each Action runs after the operator approves the request or an
`action_auto_approve` rule approves it. The executor uses the Action Service's service identity
with EnvironmentService, PolicyService, Session Dispatcher and History. During launch it creates
the worker Identity and grants its requested PolicySets through PolicyService, then creates the
Sandbox through EnvironmentService.

**Launcher grants.** A launch names what its caller may then do to the new Sandbox without asking
again: `send_message` to its Session inboxes, and any of this group's Actions that take the Sandbox.
The executor requests the grants from PolicyService, which persists a PolicySet and a PolicyBinding
named `<sandbox>.launcher` in its database with the Sandbox as owner. An Identity launcher's binding
also carries the `identity-uid` label, pinning its UID. A same-named replacement inherits neither that
grant nor the launch receipt. The binding's subject is `ExecutionRequest.caller`, the authenticated
ServiceAccount or Identity incarnation that submitted the launch. Approving a launch also approves
its requested grants.

After EnvironmentService reports that the exact Sandbox is gone, the Policy Controller removes its
launcher PolicySet and PolicyBinding from the database. Deleting the launcher Identity removes its
owned binding in the same transaction.

**One incarnation.** Every Action on a Sandbox names it by name and UID, and a grant matches only
that UID. Before each command and Session read, the executor rereads the Sandbox through
EnvironmentService and refuses another incarnation. Session creation and commands pass that expected UID to the Dispatcher, which checks
the current Sandbox UID before accepting them. `get_session`, `read_turns` and `wait_for_turn` answer only
for a Session that its Dispatcher record or History summary ties to that UID and neither ties to another;
`list_sessions` finds Sessions by the UID alone, so it still lists them once the Sandbox is deleted.

**Concrete fields.** A launch names its template, PolicySets, inbox tags and bootstrap, never a
preset: what the operator approves is what runs. `list_launch_presets` answers with the reviewed
presets as those fields, rendered into this group's settings from the definition the app's presets
come from, for a caller to copy. Preset application is caller-side and all-or-nothing:

1. Call `list_launch_presets` and select the reviewed preset, such as the SSD ducktape worker.
2. Copy its complete `launch` object into `launch_sandbox`, including every `policy_sets` entry.
3. Copy its complete `create_session` object into `create_session`, including `spec.instructions`
   and `setup_script`.
4. Add task-specific context through a later `submit_input`. An explicit `setup_script` or
   `spec.instructions` replaces the copied preset field; the Action Service does not append the
   preset value. A custom SSD `template` therefore requires copying the reviewed SSD preset, not
   changing only the template on a different launch.

If the worker should report back through the parent Session's inbox, give it
the exact command in the task input, for example
`agentplane notifications send PARENT_SESSION_ID --body 'Result and checks'`.
First verify that the worker can send to the parent's Sandbox. The launcher
grant controls access in the other direction. Keep the result in the worker's
final reply too, so the launcher can recover it with `read_turns`.

The public ducktape presets additionally configure their Thread checkout with the dedicated
`agent-fork` Git remote, `remote.pushDefault`, and `buildbuddy.remote-bazel-remote-name`. A
standalone launch that does not use one of those preset setup scripts must reproduce that
checkout contract from the repository's public coding instructions.

**Retries.** A repeated launch by the same caller with the same arguments adopts its Sandbox and
completes its grants, so a launch whose attempt ended without an outcome can be submitted again;
any other launch of a taken name is refused. `create_session` and each command carry a caller-minted
`session_id` or `command_id`, which the Dispatcher deduplicates.

`create_session` returns the minimal Dispatcher `Session` projection. Its
`SESSION_MATERIALIZATION_ACCEPTED` state means the owner durably admitted the logical Session; it
does not claim that the harness is ready or that History has projected a Thread. Reconcile an
uncertain create by reading the same Session ID; do not replay an uncertain native effect.

`create_session` accepts `HARNESS_CENTRAL_SAMPLER`. The Dispatcher selects its sampler service
from deployment configuration; Actions and launch presets do not accept routing fields. This
tool-facing harness choice and the exact `sandbox` identity compile to the current
shared `SessionPlacement` message in `SessionSpec.placement`: central sampler selects
`central_sampler_v1` with that Sandbox as its
fixed executor environment. This action does not create optional attachments or an
environment-independent central Session.

A launched Sandbox's acting Identity is bound to exactly the PolicySets the launch names.
A launch may not name a launcher grant's PolicySet, which would hand another
Sandbox's launcher grant to the new one.

## Reading and waiting for turns

`read_turns` takes `sandbox` (name and UID), `session_id` and `count` (1–100). It reads
History's `FollowSession` from the requested number of retained `TURN_STARTED` entries back,
filtering confirmed user messages, turn starts/completions and item starts/completions. It returns
`turns` oldest first and an opaque `resume_token` for that Session and Sandbox incarnation.
Each turn includes `turn_id`, confirmed `input` objects (`text` and `command_ids`),
`tool_calls` (`item_id` and `name`),
optional terminal `status`/`error`, and optional `final_assistant_message`: the last completed
assistant-text item. Reasoning and tool output never become that final message. A running turn has
no terminal status. A removed range makes the read fail rather than return an apparently complete
transcript. Each input's `command_ids` comes from History's `origin_command_ids`; an input with no
originating command has an empty array. Replayed confirmations of the same native message within a
turn do not duplicate inputs or command IDs. Distinct messages with equal text remain distinct.
The event fold, `sessionclient.TurnProjection`, is shared with `sessionclient.ReadTurns`; malformed
turn boundaries or completion statuses fail the read.

`get_session` keeps the Dispatcher's `state`, `reason` and timestamps on each of its at most 20
recent dispatches. A separate optional `history` object reports the latest observed History fact:
`outcome: "confirmed"` with `turn_id`, `"applied"` for a model or reasoning-effort change,
`"failed"` with `reason`, or `"no_op"` with `reason`. Admission alone is never a History effect.
An absent `history` field means no fact was observed in this read, including when History has not
reached that dispatch; it does not assert that the command had no effect.

After checking the Sandbox incarnation, `get_session` uses one non-following, kind-filtered
`FollowSession` inside the deployment's read budget. It starts just before the earliest listed
journal admission, capped at the summary's committed cursor to tolerate ingest lag. If any listed
admission is unknown, it starts at zero. Before History knows the Session it returns no History
facts. Read failures, required reconnects and removed ranges fail the Action rather than produce
an apparently complete result. `get_session` shares the `direct_wait_seconds` minus one second
read budget with the turn reads; the caller's earlier deadline also applies.

`wait_for_turn` takes the same Sandbox and Session plus `resume_token` and `wait_seconds`
(positive, at most 30). It follows only turn completions from that cursor. The executor bounds the
whole read, including incarnation checks, to the deployment's `direct_wait_seconds` minus one
second for result publication. After the incarnation checks, the follow is bounded by the requested
wait and the remaining read budget. A deployment with a budget of at most one second refuses turn
reads. The caller's earlier deadline also applies.

The result is `completed: true` with `turn` (`turn_id`, `status`, optional `error`) for the first
completion after the token, or `completed: false` when the wait deadline expires and the caller
has not cancelled or exhausted its own deadline. A History `DeadlineExceeded` before the wait
deadline fails the Action. Both results carry a new `resume_token`. Repeat with it to continue
without missing or repeating completions, then use
`read_turns` for full messages. A completion token stops at that entry even if its History frame
contains later completions. Planned History renewal reconnects internally from the latest progress;
a bare stream EOF or backend failure fails the Action. Tokens encode progress, confer no authority,
and do not bypass the incarnation check.

Both Actions are launcher-grantable. A launcher grant names the Sandbox incarnation; the executor
also ties the Session's Dispatcher record and History summary to that UID before calling `FollowSession`.

## Deployment

An environment offers the group with `ActionsProps.orchestration_v1`
(`cluster/cdk8s/agentplane/environment.py`). Its Action Service then:

- has the group in its settings, with the app's presets, and the `session_dispatcher` and
  `history_service` it calls with its service SVID;
- is a caller and waker of the Session Dispatcher and a reader of the History Service;
- has EnvironmentService launcher and reader grants for brokered creation and inventory reads;
- uses PolicyService's Identity writer RPCs and `PutSandboxLauncherGrant`. The [launcher RPC](../../policy_controller/internal/rpc/launcher.go)
  verifies the live Sandbox UID and the subject's current Identity UID when applicable. PolicyService
  constructs the exact-target inbox rule and Action auto-approval from the requested grant names.
  The Action Service supplies the subject from the authenticated Action request.

Offer new direct tools only after the Action Service and History images implementing them are pinned
in the environment. Staging's `direct_tools` addition is a separate configuration change.
