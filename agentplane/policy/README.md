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
  - `sessionaccess/`: Session permission checks, including inbox sends.
- `workloadclient/policyservice/`: resolution of workload certificates through PolicyService.

## ActionPolicy lists

Each `actions` entry contains `names`, and each Home Assistant `entities` entry contains `services`.
These are ordered lists of strings. Caller-identity grants omit both maps. The typed maps keep protobuf
field 14 on ActionPolicy and field 2 on EntityControl. The retired array tags remain reserved.

## Policy record storage

PolicyService reads its records from a table per kind ([schema](migrations/00049_policy_tables.sql)):
`policy_set` and `egress_credential` keep the spec as binary protobuf; `policy_binding` keeps subject, expiry and
keyed grant as columns, with a `policy_binding_set` row per PolicySet reference in order and a
`policy_binding_condition` row per reader condition. Binding times are stored at PostgreSQL's microsecond precision.
Names are unique per table, and a binding's Identity and the PolicySets it names must exist
([keys](migrations/00052_policy_table_keys.sql), [set key](migrations/00054_policy_binding_set_key.sql)).
A binding's labels are not stored: an Identity-owned binding reads with its owner's UID label.

Writes check the per-kind tables. Every write also fills the older `policy_object`, whose `record` column holds the
[record](internal/identitystore/records/records.proto), because the previous image checks it on every write. Nothing
checks what this image writes there, so it may go stale. Only migrations 50, 51 and 53 read it.
[Storage discussion](https://github.com/agentydragon/ducktape/pull/23566#issuecomment-7646948321)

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
a live Environment return `UNAVAILABLE` without EnvironmentService.

### Kubernetes mode

Configure `kubernetes.environment_service` for Environment checks. The
[leader](cmd/main.go) runs optional workload credential issuance. Its [namespaced permissions](../../cluster/cdk8s/agentplane/policy_controller_rbac.py)
cover leader election, events and, when configured, workload Certificates
and Secret cleanup. [RBAC tests](../../cluster/cdk8s/agentplane/test_policy_controller_rbac.py)
guard against granting it ServiceAccount access or role binding authority.
