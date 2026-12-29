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

## Launcher grant lifetime

For new launches, propose separate bindings for Identity access and placement. Keep
`session_read`, `session_control`, the Identity part of `session_create` and explicitly
requested `send_inbox_message` grants until revoked, expired or either Identity is deleted. Keep
Environment read and `bind_session` tied to the exact Environment. Make the split idempotent
across launch retries and expose the scope in the approval. Verify that losing an Environment
removes its placement grants while access to retained Sessions continues, and that recreating
either Identity by name restores no grant.

## Multi-recipient sends (open option)

Consider one send RPC that takes
one opaque payload and one or more Session recipients. Authenticate the sender once and check
permission for each recipient Identity. Producers own content schemas and subscription matching.
Keep recipient lists and subscription IDs out of the shared payload so recipients cannot see
each other's delivery metadata.

Direct messages have one recipient. For multi-recipient sends, build on the [shared mailbox
content](../controlplane/session_dispatcher/README.md#mailbox-storage): store one immutable message
per logical send and give each receiving mailbox its own entry pointing to it. Each mailbox keeps
its own cursor, acknowledgement, wakeup and retention rules. Retain the payload while any delivery
needs it. A retry of the same send must not duplicate successful deliveries. Two intentional sends
with identical bytes still get distinct message IDs. Decide whether to return per-recipient results
or require atomic delivery, how long retries are safe after pruning, and whether producers need to
add recipients in later batches.
