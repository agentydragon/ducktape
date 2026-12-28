# Policy Controller

PolicyService stores Identities and policy records in PostgreSQL. To grant
[Kubernetes access](SPEC.md#kubernetes-access), bind an Identity to a PolicySet
that permits use of a GitOps-managed account. [GitOps owns the account and
its RBAC](../../cluster/docs/agent_rbac.md#kubernetes-accounts).

## Layout

The service is `cmd/`, `internal/` and `config.proto`, with its test fixtures under `testing/`.
The other directories are PolicyService's API and the client libraries other services use:

- `api/`: the PolicyService API, and the PolicySet and PolicyBinding messages (`policy_types.proto`) that API, the
  store and the Crossplane provider share.
- `client/`: the libraries other services link.
  - `identitycache/`: a watched view of Identities for name lookups.
  - `identityclaims/`: claims that keep an Identity from being deleted while something uses it.
  - `reader/`, `resolution/`: binding lookups by Subject and resolution of the PolicySets a binding names.
  - `inboxaccess/`, `sessionaccess/`: Session inbox and Session permission checks.
- `workloadclient/policyservice/`: resolution of workload certificates through PolicyService.

## ActionPolicy typed-list rollout

The typed `ActionPolicy` list fields are being introduced in reader-first stages. The current stage adds read support
for `actionsV2` and `entitiesV2`; existing writers and the persisted legacy shape stay unchanged. See the
[rollout contract](typed_action_policy_migration.md) before changing a writer, CRD, JSON fixture, or stored record.

## PolicyBinding storage follow-up

[Binding records](internal/identitystore/records/records.proto) live in
`policy_object.record`. Writers project `identity_uid`, `identity_owned` and
`binding_expires_at` into columns and check binding pins in Go.
[Storage discussion](https://github.com/agentydragon/ducktape/pull/23566#issuecomment-7646948321)

**TODO** Evaluate a binding table with typed subject and expiry fields and a child row per
PolicySet reference keyed by UID. Preserve reference order and distinguish a missing target
from a same-name replacement. Keep free-form condition messages out of the expiry and
authorization queries. Verify upgrade, expiry and deletion behavior before moving fields out of
`record`.

## Running

The [staging chart](../../cluster/cdk8s/agentplane/policy_controller.py)
configures Kubernetes mode. For a local API-only catalog, write
`config.yaml` with your service identities and TLS paths
([schema](config.proto)).

```yaml
policy_namespace: agentplane-staging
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

Startup applies embedded Goose migrations to the Policy Controller database
(`Database.POLICY`). Use `--migrate-only` to exit before serving.
Every replica serves PolicyService over verified TLS and reads watch
snapshots from PostgreSQL. Metrics default to `:8080`, probes to `:8081`.

Use exact service SPIFFE IDs for `reader_services`, `writer_services`,
`policy_manager_services` and [`claim_owner_kinds`](SPEC.md#identity-claims). See the [watch](SPEC.md#policy-resource-watches)
and [grant contracts](SPEC.md#grants) for caller authority.

### Running the catalog without Kubernetes

Omit `kubernetes` as above. The policy namespace scopes the catalog.
Reads, writes, watches and timed expiry need no cluster. RPCs requiring
a live Sandbox return `UNAVAILABLE` without EnvironmentService.

### Kubernetes mode

Configure `kubernetes.environment_service` for Sandbox checks. The
[leader](cmd/main.go) runs [Sandbox owner cleanup](internal/controller/database.go)
and optional workload credential issuance. Its [namespaced permissions](../../cluster/cdk8s/agentplane/policy_controller_rbac.py)
cover leader election, events and, when configured, workload Certificates
and Secret cleanup. [RBAC tests](../../cluster/cdk8s/agentplane/test_policy_controller_rbac.py)
guard against granting it ServiceAccount access or role binding authority.
