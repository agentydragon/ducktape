# Policy Controller

PolicyService owns Identity and policy records, including Kubernetes account and grant intent,
in PostgreSQL. Its leader realizes Kubernetes access as native ServiceAccounts, RoleBindings
and ClusterRoleBindings. See the [API and realization contract](SPEC.md) and the
[staging cutover guide](../../cluster/k8s/agentplane-staging/kubernetes-account-cutover.md).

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
database_max_connections: 8
binding_sweep_interval_seconds: 60
```

```bash
AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE="$PWD/config.yaml" \
AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL="postgresql://user:password@host/policy" \
  bb run //agentplane/policy_controller/cmd:policy-controller
```

The controller owns a PostgreSQL database (`Database.POLICY`; URL from the runtime Secret input above).
Startup runs embedded Goose migrations before serving requests. The `--migrate-only`
invocation applies the same migrations and exits. The policy schema starts with an empty catalog.
Existing Identity rows, their keys and claims use the same database and tables. Both kinds can be
read through PolicyService before any policies are created.

The Policy Controller watches ServiceAccounts, roles and native bindings for PolicyBinding
reconciliation. It reconciles Kubernetes account intent from PostgreSQL notifications and a
periodic sweep, using uncached target reads to confirm cleanup. Only the leader writes native
effects. Watch RPCs run on every replica and read PostgreSQL snapshots.
Metrics are served on `:8080`. Health and readiness are served on `:8081`.

The same binary serves `PolicyService` over verified TLS on `:8083`. The App verifies the
Policy Controller server SVID. Its read watches run on every replica independently of reconciliation
leader election. `reader_services` admits exact service SPIFFE IDs to read methods;
`writer_services` admits callers to grant and Identity writes. `policy_manager_services`
admits callers to create catalog records and to update or delete them by name and record UID.
Each list requires `grpc_tls.client_ca_file`.
`claim_owners` (service ID to `sandbox|session|connection`) selects the callers of the
[claim methods](SPEC.md#policy-resource-watches).
Sandbox grants, launcher grants and the Sandbox Controller's registrations check the live Sandbox
through EnvironmentService when `environment_service` names it (`target`, `request_timeout_s`, and `tls`
presenting the Policy Controller SVID to Environments). Without it, Kubernetes mode reads the Sandbox custom
resource; that fallback goes once staging sets `environment_service`.
PolicyService refuses bearer credentials, workload SVIDs and delegation envelopes.
See the [service contract](SPEC.md#policy-resource-watches).

### Running the catalog without Kubernetes

Set `kubernetes_enabled: false` in the settings above and omit `subject_namespaces`,
`accounts_namespace`, `workload_issuer` and `workload_namespaces`. Keep `policy_namespace`
as the catalog scope; it need not exist in a cluster. The same binary serves Identity and
policy CRUD and watches using PostgreSQL and the same TLS and caller allowlists. No kubeconfig,
Kubernetes API server, manager or leader-election Lease is needed. Timed bindings are still
withdrawn when they expire.

Kubernetes reconciliation is enabled by default. In API-only mode, the service does not
check Kubernetes owners or realize or clean up native effects. Use this mode for a catalog
that does not rely on those effects or owners. RPCs that must verify a live Sandbox (including
launcher grants) return `UNAVAILABLE` unless `environment_service` is set.
