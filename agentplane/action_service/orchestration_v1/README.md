# Orchestration Actions (v1)

For new Identity launches, request `session_read`, `session_control` (includes read), or
`session_create` in `launcher_grants`. These issue [Session access](../../policy/client/sessionaccess/README.md)
for every Session of the launched Identity, pinned by UID. Creation also grants `read` and `bind_session` on
the exact launched Environment. Use the caller Identity profile with `sessions` and `history`.
Inbox delivery remains a separate `send_message` grant. No past launcher approvals are converted.
See [retirement checks](retirement.md) before rolling back to a broker with Session commands.

## The contract

`list_launch_presets` returns defaults. Its `create_session` field holds Session defaults
for `sessions/create`. `launch_sandbox` provisions an Environment, Identity and grants with
service authority following an Action decision. The caller must explicitly request each grant.

To launch with existing pooled Volumes, include both `workspace_volume_uid` and
`harness_store_uid` in the request. Review these two distinct lowercase UUIDs alongside
`template`: the broker forwards each UID in its named slot. Omitting both keeps the
template's storage defaults. Retry with the same template and the same pair in the same slots.

Roll out UID-aware EnvironmentService readers before this broker. The launch origin sends
only the authenticated caller Identity UID. EnvironmentService retains the resolved name
in the creation receipt. The broker keeps the verified name and UID for the existing
PolicyService grant and launch retry keys.

**Launcher grants.** The executor requests the grants from PolicyService, which persists a PolicySet and a PolicyBinding
named `<sandbox>.launcher` in its database with the Sandbox as owner. Launcher grants require an
authenticated Identity caller. The executor checks this before creating any launch resources.
The binding pins the caller's UID with the `identity-uid` label. A same-named replacement
inherits neither that grant nor the launch receipt. Approving a launch also approves its
requested grants.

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
