# Policy Controller

Deletes `PolicyBinding`s, `ServiceAccountGrant`s and `ManagedServiceAccount`s past their
`expiresAt`; keeps the native RoleBindings and ClusterRoleBindings that bindings' Kubernetes rules
and grants' `KubernetesRoleSet`s expand to; and keeps the ServiceAccount each
`ManagedServiceAccount` stands for, with the `EgressCredential` and use `PolicySet` that let a
binding act as it. Contract: [`SPEC.md`](SPEC.md). The CRDs are in
[`agentplane/crds`](../crds/BUILD.bazel).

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
which also renders staging's Flux-owned PolicySets from the grant catalog in
[`agent_access_profiles.py`](../../cluster/cdk8s/agent_access_profiles.py) and alerts when a
`PolicyBinding` outlives its `expiresAt`. The required YAML file is authored through
[`settings.py`](settings.py); unknown keys are rejected and individual environment variables do
not override it. Locally, write `config.yaml`:

```yaml
policy_namespace: agentplane-staging
subject_namespaces: [agentplane-staging]
accounts_namespace: agentplane-staging-k8s-accounts
grpc_tls:
  listen: ":8083"
  cert_file: /run/agentplane/workload-tls/tls.crt
  key_file: /run/agentplane/workload-tls/tls.key
  client_ca_file: /run/agentplane/workload-trust/ca.pem
reader_services: [spiffe://agentplane/app]
writer_services: [spiffe://agentplane/app]
identity_store: kubernetes
database_max_connections: 8
binding_sweep_interval_seconds: 60
```

```bash
AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE="$PWD/config.yaml" \
AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL="postgresql://user:password@host/policy" \
  bb run //agentplane/policy_controller/cmd:policy-controller
```

The controller owns a PostgreSQL database (`Database.POLICY`; URL from the runtime Secret input above).
Startup runs its embedded Goose migrations ([`internal/identitystore`](internal/identitystore)) before the
manager starts; `--migrate-only` applies them and exits. `identity_store` is required: `kubernetes`
serves every Identity from the Kubernetes API (the database tables are unused); `database` serves
Identities from the `identity` table: UUID UIDs, a record-set `revision` counter bumped in every changing
transaction, deleted Identities kept as tombstones, watches woken by `NOTIFY` and a 5 s recheck
([plan](../plans/identity_ownership.md#phase-4-slices), slice 4.4). No committed manifest sets `database` yet.

It uses the in-cluster config or `KUBECONFIG`. Its ServiceAccount needs to list and watch
PolicySets, PolicyBindings, KubernetesRoleSets, ServiceAccountGrants, ManagedServiceAccounts and
ServiceAccounts, delete PolicyBindings, grants and managed accounts, apply their status, read the
referenced Roles and ClusterRoles, list and watch RoleBindings and ClusterRoleBindings
cluster-wide, and create, patch and delete them where sets grant, with `bind` on each referenced
role. In the accounts namespace alone it also creates and deletes ServiceAccounts, and in the
policy namespace it lists, watches, creates and patches EgressCredentials and PolicySets, narrowed
by an admission policy to managed accounts' use. It
serves metrics on `:8080` and `/healthz`/`/readyz` on `:8081`, and replicas elect a leader by a
Lease in the policy namespace. The orphaned-binding sweep is not leader-elected: every replica runs it every
`binding_sweep_interval_seconds`, and the one holding the `singleton_lease` row (`postgres/lease`) does the work.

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
`writer_services` admits exact service SPIFFE IDs to write methods. Both require
`grpc_tls.client_ca_file`, and a service must be explicitly listed for each role it needs.
`claim_owners` (service ID to `sandbox|session|connection`) and `declaration_services` select the callers of the
[Identity record methods](SPEC.md#policy-resource-watches), which answer `UNIMPLEMENTED` while Kubernetes holds the record.
PolicyService refuses bearer credentials, workload SVIDs and delegation envelopes.
See the [service contract](SPEC.md#policy-resource-watches).
