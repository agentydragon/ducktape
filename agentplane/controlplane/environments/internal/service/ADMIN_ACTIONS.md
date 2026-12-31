# Environments admin Actions

A call arriving from the Action Service with Action provenance and an effective Identity with a
current [Environments admin grant](../../../../policy/SPEC.md#admin-grants) can use the admitted
unary Environment Actions across owners:

- List and read Environments, Identity records, runtime diagnostics, storage pools, and volumes.
- Create, delete, resume, and suspend Environments; change their execution Identity or wake settings.
- Create, update, and delete storage pools; create and delete volumes.

The admin grant widens the delegated Identity's scope. It does not become the service principal.
CreateEnvironment's retry receipt is scoped to the service and the effective Identity UID. Storage
pool create keys also stay scoped to the effective caller.

The target, incarnation, lifecycle, and write checks still apply. This grant does not authorize
automatic wake, provider protocols, or streaming RPCs.
