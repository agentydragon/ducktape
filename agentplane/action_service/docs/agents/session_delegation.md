# Delegate work to a Session

Have a worker Session ID? Send an authorized inbox follow-up using
[/notifications/messages.md](/notifications/messages.md). To follow the worker, use
[/notifications/subscriptions.md](/notifications/subscriptions.md). To open or control another Session,
read the [launch and control recipe](#launch-and-control-recipe) below; creation, resume, and input
each have their own authorization. For an existing Session's output, use the [History recipe](#history-recipe).
Dispatcher status and retained History have separate coverage; check both before calling a Session missing.

- [Recover your own tool calls after compaction](#recover-your-own-tool-calls-after-compaction)
- [Use delegated Actions](#discover-the-tools-and-an-existing-target)
- [Use MCP](#mcp-call-recipe) or [the CLI](#cli-equivalent)

## Follow worker progress

From a workload Session, subscribe as soon as you create or take over a worker. Use the
worker's Session ID so status changes arrive in your own inbox:

```bash
agentplane rpc sessions CreateSubscription '{
  "sessionId":"YOUR_SESSION_ID",
  "idempotencyKey":"follow-WORKER_SESSION_ID",
  "source":{"session":{"sessionId":"WORKER_SESSION_ID","events":[
    "SESSION_EVENT_NAME_TURN_ENDED","SESSION_EVENT_NAME_CLOSED","SESSION_EVENT_NAME_FAILED"
  ]}}
}'
agentplane rpc sessions GetSubscription '{"sessionId":"YOUR_SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"}'
```

Keep the returned subscription ID and confirm acceptance and the initial snapshot. Work on
other tasks while you wait. On a notice, follow `/notifications/inbox_handling.md`. A lost
stream makes activity unknown. Even an observed idle worker may have failed, and short
turns can pass between snapshots. Verify the task result from the worker's reply, History
or the requested artifact.

Manage the subscriptions you create. List them with `agentplane rpc sessions ListSubscriptions '{"sessionId":"YOUR_SESSION_ID"}'` and
run `agentplane rpc sessions CancelSubscription '{"sessionId":"YOUR_SESSION_ID","subscriptionId":"SUBSCRIPTION_ID"}'` when you no longer need updates, such as when
you stop managing a worker or a peer handoff ends. See `/notifications/subscriptions.md` for access,
renewal and recovery. If you
have no receiving Session or cannot subscribe, use the bounded History wait below.

## Already have a worker Session?

From a workload shell, prefer the inbox for follow-up tasks, corrections and results
when you have permission to send. Save the request with your own fresh key before sending; recover with the same request and key. For example:

```bash
agentplane rpc sessions AppendMailboxMessage '{"sessionId":"WORKER_SESSION_ID","message":{"body":"Please check the latest change and reply with the test result.","idempotencyKey":"FRESH_MESSAGE_KEY","fromSession":"YOUR_SESSION_ID"}}'
```

This uses inbox authorization directly. It needs no Action approval, even when
`sessions/SubmitInput` requires operator review. An idle worker can start a turn on
the notice. If the worker's Environment is suspended, it may need to resume first. Give
the worker your Session ID for replies and verify the result. See `/notifications/messages.md`.

Use the Dispatcher workflow below when you need an explicit input command and
its dispatch receipt. Inbox access alone does not grant Session control.

## Launch and control recipe

You can use an authorized workload shell or an external MCP connection. The MCP caller does not
need a local Environment or parent Session. Running work in an Environment requires an eligible
target. Use an existing one or follow the creation recipe below. Authorization stays with the
authenticated caller and the owning backends; a target or parent relationship grants nothing.
Explicit resume is available only when the receiving backend allows the authenticated effective
caller under the target's current policy; it grants no authority to another caller or a new
Environment. Automatic wake-on-send remains a separate backend policy.

## Launch a chat-only Sampler Session

Use a chat-only Session for work that does not need a fixed executor. You can skip Environment
discovery and readiness checks. For a native harness or a Sampler Session that needs a fixed
executor, working directory, or setup script, follow the Environment-backed recipe below.

Choose a fresh UUID for `sessionId` and keep it for follow-up. Use the execution Identity's UID
(even when creating as yourself) and a configured central model for that Identity. The caller
needs Session `create` on that Identity. Run the RPC with those values substituted:

```bash
agentplane rpc sessions CreateSession '{
  "sessionId": "<fresh Session UUID>",
  "identityUid": "<execution Identity UID>",
  "spec": {
    "placement": { "centralSamplerV1": {} },
    "model": "<configured central model>"
  }
}'
```

Keep `centralSamplerV1` empty and omit both `cwd` and `setupScript`.
Creation does not start a turn. Send the task separately with `agentplane rpc sessions SubmitInput`,
using the same Session ID and a fresh command UUID, as in the [CLI recipe](#cli-equivalent).

## Need a new Environment?

Call `environments/CreateEnvironment` directly if your create grant covers the requested Pod Environment. Otherwise request named approval. Supply:

- `acting_identity_uid`: the existing workload Identity the new Environment will run as. Ask the
  operator for a workload Identity if you do not have one.
- `spec`: `workspace.volume_uid` and `harness_store_uid`, plus `kubernetes_pod.resources` with
  `requests` and `limits` such as `{"cpu": "2", "memory": "8Gi"}`. Create both Volumes with
  `environments/CreateVolume`, layout `VOLUME_LAYOUT_DIRECTORY_TREE` and `identity_uid` set to the
  `acting_identity_uid`: a Volume attaches only to an Environment of its Identity. Choose the pool with
  `environments__ListStoragePools`.

If you request a named operator's approval, set `run_as_identity_uid` in the Action envelope to
that operator's Identity UID. The operator's grants authorize the creation. Keep the workload UID
in the `acting_identity_uid` argument: an Identity with a login cannot run an Environment. See
[choosing an execution profile](/actions/action_lifecycle.md#submit-once) for the operator lookup.

For a VM, use `"kubernetes_vm": {}` instead of `kubernetes_pod`, and create the workspace Volume with layout
`VOLUME_LAYOUT_BLOCK_FILESYSTEM`. A VM's size is fixed.

Creation grants nothing. To open a Session there, use `sessions/CreateSession` with that Identity UID. As
yourself, you need `create` on the Identity and `bind_session` on the Environment. Without those
grants, ask for a grant or request named approval as an Identity with the Sessions admin grant. The
receiver still checks the target placement and its Identity binding.

## Change an Environment's Identity or a storage pool

`environments/SetEnvironmentIdentity` and the storage pool writes `environments/CreateStoragePool`,
`UpdateStoragePool` and `DeleteStoragePool` require an approved Action running as an Identity with the
Environments admin grant. A pool the deployment declares through the Agentplane Crossplane provider
returns to its declaration after an update and comes back after a delete. To change one, ask the operator.

## Discover the tools and an existing target

For MCP, call `tools/list` on the current connection and use the offered tools' current input
schemas. Direct names use `<group>__<action>`, such as `environments__ListEnvironments`; the server only lists
direct tools allowed by the current policy. If using generic Action tools, discover identifiers with
`list_actions`, then request `input_schema` from `get_action` using
`include_fields:["input_schema"]`. Submit with `request_action` using that schema, and keep its
Action idempotency key separate from the Session and command UUIDs. If it returns a pending request
or you requested a receipt, follow that same request with `get_action_result`. Do not guess tool names
or fields.

Use `get_action` to check the Action's `allowed_profiles` in this deployment. Omit the profile
for an unprofiled Action. Call reflected RPCs directly as yourself using Code Mode, MCP Edge or
`agentplane rpc`. For their Actions, select an offered profile explicitly. Inspect the options
with `get_execution_profile`, then pass the chosen ID as `request.execution_profile_id` to
`request_action` (CLI: `agentplane rpc actions SubmitActionRequest @submit.json` with the selected `executionProfileId`). For named approval, use a tool whose live schema accepts the named UID, or the
[Action submission RPC](/actions/action_lifecycle.md#submit-once). Under the caller profile
without a named operator, History checks your Identity even after the Action is approved. Check the
corresponding rule with MCP `actions__GetActionPolicy` or `agentplane rpc actions GetActionPolicy '{}'`.

An MCP tool backed by an Action, such as `history_wait__wait_for_turn`, names its pinned profile in
its description. To select another allowed profile, use generic `request_action` with the profile ID.

For shell clients, run `agentplane rpc environments ListEnvironments '{"limit":50}'` or discover an Environment by name with
`agentplane rpc environments GetEnvironmentByName '{"name":"NAME"}'`. Refresh the selected Environment with
`agentplane rpc environments GetEnvironment '{"environmentUid":"UID"}'`. Inspect the Action with
`agentplane rpc actions GetAction '{"groupKey":"environments","actionKey":"ListEnvironments"}'`. Use
`agentplane rpc sessions` for direct Dispatcher commands when its credentials are configured. Read Sessions with `agentplane rpc sessions` and `agentplane rpc history`, as described below.

Start with `environments__ListEnvironments` (or `agentplane rpc environments ListEnvironments '{"limit":50}'`). Its MCP input is:

```json
{ "limit": 20 }
```

Under caller Identity authority, Environment discovery lists only current, non-deleting Environments
bound to your exact Identity or covered by an Environment `read` grant. Follow each returned continuation with the same caller and profile.
An empty final page means you have exhausted that view. A known Environment may belong to another
Identity. Use the descriptor's `identity_uid` for the acting Identity.
To resolve a known name, call `environments__GetEnvironmentByName` once and keep the returned `uid`.

For `environments__ListEnvironments`, pass the response's `next_page_token` as `page_token` on the next call.
At cutover from the previous input schema, resubmit in-flight reads with the same opaque cursor value
under `page_token`.

Use `sessions__ListSessions` (Action `sessions/ListSessions`) to find Dispatcher records,
including waiting and failed Sessions. Pass `next_page_token` back as `page_token` under the same
authority. For a known Session UUID, go straight to the exact read. To find retained Sessions by the
Environment they ran in, including a deleted one, use `history__FindSessions` with its UID; read several known
Sessions' summaries at once with `history__BatchGetSessionSummaries`.

History independently filters retained turns by the recorded Identity. An exact lookup can return `NOT_FOUND` for an
absent or inaccessible target. Each service answers its own Actions, so a
Dispatcher record and retained History can have different coverage: ask the Dispatcher with
`sessions__GetSession` and History with `history__GetSessionSummary`. Report which service and
Identity you queried before concluding that a Session, Environment or turn is missing.

If the target falls outside your History view, ask for a scoped read as an Identity with the History
admin grant. For example, request `history/ListSessionTurns` with the exact `session_id` and a
`limit`, select an offered named caller profile, and set `run_as_identity_uid` in the Action envelope.
Explain the purpose of the lookup in its title or description. Follow the returned request ID;
a pending receipt contains no turns. Request `history/ReadSessionEvents` under the same authority
for the turns you need. See the [Action lifecycle guide](/actions/action_lifecycle.md#submit-once).

Pass a returned `uid` as `environment_uid` to refresh it with `environments__GetEnvironment`
or run `agentplane rpc environments GetEnvironment '{"environmentUid":"UID"}'`.
Keep the UID. A replacement with the same name has a different UID and is a different target.
The Action returns the descriptor under `environment`. The CLI also returns it under `environment`.
Look under `configuration` for workspace and runtime choices, `observed_state` for readiness,
and `actions` for resume eligibility and the token.
Check the returned Identity, readiness, workspace, and
`configurations`. Proceed only with a configured workspace root and an offered native harness/model
or an operator-supplied central model; choose a
listed reasoning effort when supplied. Use an absolute working directory under that root, with a
separate directory per Session; a missing directory is created, but repository preparation is
explicit (`setup_script` or your own commands), never a copy of the parent's checkout. Separate
directories in a shared target do not isolate Sessions. **Gotcha:** native Runtime rejects a `cwd`
outside or equal to the workspace root, but the central sampler does not apply that restriction, so
stay under the root yourself. If workspace or runtime choices are absent or unavailable, ask the
operator for a suitable target and settings. Environment discovery lists native runtime choices; to
use `HARNESS_CENTRAL_SAMPLER`, ask the operator for a configured central model name. Do not substitute
guessed runtime settings or another target's UID.

If the exact environment is suspended or otherwise not Ready, inspect `resume_eligibility`. Continue
only when its `state` is `RESUME_ELIGIBILITY_STATE_AVAILABLE`; copy its fresh `resume_token` and
call `environments__ResumeEnvironment` with the same `environment_uid` or run
`agentplane environments resume UID --resume-token TOKEN`. The service rechecks the effective caller's
current policy and the complete target. `RESUME_OUTCOME_REQUESTED` means the desired running state
was accepted, not that the Environment is ready. Use `environment_wait__wait_for_ready` with the same
`environment_uid` and a positive `wait_seconds`, or run `agentplane environments wait UID --timeout SECONDS`.
Continue only when the tool returns `outcome: ready` or the CLI wait succeeds. The wait observes
readiness as the caller and does not resume the Environment. `environments__GetEnvironment` still
returns the current snapshot immediately if you only need a check.

With an Environment suspend grant, request a stop with `environments__SuspendEnvironment`.
Check the operating mode with `environments__GetEnvironment` to confirm it has stopped. Sessions
running in it stop with it, including yours if you run there. With an Environment configure grant,
change whether a message resumes it with `environments__SetEnvironmentWakeOnSend` or when it suspends itself with
`environments__SetEnvironmentIdleSuspend`.

## MCP call recipe

Replace every `<...>` placeholder with a returned value. Use the selected Environment's `uid`
in the Session placement and its `identity_uid` in the Session request. Take `configurations` and
`workspace.root` from `environments__GetEnvironment`.
Placeholders are not literal inputs. The UUIDs below are explicit caller-minted examples; mint unique
IDs for each real Session and input. Omit `reasoning_effort` if the selected configuration offers none.

Refresh the exact target from discovery with `environments__GetEnvironment`:

```json
{
  "environment_uid": "<uid from discovery>"
}
```

When that descriptor reports `resume_eligibility.state` as
`RESUME_ELIGIBILITY_STATE_AVAILABLE`, copy its current `resume_token` and
request resume on the same exact target. For a named Action resume, obtain the target eligibility and token under the same Identity that
will run the Action:

```json
{
  "environment_uid": "<uid from discovery>",
  "resume_token": "<resume_token from the fresh environments__GetEnvironment>"
}
```

Use that input with `environments__ResumeEnvironment`. `RESUME_OUTCOME_REQUESTED` means the backend accepted
the desired running-state update; it does not prove readiness or prior command delivery. Call
`environment_wait__wait_for_ready` before creating a Session or submitting input:

```json
{
  "environment_uid": "<uid from discovery>",
  "wait_seconds": 10
}
```

Choose `wait_seconds` for the current task; the Action caps it at the configured request budget.
Continue only on `ready`. `not_ready` means the wait ended before readiness, `target_gone` means the
UID is missing or no longer visible, and `source_error` reports a watch failure. Refresh the descriptor
after an uncertain resume reply and use only its fresh token for another explicit request. Never replay
an earlier input or execution request.

Always supply `identity_uid` to `sessions__CreateSession`, including your own UID when creating as
yourself. Caller authority requires an explicit Session `create` grant even for self. Native
placement also needs an Environment `bind_session` grant. Discovery grants neither. To submit
work to another Identity's Session you also need `control`.

For Central Sampler, set `"placement":{"central_sampler_v1":{}}` and use a configured central
model name supplied by the operator. Omit `cwd` and `setup_script`. You don't need to select or
resume an Environment to create a Sampler Session; use explicitly targeted process tools if it
later needs one.

For native placement, use `harness` and `model` from one returned `configurations` entry, and
put a unique directory below the returned `workspace.root` in `cwd`:

```json
{
  "identity_uid": "<identity UID>",
  "session_id": "11111111-1111-4111-8111-111111111111",
  "spec": {
    "placement": {
      "environment_hosted": {
        "environment_uid": "<environment UID>",
        "harness": "<configurations[0].harness>"
      }
    },
    "model": "<configurations[0].model>",
    "cwd": "<workspace.root>/<unique-session-directory>",
    "reasoning_effort": "<configurations[0].reasoning_efforts[0]>"
  }
}
```

`sessions__CreateSession` returns `{session: Session}`, the minimal Dispatcher projection. Its materialization status reports owner progress; `MATERIALIZATION_ACCEPTED` means durable owner admission, not harness readiness or a completed model turn.
`spec.instructions` can add standing context without replacing the harness/provider prompt or
configured platform guidance; it does not start a model turn. An optional `setup_script` may run during owner materialization but is not model input.

Call `sessions__SubmitInput` to start the task explicitly with a separate input:

```json
{
  "session_id": "11111111-1111-4111-8111-111111111111",
  "command_id": "22222222-2222-4222-8222-222222222222",
  "text": "<your task>"
}
```

Use Session notifications to wake up, then confirm the specific input in History. Check once
immediately too: short turns can finish between activity snapshots. Pass the command UUID
from `SubmitInput` to `history__ReadSessionEvents`:

```json
{
  "session_id": "11111111-1111-4111-8111-111111111111",
  "commands": { "command_ids": ["22222222-2222-4222-8222-222222222222"] },
  "limit": 100
}
```

Find `harness_user_message_confirmed` with that UUID in `origin_command_ids`. Match its
`turn_id` to the turn list below and check the status and answer. A confirmation alone
doesn't prove completion. A command can also fail or settle without starting a turn.
A queued command can have no History entries yet; check delivery with `sessions__GetDispatch`:

```json
{ "command_id": "22222222-2222-4222-8222-222222222222" }
```

Without a notification subscription, `history_wait__wait_for_turn` can bound the wait
for **any** completion. Pass `session_id`, `after_cursor` from the pre-submit History read
and `wait_seconds` greater than zero and at most 30. On timeout, continue from
`resume_after_cursor`. Confirm the command as above even when the wait succeeds: a
different turn can finish first.

## History recipe

The Dispatcher Session record and the History summary are two reads of the same Session UUID:

```json
{ "session_id": "11111111-1111-4111-8111-111111111111" }
```

Pass that input to `sessions__GetSession` and to `history__GetSessionSummary`. List retained
turns, newest first, with `history__ListSessionTurns`; pass the oldest listed `turn_id` as
`before_turn_id` to list further back:

```json
{ "session_id": "11111111-1111-4111-8111-111111111111", "limit": 20 }
```

Each turn has its `turn_id`, `first_cursor`, `completed_cursor` (absent while it runs), `status`,
and retained entry `counts` by kind. Read chosen turns with `history__ReadSessionEvents`, cutting
tool output short:

```json
{
  "session_id": "11111111-1111-4111-8111-111111111111",
  "turns": { "turn_ids": ["<turn_id>"] },
  "limit": 200,
  "kinds": [
    "EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED",
    "EVENT_KIND_TURN_STARTED",
    "EVENT_KIND_ITEM_STARTED",
    "EVENT_KIND_TOOL_ARGUMENTS",
    "EVENT_KIND_ITEM_COMPLETED",
    "EVENT_KIND_TURN_COMPLETED"
  ],
  "view": { "bodies": [{ "field": "BODY_FIELD_TOOL_OUTPUT", "max_bytes": 2048, "prefix_bytes": 512 }] }
}
```

Entries come in cursor order. `harness_user_message_confirmed` carries each input the harness
received, with the command IDs it came from. Each `item_started` names its item's `kind`; the
`item_completed` text of the turn's last `ITEM_KIND_ASSISTANT_TEXT` item is its final assistant
message. For `cuts`, [read the missing bytes](#recover-your-own-tool-calls-after-compaction)
or reread a small item with `"items": {"item_ids": ["<item_id>"]}` and no `view`.
A page holding `limit` entries may stop inside
the turn: continue with its last entry's cursor as `after_cursor`, keeping `kinds`, and stop at the
turn's `completed_cursor`. `removed` lists ranges History no longer retains; report any missing
coverage.

When the rendered Session looks wrong, such as an item that is missing, duplicated or out of order,
debug from History's raw records. `history__ReadSessionObservations` pages committed entries as
cursor and kind only. `history__ReadEntityEvidence` lists the observations one view entity was folded
from, under the summary's `projection_epoch`; `history__ReadNativeFrames` reads the native harness
frames behind one of them. Report what you found to the operator; these reads change nothing.

For another instruction, submit a new command UUID and wait from the cursor you already read.
Inputs can share a turn, so correlate delivery by command ID. Preserve coverage, gaps, and errors
when interpreting partial reads.

## CLI equivalent

From a shell, call the same RPCs as yourself with `agentplane rpc`.
`agentplane rpc SERVICE METHOD` prints a method's request fields:

```sh
agentplane rpc sessions CreateSession @create-session.json
```

Put the substituted `CreateSession` input from the [chat-only](#launch-a-chat-only-sampler-session)
or [Environment-backed](#mcp-call-recipe) recipe in `create-session.json` first. Then call
`sessions SubmitInput`, `sessions GetDispatch`, `sessions GetSession`, `history GetSessionSummary`,
`history ListSessionTurns` and `history ReadSessionEvents` the same way, with their recipe inputs.
Retain the Session and command IDs. Use `agentplane rpc sessions` to list unary Dispatcher methods.

## Recover your own tool calls after compaction

Use the Session ID in your instructions. When calling History directly as yourself, reads
Sessions retained under your Identity's exact name and UID. A Session ID alone grants no access.
You can read the current turn while it is running.

1. If you know the item ID, call `history__ReadSessionEvents` with `session_id`,
   `"items": {"item_ids": ["<item_id>"]}` and a `limit`. Otherwise, find the turn with
   `history__ListSessionTurns` and use the [History recipe](#history-recipe).
2. Match `tool_arguments` and `item_completed` by item ID. The completed tool's `tool.output`
   holds the retained result. Check `cuts` before relying on it.
3. To read the end of a cut result, copy the cut's `cursor` and `field` into
   `history__ReadEventBodies`. For example:

   ```json
   {
     "session_id": "<your Session ID>",
     "reads": [{ "cursor": "123", "field": "BODY_FIELD_TOOL_OUTPUT", "last_bytes": 4096 }],
     "max_bytes": 4096
   }
   ```

Omit `last_bytes` to start at the beginning. For the next chunk, set `offset` to the returned
offset plus the UTF-8 byte length of `text`, as a decimal string. Stop at `full_bytes`.
If access fails or History no longer retains the evidence, say what's missing.

## Stop or reconcile safely

- `sessions__CancelDispatch` takes only `command_id`. It requires control of the command’s Session
  and can cancel any queued command before forwarding may have started. If the result is uncertain,
  check `sessions__GetDispatch` with the same ID.
- `sessions__InterruptTurn` queues an interrupt for the exact active `turn_id` you observed. It
  also needs a caller-minted command UUID. The Dispatch reports delivery;
  interruption is not rollback of effects.
- If creation's reply is uncertain, read `sessions__GetSession` and `history__GetSessionSummary`
  with the same Session UUID. If input's reply is uncertain, read `sessions__GetDispatch` with the
  same command UUID to learn whether delivery started, then
  `history__ReadSessionEvents` with `"commands": {"command_ids": ["<command_id>"]}` for the
  input's admission and the entries settling it. Continue read-only reconciliation and inspect any
  observed effects; never send the uncertain work again under a new ID. A refused read, an elapsed
  wait, or a failed page read leaves the outcome unresolved.
- To reconcile several commands of one Session, page its receipts newest first with
  `sessions__ListSessionDispatches`, then read exact receipts with `sessions__BatchGetDispatches`.
  A `not_found` result does not show that a command was never accepted.
- `sessions__CloseSession` takes `session_id`. Close a worker Session once you are done with it: it
  stops taking input, holds queued commands, cancels its subscriptions and interrupts a running turn.
- `sessions__ReopenSession` takes `session_id` and reopens a closed Session you run as or control:
  its held commands resume in order. Subscriptions cancelled on close stay cancelled; create them
  again. An archived Session stays closed.

## Read the outcome at the right level

An Action receipt describes the Action request's decision and execution lifecycle. A succeeded Action
means its executor returned; its `execution.result` is one service's reply: the Dispatcher's
receipt and Session record, or History's summary, turns, and completion. A Dispatch result may only
establish that input was stored or queued. A completed turn status and a final assistant message are
evidence of a completed model turn, not independent proof that the task was correct or complete. Inspect the retained turn, its status/error, and the actual requested
artifacts before reporting success.

Direct MCP tools normally return the Action's structured result after their bounded wait. If the
structured response instead contains an Action `request_id` and `state`, that is a lifecycle receipt,
not the Session result; continue with `get_action_result` for that same request. Generic Action calls
and CLI workflows likewise need their Action result read after the receipt. For Action lifecycle
details, read `/actions/action_lifecycle.md`; for lost responses and unknown outcomes, read
`/actions/recovery.md`.
