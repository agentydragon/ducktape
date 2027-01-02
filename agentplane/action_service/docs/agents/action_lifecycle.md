# Submit an Action and establish its result

Use `agentplane rpc actions` for unary Action calls and `agentplane actions wait` to follow the server stream.
For MCP clients, use `actions__ListActionGroups` to discover Actions and
`actions__GetAction({"group_key":"GROUP","action_key":"ACTION"})` to read one live argument schema.

For reflected RPCs that offer direct invocation, omit both `execution_profile_id` and
`run_as_identity_uid` to call as your Identity in Code Mode:

- `tools.actions__GetActionPolicy({arguments: {}})` reads your current policy. Check `synced` and the exact rule as below.
- `tools.actions__QueryActionRequests({arguments: {idempotency_key: key}})` finds your receipt if you lost its ID.
- `tools.actions__ListActionRequestEvents({arguments: {request_id: id, limit: 20}})` reads your request's progress.
  After recording a page, pass its last `sequence` as `after_sequence` (a decimal string).

MCP offers the same `actions__GetActionPolicy` and `actions__ListActionRequestEvents` tools.
Pass the RPC arguments directly in MCP. `identity_uid` in the policy RPC
selects whose policy to inspect. An Actions admin Action can query other Identities' Action requests
and events. Only the submitting Identity can cancel its request.

## Discover and check access

1. Find the Action by group and name without printing every input schema:

   ```bash
   agentplane rpc actions ListActionGroups '{"fieldMask":"actions"}' | jq -c '.actionGroups[]? | {key, actions: [.actions[]?.name]}'
   ```

   Fetch the selected Action's schema, validation status, and accepted execution profile IDs with
   `agentplane rpc actions GetAction '{"groupKey":"GROUP","actionKey":"ACTION"}'`. Do not guess arguments.
   `agentplane rpc actions ListExecutionProfiles '{}'` lists profiles; inspect the authority and
   authorization basis of one with `agentplane rpc actions GetExecutionProfile '{"profileId":"ID"}'`.

2. Inspect `agentplane rpc actions GetActionPolicy '{}'`: if `synced` is true, match the exact Action group/name and
   intended arguments against `auto_approve_if`. Check argument-schema constraints,
   owner/repository constraints, and any server-side repository visibility requirement.
3. A rule matches the exact profile ID; an omitted selector matches only unprofiled requests.
   A matching rule can auto-approve an ordinary request. A named request always needs someone
   signed in with the named Identity's login to approve. No match, or `synced: false`, requires
   operator approval. The submitted decision is authoritative. Do not submit just to discover
   whether a request prompts the operator.
4. Prefer a narrow route using your own Kubernetes permissions, allowed egress credentials, or
   confirmed auto-approval before asking for manual approval. If manual approval is necessary,
   explain why existing access cannot perform the operation and keep the request narrowly scoped.

For reads, check the scope in the Action description too. Action discovery tells you which operations
exist; the backend decides which resources the acting Identity or service can see. For a broader read
required by the task, request approval as an Identity whose grants cover the lookup and name the exact target.

## Approval profiles

An execution profile selects the authority the executor uses and how the request can be authorized.
Use `agentplane rpc actions GetExecutionProfile '{"profileId":"ID"}'` to read a live profile's ID,
mode, description, and whether it permits named approval. A `caller_identity` profile delegates the
effective caller's Agentplane Identity. Old receipts can show the retired `action_service` mode,
which used the Action Service's own Identity. The mode alone does not decide approval.
If profile details are missing from the catalog, fetch them before relying on the profile.

In Code Mode, a profiled Action or reflected RPC takes an object with `arguments` for the operation's
input. Put `execution_profile_id` and, when offered, `run_as_identity_uid` alongside `arguments`.
These are submission metadata; the operation does not receive them as arguments.
If the selected tool offers direct invocation, omit both fields to call the RPC as the Session Identity.
Otherwise, to submit a reflected RPC for approval, select an allowed profile explicitly.
For a non-reflected Action, the Action Service resolves an omitted profile when exactly one is allowed.
If several are allowed, select one explicitly. The service rejects disallowed choices.
An unprofiled non-reflected Action takes its input directly without the wrapper. In the CLI, select a
profile with the top-level `executionProfileId` field in the submission request.

If the Action offers a caller Identity profile with `allow_named_identity` enabled, look up the
Identity to run as by name with `agentplane rpc policy GetIdentity '{"name":"IDENTITY_NAME"}'` and
copy `identity.identity.uid` from the response. Set `execution_profile_id` to the caller profile and
`run_as_identity_uid` to that UID. Both go outside the Action's `arguments`.
For CLI submission use `agentplane rpc actions SubmitActionRequest @request.json` and leave
`decidedOnly` unset. For MCP, pass `execution_profile_id` and `run_as_identity_uid` alongside `action` and
`arguments` in `actions__SubmitActionRequest`.

A person signed in with the named Identity's login must approve. The receiver applies that
Identity's grants. Some admin grants widen the scope only for approved Actions: for example, a
History admin can read across Sessions and a Threads admin posts as the operator. To act as
yourself, call a reflected RPC directly. For a non-reflected Action such as `history_wait/wait_for_turn`,
the caller profile can act as you when `run_as_identity_uid` is omitted.

## Submit once

First choose an [approval profile](#approval-profiles) if the Action needs one.
Write a fresh, task-specific `idempotencyKey` into `submit.json` and save the file before sending.
Use the Action's discovered schema for `arguments` (or `{}` for no arguments). Include
`executionProfileId` only when selecting an allowed profile.

```json
{
  "action": { "group": "GROUP", "name": "ACTION" },
  "title": "Describe the work for the approver",
  "arguments": {},
  "idempotencyKey": "FRESH_SUBMISSION_KEY"
}
```

```bash
agentplane rpc actions SubmitActionRequest @submit.json
```

Keep `.actionRequest.id` and the original key with your task state. The operator sees the title and
optional `description`. Agentplane enforces schemas marked `enforced`; the backend can also validate.

In MCP, pass the same envelope directly to `actions__SubmitActionRequest`, using snake_case
field names such as `idempotency_key`. Keep `action_request.id` and the key.

A repeated submission key is refused, rather than replaying the original response. If the response
is lost, use `/actions/recovery.md`; do not resubmit or invent a replacement key.

## Wait and verify

In MCP, call `wait_for_action` with exactly one of `request_id` or `idempotency_key`.
Pass `until: "WATCH_UNTIL_DECISION"` to stop after the decision or
`until: "WATCH_UNTIL_TERMINAL"` to follow execution
(the default). `wait_seconds: 0` reads once; a positive value waits up to the tool's advertised cap.
A timeout returns the latest receipt. Check its `state` before starting dependent work.
If the result has native MCP blocks, those blocks and the backend error flag are relayed, and
the last text block is receipt JSON without `execution.result`. Otherwise read the full receipt,
including any `execution.result`, under `action_request`. Use `actions__GetActionRequest` if you
need the full stored receipt by ID.

`decision_pending` means waiting for an operator. An allow decision is not execution success.
Read the current decision, execution, and result, page through events, or list matching requests:

```bash
agentplane rpc actions GetActionRequest '{"requestId":"REQUEST_ID"}'
agentplane rpc actions ListActionRequestEvents '{"requestId":"REQUEST_ID","afterSequence":"0","limit":20}'
agentplane rpc actions QueryActionRequests '{"states":["ACTION_STATE_SUCCEEDED"],"limit":20}'
```

Use the last recorded event's `sequence` as the next `afterSequence`. For queries, pass the returned
`nextCursor` as `cursor` on the next page. Read a successful result at `.actionRequest.execution.result`.

`agentplane actions wait {ID | --key KEY} [--until decision|terminal]` follows the server stream
until the condition holds or `--timeout` expires (30 seconds by default). A deadline exits `10`
and does not cancel anything. Fetch the complete snapshot with `GetActionRequest` if needed.

Exit status is the platform's answer, never the Action's own output: `0` means the awaited condition
holds and the Action succeeded; `10` the deadline passed first (the receipt is on stdout); `11`
denied; `12` failed without a result; `13` cancelled; `14` `execution_unknown`. A script's own exit
code is in `execution.result` of a `succeeded` Action, so read it there. `agentplane actions --help`
lists the rest. A short synchronous wait is reasonable for an immediately finishing operation.
For approval waits, longer execution, or parallel work, use the shared Notification subscription
workflow at `/notifications/subscriptions.md`. You may subscribe
immediately. An already-finished Action needs a result read, not a new subscription. Action
subscriptions replay the request's history, so completion between submit and subscribe is
recoverable. A healthy subscription replaces repeated polling; always inspect the Action's own
API before proceeding with dependent work.

Operator approval can take hours. Carry on with other work meanwhile, and record the request ID and key where the work
is tracked, such as the PR. If you can't hold a subscription, check every open request each time you wake up, whatever
woke you.

Report denial or failure and its observed reason. A denial means no: do not ask again in another form. Treat `execution_unknown` as uncertain execution,
not as permission to retry. If changing plans, read `/actions/recovery.md`
before cancelling. A wait timeout, disconnect, or ended agent turn does not withdraw a request. Do
not decide an Action yourself or call operator decision routes.
