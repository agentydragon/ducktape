# Remaining Environment permissions

[Current operations](../docs/adr_environment_rules.md#decisions) ·
[Proposed selectors](permissions.md#environment-permissions)

## Bound Identity pins

Unpinned grants no longer match. Repair stored ones only with the intended incarnation's UID. A same-name
replacement supplies no evidence of that intent.

## Remaining operations

- Decide how to extend `read` to `GetEnvironmentIdentityRecord`. Today
  [services granted that RPC](../controlplane/environments/SPEC.md#environmentservice-listener)
  own the record API. Keep inventory access distinct.
  See [suspend and exact-UID delete](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization)
  for the implemented admission rules. Review a target's storage retention policy before approving deletion.

Leave Environment creation to `AGENT_LAUNCH_POLICY_DESIGN`.

## Session authority and placement

- Review whether to limit creation of an [Environment-free Sampler Session](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation) to the caller’s own Identity.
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
