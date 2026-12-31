# Environment rules: lifecycle grants to Identities

An [Identity binding](../policy/SPEC.md#grants) grants operations through a
PolicySet. Example Crossplane declaration for an Identity's own Environments:

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata: { name: own-environments }
spec:
  forProvider:
    rules:
      - type: environment
        operations: [resume, bind_session]
        environments:
          - boundIdentity: { self: true }
```

## Decisions

The operator chose explicit lifecycle authority and Dispatcher-only Session
creation on 2026-11-10, then settled selector, wake and self-read semantics
on 2026-11-11.

The [evaluator](../controlplane/environments/client/access/policy.go) matches any
selector whose fields all match the current Environment.

- `environment` requires the exact Environment UID at evaluation. A supplied
  name further constrains it. See [pin resolution](../policy/SPEC.md#reference-resolution).
- `boundIdentity` matches a pinned Identity UID or, with `self: true`, the
  authenticated caller. One standing grant can cover future Environments.
- `bind_session` on a specific Environment requires both `environment` and `boundIdentity`
  in the same entry. A rebind keeps the Environment UID. Pinning the Identity
  prevents an existing grant from authorizing work as its successor.

| Operation      | Authority                                                                                     |
| -------------- | --------------------------------------------------------------------------------------------- |
| `read`         | Inventory across Identities. An Identity already reads its own Environments.                  |
| `resume`       | Explicit resume, independently of read. An Identity cannot override an operator stop.         |
| `bind_session` | Use the selected Environment for Session placement. The Session keeps its execution Identity. |
| `suspend`      | Suspend the Environment. Sessions running in it stop with it.                                 |
| `configure`    | Change whether a message resumes the Environment and when it suspends itself while idle.      |
| `create`       | Create a Pod Environment bound to the caller. Select only `boundIdentity: {self: true}`.      |
| `delete`       | Delete the selected suspended Environment. The service retains its Volumes.                   |

For a fresh native **or** central Session, [Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
requires an Identity caller to have both `bind_session` on the live Environment
and [`session_access.create`](../policy/client/sessionaccess/README.md) on its execution
Identity, even for self; a `self` target grants that to each subject of its binding. Reject unbound, deleting or operator-stopped targets.
Configured service callers keep separate creation authority. There is no
per-Environment Session cap. A creator may recover its exact receipt after the
Environment disappears. Read and control have their own rules. A different
execution Identity requires a new Session because History keeps attribution.

An Identity may act in its own workloads. Automatic wake on delivery depends
on recipient settings, caller authority and wake budgets. Keep those separate
from explicit resume. Create and delete grants authorize the effective Identity,
independently of the existing [service and admin Action paths](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization).
A grant-backed create reuses two unattached Volumes belonging to that Identity.
It does not create Volumes or resolve a preset, template, or storage pool.
Agents call `CreateEnvironment` as themselves, for example through Edge,
Sampler, or the CLI. The reflected named-Identity Action cannot run as
the requesting agent. [Delegation](delegated_authorization.md) never transfers
the actor's component role. A future rebind grant must cover the destination
Identity too, since the workspace survives a rebind.

## Evaluation

Environments and Dispatcher use independent indexes fed by
[PolicyService watches](../policy/client/reader/policy_feed.go). Check both consumers
before granting a new operation. Healthy watches can lag. Failed or
unsynchronized readers cannot authorize new grant-backed mutations. Explicit resume
[reauthorizes on write retries](../controlplane/environments/lifecycle/policy.go).
A missing create grant yields `PERMISSION_DENIED` without looking up the name.
A missing delete or resume grant yields `NOT_FOUND` for an unreadable or
absent target and `PERMISSION_DENIED` for a readable one. [Session placement](../controlplane/session_dispatcher/dispatcher/api.go)
hides a missing grant across Identities, even with inventory access.

Before narrowing a schema or reverting a reader, remove the affected operation
and dedicated bindings. Preserve mixed bindings and unrelated rules.
Verify that no stored rule still uses the operation. Check inventory,
operator resume, automatic wake, exact creation retries, execution Identity
and retained History before and after the roll. Keep attribution columns
and Session rows. Never replay an uncertain creation as a new one.

## Rejected alternatives

Environment-only selectors require edits on every launch. Inbox tags address mail.
Labels and namespaces would let membership changes alter lifecycle authority.
Creator identity stays audit data. The old `resumePolicy.allowOwnIdentity`
flag (#15380) bypassed binding expiry and audit. Use explicit grants for
lifecycle operations. [Remaining decisions](../plans/environment_rules.md)
