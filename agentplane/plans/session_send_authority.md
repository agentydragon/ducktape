# Session-addressed command authority

Extend [Dispatcher admission](../controlplane/session_dispatcher/dispatcher/SPEC.md)
and [delegated authorization](../docs/delegated_authorization.md) without
broadening sender grants or replaying uncertain effects.
Coordinate [harness identity](task_dag.md#harness_identity_design--decide-private-session-to-store-and-native-mapping),
[Session lifetime](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
and [cross-principal targets](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments).

## Gates before placement can move

Preserve [native reattachment](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
when generalizing placement. [Dispatcher](../controlplane/session_dispatcher/dispatcher/attach.go)
checks the expected generation, exact destination and original execution Identity.
Keep the seal and store checks, one reserved destination, and atomic queue release
with placement. An uncertain transfer stays pinned to its original arguments.

Require a [receiver-side delivery check](../env/runtime/internal/coordinator/session_admission.go)
for any new placement path. A directory lookup before forwarding cannot fence
a concurrent change at Runtime admission. Never redirect a possibly delivered
command to a replacement.

## Recovery and decisions for review

1. **Session deletion fence.** Dispatcher retains accepted commands and their delivery outcomes across
   Environment deletion ([SPEC](../controlplane/session_dispatcher/dispatcher/SPEC.md#possible-command-forwarding-and-deletion-outcomes)).
   Neither notification delivery nor Runtime admission proves that an uncertain effect failed. Explicit Session deletion
   is not implemented; callers must not deliberately reuse its UUID if added later.
   `deletionTimestamp` is not a cross-service linearization point, and manual finalizer removal or
   foreground deletion bypasses the managed handshake. See
   [Session and inbox lifetime](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
   for retention and reconciliation after future explicit Session deletion.
2. **Queued sender revocation.** Dispatcher rechecks external Identity control before wake
   and claim. Revocation fails queued commands; already claimed work may run. Generalizing
   trusted service checks remains in
   [`DISPATCHER_SEND_AUTHORIZATION_GENERALIZE`](task_dag.md#dispatcher_send_authorization_generalize--replace-v0-service-trust-with-scoped-sender-grants);
   a subscription is not a lasting send grant.
3. **Central Sessions.** A central scope with no environment has no UID or current native
   execution principal. Decide its principal, command permission and wake behavior in the central
   Session/agent-principal designs; do not invent an environment or use a privileged service
   identity as its principal. This need not block the environment-hosted slice.

## Acceptance for extensions

- Exercise direct and delegated paths. Deny unrelated callers with a known UUID.
  Preserve App, GitHub Observer and orchestration permissions without passing actor
  privileges to delegated callers. Source read cannot append. Inbox append
  cannot submit commands or bypass notice wake policy.
- Check command-ID retries and conflicts across restarts. Deny commands including
  interrupts to absent Sessions for ordinary and privileged callers.
- Race queueing against deletion and same-name replacement. Cover failed directory
  reads before wake, suspension, Runtime unavailability and reconciliation of
  unknown outcomes. Use deterministic integration tests at transaction boundaries
  and the [deletion scenario](../system_tests/scenarios/session_deletion.py)
  for Gateway and Runtime UID fencing.

## Inbox sends after the required Environment is gone

**Target selected. Implementation proposed.** Address a message to one
Session UUID. The Dispatcher loads that Session's recorded execution Identity and
authorizes the authenticated sender against its exact UID. A grant covers every current
and future Session of that Identity. It does not broadcast the message. An Environment
move, deletion or shared host cannot change which Sessions match.

[Session access](../policy/client/sessionaccess/README.md) already uses this target for read
and control. Create checks the proposed execution Identity before a Session exists;
placement still requires separate authority. Keep the operations independent: control
includes read, create grants neither, and none implies cross-Identity mailbox delivery.
An Action approval alone does not give the effective caller backend grants.

### Proposed inbox rule

Use [`send_message` on `session_access`](permissions.md#session-permissions) with
only the recipient execution Identity UID. A sender needs no read or control grant
to send mail. Retain the Environment-targeted `send_message` grant for [legacy selectors](permissions.md#migration-and-review)
until migration is complete.

Preserve [same-Identity sends](../controlplane/session_dispatcher/dispatcher/mailbox.go). For a
cross-Identity send, evaluate current bindings against the recorded recipient before
looking up placement. Only legacy rules need a live matching Environment and its current
tags. A stale policy view, missing recipient Identity or same-name replacement cannot
authorize a new send. Authenticate the effective caller on delegated requests and
record the actor. Removing the sender workload requirement is a separate change.

For example, a parent granted only send to worker A can message either of A's two
Sessions, even if one has no Environment and the other shares a host with worker B.
The parent cannot message B, read A's inbox or History, acknowledge messages, submit
commands or request wake on the strength of that grant. Delivery still follows inbox
lifetime and automatic wake policy. A subscription alone grants no send authority.

### Launcher lifetime and migration

1. Deploy schema validation, policy readers and Dispatcher enforcement before writing
   Identity targets. During a mixed rollout, test both rule forms, rejection of mixed
   selectors and denial when policy watches are unavailable.
2. For new launches, propose separate bindings for Identity access and placement.
   Keep `session_read`, `session_control`, the Identity part of `session_create` and
   explicitly requested Identity sends until revoked, expired or either Identity is
   deleted. Keep Environment read and `bind_session` tied to the exact Environment.
   Make the split idempotent across launch retries and expose the scope in the approval.
3. Require explicit opt-in to the new lifetime and recipient scope. Preserve existing
   launch receipts, Environment grants and tag rules. Never reinterpret a saved
   `send_message` approval as access to every Session of the worker. Inventory
   remaining users before retiring legacy rules. Stop new writers and withdraw or
   expire new grants before rolling readers back; never substitute a broader rule.

Test concurrent revocation and deletion at admission. A revoked binding cannot authorize
a new message. Preserve accepted messages, attribution and idempotency across retries;
never replay a possibly delivered notice or redirect it to a replacement UID. Verify
that losing an Environment removes its placement grants while access to retained
Sessions continues, and that recreating either Identity by name restores no grant.
