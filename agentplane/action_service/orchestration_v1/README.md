# Orchestration Actions (v1)

For new Identity launches, request `session_read`, `session_control` (includes read), or
`session_create` in `launcher_grants`. These issue [Session access](../../policy/sessionaccess/README.md)
for every Session of the launched Identity, pinned by UID. Creation also grants `read` and `bind_session` on
the exact launched Environment. Use the caller Identity profile with `sessions` and `history`.
Inbox delivery remains a separate `send_message` grant. No past launcher approvals are converted.
Hiding a broker Action also removes it from `launcher_grants` for new launch requests.
Already-admitted launches retain their original grant vocabulary for execution and recovery.

## The contract

`list_launch_presets` returns defaults. Its `create_session` field holds Session defaults
for `sessions/create`. `launch_sandbox` provisions an Environment, Identity and grants with
service authority following an Action decision. The caller must explicitly request each grant.

The only remaining broker Session operation is `submit_input`. It verifies the Sandbox name
and UID against the current Environment and the Session's immutable placement before dispatch.
Staging hides it from new requests. Existing decisions can finish. Use `sessions/submit_input`
for new work. Caller profiles forward the caller Identity and Action provenance.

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

**Retries.** A repeated launch by the same caller with the same arguments adopts its Sandbox and
completes its grants, so a launch whose attempt ended without an outcome can be submitted again;
any other launch of a taken name is refused.

## Reading and waiting for turns

Use the [Session delegation guide](../docs/agents/session_delegation.md) for the replacement
`sessions` and `history` Actions. The Dispatcher provides Session records and command receipts;
History provides retained turns and waits. These calls check their own authorization.
Historical broker receipts remain available through the Action request APIs.
