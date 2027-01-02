# Action recovery and cancellation

Commands are `agentplane actions …`; each command's `--help` lists its flags and exit statuses.
Keep the request ID and original idempotency key until the task is settled.

## Lost submission response

In MCP, call `wait_for_action` with `{"idempotency_key":"ORIGINAL_KEY","wait_seconds":0}`
or use `request_id` if you know it. Inspect the structured `action_request` receipt, or the
last text block when the reply includes native MCP result blocks.

In Code Mode, call `tools.actions__QueryActionRequests({arguments: {idempotency_key: key}})`
with the original key or `tools.actions__GetActionRequest({arguments: {request_id: id}})` by ID.
Omit execution profile metadata to read as yourself. These calls read your current receipt
without submitting an Action or waiting for approval.

From a shell, recover the request using the original `idempotencyKey` saved before submission:

```bash
agentplane rpc actions QueryActionRequests '{"idempotencyKey":"ORIGINAL_KEY"}'
agentplane rpc actions GetActionRequest '{"requestId":"REQUEST_ID"}'
```

Use the second command when you already know the ID. For the key query, inspect `.actionRequests`
for the matching receipt. If admission is still running, a lookup may initially return nothing.
Use a bounded lookup of the same key and report an unresolved submission if needed. Never resubmit.

Read the original request and its events to establish the decision and execution outcome. A
transport error, expired wait, or `execution_unknown` does not prove that execution failed to
start. Do not repeat work whose outcome is uncertain.

## Abandoning an Action or choosing an alternative

In Code Mode, call `tools.actions__CancelActionRequest({arguments: {request_id: id}})` directly
as the Identity that submitted the original request. Omit `execution_profile_id` and
`run_as_identity_uid`. A different Identity gets `rpc_error.code: NOT_FOUND` and does not withdraw
the request.

Cancel your own request with `agentplane actions cancel ID` (or MCP `actions__CancelActionRequest`
with `{"request_id":"ID"}`).
Inspect both `outcome` and the returned request receipt; the command exits `0` for `cancelled` and
`already_cancelled`, `16` for `too_late` and `17` for `already_finished`:

| Outcome                            | What to do                                                                                                                                    |
| ---------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `cancelled` or `already_cancelled` | Withdrawal is confirmed. You may use an independently authorized alternative.                                                                 |
| `too_late`                         | Dispatch was already claimed. Cancellation cannot interrupt execution; follow the original to its outcome before considering another attempt. |
| `already_finished`                 | Inspect the original decision and result; do not repeat work that already succeeded.                                                          |

After an ambiguous cancellation response, read the original request or retry cancellation for
that same ID. Never assume withdrawal. If execution remains uncertain, report it instead of
risking a duplicate.

Stopping a wait, disconnecting, ending a turn, or deleting a notification subscription does not
cancel an Action. Cancellation also leaves notification subscriptions in place; use
`/notifications/subscriptions.md` to remove subscriptions whose
purpose is complete.
