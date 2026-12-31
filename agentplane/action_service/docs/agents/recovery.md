# Action recovery and cancellation

Commands are `agentplane actions …`; each command's `--help` lists its flags and exit statuses.
For MCP clients, use the Action request tools and their current input schemas.
Keep the request ID and original idempotency key until the task is settled.

## Lost submission response

In Code Mode, call `tools.get_action_request({idempotency_key: key})` with the original
submission key. If you have the request ID, use `tools.get_action_request({request_id: id})`
instead. Both return the current receipt for your Identity, including pending decisions,
without submitting another Action or waiting for approval.

Find the original request with `agentplane actions get --key KEY`, using the original key. A repeated
submission is refused; neither a retry nor a new key recovers the response. After a lost response, `agentplane actions submit` reports the error without a lookup; run
`get --key` using the original key and never resubmit. Admission can still be running when a lookup initially finds
nothing: use a bounded lookup of the same key and report unresolved submission rather than issuing
another operation.

Read the original request and its events to establish the decision and execution outcome. A
transport error, expired wait, or `execution_unknown` does not prove that execution failed to
start. Do not repeat work whose outcome is uncertain.

## Abandoning an Action or choosing an alternative

In Code Mode, call `tools.actions__CancelActionRequest({arguments: {request_id: id}})` directly
as the Identity that submitted the original request. Omit `execution_profile_id`: the Action
Service profile calls as the service itself and gets `rpc_error.code: NOT_FOUND`, just like
another Identity. Neither withdraws your request.

Cancel your own request with `agentplane actions cancel ID` (or MCP `cancel_action_request(request_id)`).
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
