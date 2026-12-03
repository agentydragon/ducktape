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
PolicyService refuses bearer credentials, workload SVIDs and delegation envelopes.
See the [service contract](SPEC.md#policy-resource-watches).

### Watch recheck interval

`watch_recheck_interval_seconds` sets the fallback re-read interval for Identity and policy
resource watches, from 1 to 3600 seconds. It also controls the periodic authentication check on
an idle PolicyService watch. A database notification still wakes the watch as soon as it arrives.
The interval affects recovery from a missed notification on an open watch. Egress binding expiry
uses the binding's own `expiresAt`, and egress behavior during a PolicyService partition is a
separate policy decision.

When the field is absent, PolicyService keeps the existing five-second interval. The settings
authoring schema emits the field only when supplied explicitly. Keep it omitted during rollout
until all Policy Controller replicas run a binary that accepts it. Remove the field before
rolling back to an older binary, whose strict decoder rejects unknown settings.
