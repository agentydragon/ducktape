# The `environment` rule type: remaining operations

The rule type, its selectors and the `read`, `resume` and `bind_session` operations are built; their
decisions are in [environment rules](../docs/adr_environment_rules.md). This plan holds the selected
operations still under review and the placement questions from #15436.
Creating environments is `AGENT_LAUNCH_POLICY_DESIGN`'s. Action boxes are not targets: a box is not a
Sandbox and has no `spec.identity`, and creating or disposing one stays with the Action Service's
`sandbox` group under `action_auto_approve`.

## Bound Identity pins

The [shared parser and evaluator](../controlplane/environments/access/policy.go) require
an exact UID for a Sandbox target and either an Identity UID or `self: true` for a
`boundIdentity` selector. An optional name must also match. A named Sandbox used for
`bind_session` requires both selectors. Repair unpinned grants only with the intended
incarnation's UID. A replacement with the same name supplies no evidence of that intent.

## Remaining operations

| Operation | Intended authority             | Current code                                                                         |
| --------- | ------------------------------ | ------------------------------------------------------------------------------------ |
| `read`    | `GetEnvironmentIdentityRecord` | Inventory permits self or explicit read; identity-record lookup remains service-only |
| `suspend` | `SuspendEnvironment`           | Exact service SVID on the manager list                                               |
| `delete`  | `DeleteEnvironment`            | Exact service SVID on the manager list                                               |

Keep [manager admission](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization)
until the service checks caller grants for these operations. Extend the operation enum for
`suspend` and `delete` and add these constraints to the schema.

```text
# environment operations never include the inbox vocabulary
self.type != 'environment' || self.operations.all(o, o != 'send_message')
# settled (operator, 2026-11-11): delete names its Sandboxes
self.type != 'environment' || !self.operations.exists(o, o == 'delete')
  || self.environments.all(e, has(e.sandbox))
```

Limit `delete` to explicit Sandbox targets (operator, 2026-11-11). A `boundIdentity`
selector alone would also grant deletion of future Sandboxes. Pin the UID of each
target and account for its storage retention policy before approval.

Each refusal keeps the built rule: `NotFound` where the caller cannot read the target, else
`PermissionDenied`, so `read` also decides which refusals reveal a target.

## Session authority and placement

An orchestrator with `resume` and `bind_session` on `worker-1` can resume it. To create a
Session there as its bound Identity `worker`, the orchestrator also needs explicit
[Session create access](../policy/sessionaccess/README.md) to that exact Identity.
The orchestrator receives a creation receipt. Sending input requires `control`;
`WAKE_ON_DELIVERY_DESIGN` covers wake behavior.

Binding a Session to an Environment running as a different Identity remains
[separate work](task_dag.md#cross_identity_session_binding--binding-a-session-to-another-identitys-environment).

## Creating a Session with no environment

[Dispatcher creation](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
requires an Environment for both native and central placement. An Identity caller needs
`session_access.create` on the execution Identity, including its own, and
`environment.bind_session` on the exact Sandbox. The Sandbox must act as that Identity.
Configured service callers have a separate admission path.

For [Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions), keep
the explicit creation grant (operator, 2026-11-11). Without a binding there is no
Environment target to authorize. Decide whether to restrict initial creation to the
caller's own Identity and how to authorize subsequent attachment and detachment.

## Scope of #15436

- Keep `bind_session` for operations that establish an Environment binding. Authorize
  control of the Session separately. [Native reattachment](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
  already restores a retained placement under generation and store checks. Attaching
  a new target to a central Session is still a proposal.
- Keep Session targets out of Environment rules. Dispatcher already checks Session
  control for Identity-initiated closure. [Deleting a Session](service_and_storage_boundaries.md#delete-one-session-by-id)
  needs a separate decision about authority and retained data.
