# Policy Controller

PolicyService owns Identity and policy records, including Kubernetes grant intent,
in PostgreSQL. Its leader realizes Kubernetes access as native ServiceAccounts, RoleBindings
and ClusterRoleBindings. See the [API and realization contract](SPEC.md) and the
[staging cutover guide](../../cluster/k8s/agentplane-staging/kubernetes-account-cutover.md).

## Layout

The service is `cmd/`, `internal/` and `config.proto`, with its test fixtures under `testing/`.
The other directories are PolicyService's API and the client libraries other services use:

- `v1/`: the PolicyService API. `api/resourcev1/`: the PolicySet and PolicyBinding messages that API, the store and the
  Crossplane provider share.
- `identitycache/`: a watched view of Identities for name lookups.
- `identityclaims/`: claims that keep an Identity from being deleted while something uses it.
- `reader/`, `resolution/`: binding lookups by Subject and resolution of the PolicySets a binding names.
- `inboxaccess/`, `sessionaccess/`: Session inbox and Session permission checks.
- `workloadclient/policyservice/`: resolution of workload certificates through PolicyService.

## PolicyBinding storage follow-up

[Review on #23566](https://github.com/agentydragon/ducktape/pull/23566#issuecomment-7646948321)
raised whether the binding document should remain the source of truth for fields the database
needs to enforce. `policy_object` stores each record in `record`, an
`identitystore/records/records.proto` message. Writers project `identity_uid`, `identity_owned` and
`binding_expires_at` into columns and check binding pins in Go before a write. Goose 40 stops writing
the Kubernetes-object JSON in `object`; a later migration drops the column once no replica writes it.

**TODO** Evaluate a binding table with typed subject and expiry fields and a child row per
PolicySet reference keyed by UID. Preserve reference order and distinguish a missing target
from a same-name replacement. Keep free-form condition messages out of the expiry and
authorization queries. Verify upgrade, expiry and deletion behavior before moving fields out of
`record`.

## Running

Staging runs it from
[`cluster/cdk8s/agentplane/policy_controller.py`](../../cluster/cdk8s/agentplane/policy_controller.py),
with its YAML settings following [`config.proto`](config.proto). The staging chart
includes Crossplane resources for the GitOps policy catalog. Locally, write `config.yaml`
with the service identities admitted to your PolicyService.

```yaml
policy_namespace: agentplane-staging
kubernetes:
  environment_service: { ... } # see EnvironmentServicePeer in config.proto
rpc:
  listen_address: "0.0.0.0:8083"
  tls:
    cert_file: /run/agentplane/workload-tls/tls.crt
    key_file: /run/agentplane/workload-tls/tls.key
  spiffe:
    ca_file: /run/agentplane/workload-trust/ca.pem
reader_services: [spiffe://agentplane/app, spiffe://agentplane/crossplane-provider-agentplane]
writer_services: [spiffe://agentplane/app]
policy_manager_services: [spiffe://agentplane/crossplane-provider-agentplane]
database_max_connections: 8
binding_sweep_interval: 60s
```

```bash
AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE="$PWD/config.yaml" \
AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL="postgresql://user:password@host/policy" \
  bb run //agentplane/policy/cmd:policy-controller
```

The controller owns a PostgreSQL database (`Database.POLICY`; URL from the runtime Secret input above).
Startup runs embedded Goose migrations before serving requests. The `--migrate-only`
invocation applies the same migrations and exits. The policy schema starts with an empty catalog.
Existing Identity rows, their keys and claims use the same database and tables. Both kinds can be
read through PolicyService before any policies are created.

The Policy Controller watches ServiceAccounts, roles and native bindings for PolicyBinding
reconciliation. It reconciles Kubernetes grant intent from PostgreSQL notifications and a
periodic sweep, using uncached target reads to confirm cleanup. Only the leader writes native
effects. Watch RPCs run on every replica and read PostgreSQL snapshots.
Metrics are served on `:8080`. Health and readiness are served on `:8081`.

The same binary serves `PolicyService` over verified TLS on `:8083`. The App verifies the
Policy Controller server SVID. Its read watches run on every replica independently of reconciliation
leader election. `reader_services` admits exact service SPIFFE IDs to read methods;
`writer_services` admits callers to grant and Identity writes. `policy_manager_services`
admits callers to create catalog records and to update or delete them by name and record UID.
`claim_owner_kinds` (service ID to `CLAIM_OWNER_KIND_{SANDBOX,SESSION,CONNECTION}`) selects the callers of the
[claim methods](SPEC.md#policy-resource-watches).
Sandbox grants, launcher grants and the Sandbox Controller's registrations check the live Sandbox
through EnvironmentService (`target`, `request_timeout`, and `tls` presenting the Policy Controller
SVID to Environments). Kubernetes mode requires `environment_service`. In API-only mode, Sandbox
checks return `UNAVAILABLE` if it is not configured.
PolicyService refuses bearer credentials, workload SVIDs and delegation envelopes.
See the [service contract](SPEC.md#policy-resource-watches).

### Running the catalog without Kubernetes

Omit `kubernetes` from the settings above. Keep `policy_namespace`
as the catalog scope; it need not exist in a cluster. The same binary serves Identity and
policy CRUD and watches using PostgreSQL and the same TLS and caller allowlists. No kubeconfig,
Kubernetes API server, manager or leader-election Lease is needed. Timed bindings are still
withdrawn when they expire.

In API-only mode, the service does not
check Kubernetes owners or realize or clean up native effects. Use this mode for a catalog
that does not rely on those effects or owners. RPCs that must verify a live Sandbox (including
launcher grants) return `UNAVAILABLE`: EnvironmentService is configured only in `kubernetes`.
