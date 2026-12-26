# Policy sets and bindings

[PolicyService grants](../policy/SPEC.md#grants) · [Kubernetes account access](../policy/SPEC.md#kubernetes-access)
· [agent RBAC](../../cluster/docs/agent_rbac.md)

## Decisions

- **Live sets.** A `PolicySet` groups typed rules without naming subjects.
  A `PolicyBinding` grants ordered sets to one Identity. Keep that indirection
  in any replacement model. Changing a rule reaches existing holders without
  rewriting bindings. Other grants remain effective.
- **Reference by UID.** [New writes require an Identity](../policy/internal/rpc/policy_crud.go).
  PolicyService pins the subject and sets. A same-name replacement needs a new
  pin. Older storage and wire types can still represent ServiceAccount subjects.
- **Separate writers from readers.** Flux declares standing grants. The
  [app](../app/frontend/identities/client.ts) requests Identity grants.
  [Orchestration](../action_service/orchestration_v1/README.md#the-contract)
  can issue constrained launcher grants. Each service evaluates its own rules.
  Treat writer access as grant authority.
- **Separate ownership from access.** Identity-owned grants end with that
  Identity. Existing Sandbox-owned grants have their own cleanup and revocation
  path. Readers filter expiry even during controller outages.
  [Revocation timing](../policy/SPEC.md#revocation-timing)
- **Static Kubernetes RBAC.** GitOps binds roles to
  [preset accounts](../../cluster/cdk8s/agentplane/kubernetes_accounts.py).
  A binding can grant use of an account through egress. Revoking use leaves
  the account, its native roles and other holders intact. Native RBAC follows
  namespace and name, so reusing an account name can restore permissions.
  Keep [namespace grants](../../cluster/cdk8s/namespace_access.py) explicit.
  Label selectors would let namespace label writers change access.

## Rejected alternatives

- **Snapshot at launch.** Copying each grant left existing Sandboxes behind
  when a preset or namespace changed.
- **Generate RBAC per binding.** Dynamic membership requires reliable pruning,
  including after outages. A finalizer can block deletion while its controller
  is down. Putting `bind` in a caller-facing Sandbox service would expand its
  authority. [Kyverno handoff](../../cluster/docs/lessons_learned/2026_10_02_kyverno_agent_reader_handoff.md)
- **Third-party operators for that model.** [RBAC Manager](https://github.com/FairwindsOps/rbac-manager)
  could also take ownership of externally managed accounts.
  [access-manager](https://github.com/ckotzbauer/access-manager),
  [rbacsync](https://github.com/cruise-automation/rbacsync) and
  [nxs-rbac-operator](https://github.com/nixys/nxs-rbac-operator)
  embed subjects in shared definitions. The
  [OpenShift operator](https://github.com/openshift/rbac-permissions-operator)
  lacked pruning for removed rules. [role-operator](https://github.com/ricoberger/role-operator)
  creates roles where we need references to existing ones.
