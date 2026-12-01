# Policy Controller

Deletes `PolicyBinding`s, `ServiceAccountGrant`s and `ManagedServiceAccount`s past their
`expiresAt`; keeps the native RoleBindings and ClusterRoleBindings that bindings' Kubernetes rules
and grants' `KubernetesRoleSet`s expand to; and keeps the ServiceAccount each
`ManagedServiceAccount` stands for, with the `EgressCredential` and use `PolicySet` that let a
binding act as it. PolicyService owns PolicySet and PolicyBinding records in the same
PostgreSQL database as Identities. The [service contract](SPEC.md) describes their API, and
the [staging deployment guide](../../cluster/k8s/agentplane-staging/README.md) describes the rollout.

A [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) controller:

- [`../policy/api/v1alpha1/types.go`](../policy/api/v1alpha1/types.go): the neutral CRD types. Bazel generates the
  controller-gen deep-copy methods when building the API; build `//agentplane/policy/api/v1alpha1:deepcopy` to check the generated
  file directly. The pinned upstream `controller-gen` binary and Go SDK run with declared Bazel
  inputs, so no generated Go file is committed.
- [`controller.go`](internal/controller/controller.go): one reconcile per `PolicyBinding`, and the native-binding
  machinery and watches all three controllers share. Sets, subject accounts and the labeled native
  bindings map back to the objects they affect, through field indexes and the native bindings'
  owner annotation; `RequeueAfter` runs an object again at its `expiresAt`, when it is deleted.
- [`grants.go`](internal/controller/grants.go): one reconcile per `ServiceAccountGrant`, the same as a binding's with
  role sets in place of `PolicySet`s.
- [`accounts.go`](internal/controller/accounts.go): one reconcile per `ManagedServiceAccount`, creating its
  ServiceAccount and pruning those whose account is gone.
- [`account_use.go`](internal/controller/account_use.go): the account's `EgressCredential` and use `PolicySet`, owned
  by it.
- [`cmd/main.go`](cmd/main.go): the manager, its cache limited to what the controller reads.

## Running

Staging runs it from
[`cluster/cdk8s/agentplane/policy_controller.py`](../../cluster/cdk8s/agentplane/policy_controller.py),
with its YAML settings authored through [`settings.py`](settings.py). The staging chart
includes Crossplane resources for the GitOps policy catalog. Locally, write `config.yaml`
with the service identities admitted to your PolicyService.

```yaml
policy_namespace: agentplane-staging
subject_namespaces: [agentplane-staging]
accounts_namespace: agentplane-staging-k8s-accounts
grpc_tls:
  listen: ":8083"
  cert_file: /run/agentplane/workload-tls/tls.crt
  key_file: /run/agentplane/workload-tls/tls.key
  client_ca_file: /run/agentplane/workload-trust/ca.pem
reader_services: [spiffe://agentplane/app, spiffe://agentplane/crossplane-provider-agentplane]
writer_services: [spiffe://agentplane/app]
policy_manager_services: [spiffe://agentplane/crossplane-provider-agentplane]
identity_store: database
database_max_connections: 8
binding_sweep_interval_seconds: 60
```

```bash
AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE="$PWD/config.yaml" \
AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL="postgresql://user:password@host/policy" \
  bb run //agentplane/policy_controller/cmd:policy-controller
```

The controller owns a PostgreSQL database (`Database.POLICY`; URL from the runtime Secret input above).
Startup runs embedded Goose migrations before the manager starts. The `--migrate-only`
invocation applies the same migrations and exits. The policy schema starts with an empty catalog.
Existing Identity rows, their keys and claims use the same database and tables. Both kinds can be
read through PolicyService before any policies are created.

The Policy Controller watches KubernetesRoleSets, ServiceAccountGrants, ManagedServiceAccounts,
EgressCredentials, ServiceAccounts and the RoleBindings it derives. It reads the referenced Roles
and ClusterRoles and needs `bind` on each referenced role. It creates and deletes managed
ServiceAccounts in the separate accounts namespace. The reconciliation leader handles native policy
changes, expiry, and cleanup of database policies owned by a deleted Sandbox or ManagedServiceAccount.
Watch RPCs run on every replica and read PostgreSQL snapshots when its listener reports a change.
Metrics are served on `:8080`. Health and readiness are served on `:8081`.

## Design notes

- **No finalizer.** The initial list of labeled native bindings enqueues each one's binding or
  grant, and of labeled ServiceAccounts each one's managed account, so an owner deleted while the
  controller was down is reconciled as not found on start, which deletes what it kept. A finalizer
  would block deletion whenever the controller is down.
- **A holder object for created accounts.** The accounts namespace is separate from the policy
  namespace so the egress proxy's `impersonate` Role there cannot reach the controllers' own
  accounts. OwnerReferences do not cross namespaces, so a ServiceAccount there can carry neither an
  owner nor an expiry; `ManagedServiceAccount` in the policy namespace holds both, and what the
  account owns is garbage-collected with it.
- **Roles are watched by metadata only**, and read uncached. A Role or ClusterRole change
  reconciles the bindings whose `status.missingRoles` names it, so a binding to a role created
  later is granted once it appears. Condition reasons are informational and nothing branches on them.
- The CRD types are independent of the controller so every reader can depend on the API package;
  the Python models of the other rule types remain in their owning services;
  the CRD YAML in `agentplane/crds` is the schema both follow.
- Most tests drive `Reconcile` directly, against controller-runtime's fake client or a real API
  server; only role creation is tested through the controller's watches.

The same binary serves `PolicyService` over verified TLS on `:8083`. The App verifies the
Policy Controller server SVID. Its read watches run on every replica independently of reconciliation
leader election. `reader_services` admits exact service SPIFFE IDs to read methods;
`writer_services` admits callers to grant and Identity writes. `policy_manager_services`
admits callers to create, update and delete PolicySets and PolicyBindings by name and record UID.
Each list requires `grpc_tls.client_ca_file`.
`claim_owners` (service ID to `sandbox|session|connection`) selects the callers of the
[claim methods](SPEC.md#policy-resource-watches), which answer `UNIMPLEMENTED` while Kubernetes holds the record.
PolicyService refuses bearer credentials, workload SVIDs and delegation envelopes.
See the [service contract](SPEC.md#policy-resource-watches).
