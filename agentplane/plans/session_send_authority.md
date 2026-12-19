# Session-addressed command authority

Status: **first native cutover implemented; outcome visibility, service revocation, central Sessions and
post-deletion inbox sends remain open.** Commands address a globally unique Session UUID, and the
Dispatcher PostgreSQL Session directory is the placement authority. The implemented caller,
binding, deletion-fence and possible-forwarding rules are the
[Dispatcher SPEC](../session_dispatcher/dispatcher/SPEC.md); delegated callers follow the
[delegated authorization contract](../docs/delegated_authorization.md).
[`HARNESS_IDENTITY_DESIGN`](task_dag.md#harness_identity_design--decide-private-session-to-store-and-native-mapping)
tracks the private harness-store and native-ID mapping. The [recipient rule](#inbox-sends-after-the-required-environment-is-gone)
also covers unplaced Sessions. Authenticating an environment-free sender remains open.

The native rules describe the first slice, not the final lifetime or authority of an
Environment-independent Session. Coordinate Environment deletion with
[`SESSION_AND_INBOX_LIFETIME`](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
and cross-principal Session targets with
[`SESSION_ACCESS_GROUPING_DESIGN`](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments).

## Gates before placement can move

The first slice relies on placement being immutable for the lifetime of the exact environment UID,
with deletion fencing new sends, wake and forwarding before the Runtime can serve another owner. A
narrow race remains between Dispatcher's directory recheck and Runtime admission. If placement can
change or a retired UUID can be reused, a placement generation or equivalent backend-enforced fence
validated by the receiver at admission becomes mandatory before such operations are exposed. A local
cached generation without that validation is not a fence; do not assume cross-service atomicity.

## Recovery and decisions for review

1. **Session deletion fence.** Dispatcher retains accepted commands and their delivery outcomes across
   Environment deletion ([SPEC](../session_dispatcher/dispatcher/SPEC.md#possible-command-forwarding-and-deletion-outcomes)).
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

Acceptance coverage to confirm for the implemented slice: direct and delegated caller parity;
denial for an unrelated caller despite a known UUID; actor privilege not leaking through delegation;
current App, Notification and orchestration permissions unchanged; source-read grants unable to
append, and inbox-append grants unable to submit arbitrary commands or bypass notice wake policy;
same-ID and conflict behavior across restarts; denial of commands, including interrupts, to an
absent Session for privileged and ordinary callers; queue/deletion and same-name replacement races;
failed directory read before wake; suspended, unavailable and unknown Runtime outcomes; and
unknown-result reconciliation. Use deterministic integration tests for the transaction and race
boundary; the deployed [Session deletion suite](../system_tests/suites/test_session_deletion.py)
covers the Gateway/Runtime UID fence.

## Inbox sends after the required Environment is gone

**Target selected, 2026-12-19; implementation proposed.** Address a message to one
Session UUID. The Dispatcher loads that Session's recorded execution Identity and
authorizes the authenticated sender against its exact UID. A grant covers every current
and future Session of that Identity. It does not broadcast the message. An Environment
move, deletion or shared host cannot change which Sessions match.

[Session access](../policy/sessionaccess/README.md) already uses this target for read
and control. Create checks the proposed execution Identity before a Session exists;
placement still requires separate authority. Keep the operations independent: control
includes read, create grants neither, and none implies cross-Identity mailbox delivery.
An Action approval alone does not give the effective caller backend grants.

### Proposed inbox rule

Bind the sender Identity to a PolicySet with a rule like this:

```yaml
type: session_inbox_access
operations: [send_message]
targetIdentity:
  name: worker
  uid: 10000000-0000-4000-8000-000000000001
```

Reuse the exact Identity reference from `session_access`. Require exactly one of
`targetIdentity` and legacy `targets`. Keep the same-Identity send path. For a
cross-Identity send, evaluate current bindings against the recorded recipient before
looking up placement. Only legacy rules need a live matching Sandbox and its current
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
   launch receipts, Sandbox grants and tag rules. Never reinterpret a saved
   `send_message` approval as access to every Session of the worker. Inventory
   remaining users before retiring legacy rules. Stop new writers and withdraw or
   expire new grants before rolling readers back; never substitute a broader rule.

Test concurrent revocation and deletion at admission. A revoked binding cannot authorize
a new message. Preserve accepted messages, attribution and idempotency across retries;
never replay a possibly delivered notice or redirect it to a replacement UID. Verify
that losing an Environment removes its placement grants while access to retained
Sessions continues, and that recreating either Identity by name restores no grant.
