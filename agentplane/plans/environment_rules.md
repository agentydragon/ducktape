# Remaining Environment permissions

[Current operations](../docs/adr_environment_rules.md#decisions) ·
[Proposed selectors](permissions.md#environment-permissions)

## Bound Identity pins

Repair unpinned grants only with the intended incarnation's UID. A same-name
replacement supplies no evidence of that intent.

## Remaining operations

- Decide how to extend `read` to `GetEnvironmentIdentityRecord`. Today
  [service readers](../controlplane/environments/internal/service/methods.go)
  own the record API. Keep inventory access distinct.
- Add explicit `suspend` and `delete` grants for Identity callers. Keep
  [manager admission](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization).
  On refusal return `NOT_FOUND` for unreadable targets and `PERMISSION_DENIED` otherwise.
- Require explicit Sandbox targets for `delete` (operator, 2026-11-11).
  A bound-Identity selector alone would authorize loss of future workspaces.
  Pin each UID and review its storage retention policy before approval.

Extend the operation enum and enforce these constraints in the schema.

```text
self.type != 'environment' || self.operations.all(o, o != 'send_message')
self.type != 'environment' || !self.operations.exists(o, o == 'delete')
  || self.environments.all(e, has(e.sandbox))
```

Leave Environment creation to `AGENT_LAUNCH_POLICY_DESIGN`. Action boxes stay
under Action Service's `sandbox` group.

## Session authority and placement

For [Sandbox-free central Sessions](task_dag.md#sandbox-free-central-sessions),
keep explicit creation authority even for self (operator, 2026-11-11).
Review using [`session_access.create`](../policy/client/sessionaccess/README.md)
without a placement grant. Decide whether to limit initial creation to self.

## Scope of #15436

- Decide how to authorize central attachment and detachment. Reuse
  `bind_session` for attachment, require separate Session authority and
  match the execution Identity. Avoid waking on attach. Detach should need
  only Session authority. Keep [cross-Identity binding](task_dag.md#cross_identity_session_binding--binding-a-session-to-another-identitys-environment)
  deferred. Preserve [native reattachment](../controlplane/session_dispatcher/README.md#reattaching-a-native-session)
  and its generation and store checks.
- Keep Session targets out of Environment rules. Input requires Session
  control and wake follows `WAKE_ON_DELIVERY_DESIGN`. Decide authority
  and data retention for [Session deletion](service_and_storage_boundaries.md#delete-one-session-by-id)
  separately from closure.
