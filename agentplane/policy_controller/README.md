# Policy Controller

PolicyService owns Identity and policy records, including Kubernetes grant intent,
in PostgreSQL. Its leader realizes Kubernetes access as native ServiceAccounts, RoleBindings
and ClusterRoleBindings. See the [API and realization contract](SPEC.md) and the
[staging cutover guide](../../cluster/k8s/agentplane-staging/kubernetes-account-cutover.md).

## PolicyBinding storage follow-up

[Review on #23566](https://github.com/agentydragon/ducktape/pull/23566#issuecomment-7646948321)
raised whether the binding document should remain the source of truth for fields the database
needs to enforce. Today `policy_object` stores `identity_uid` and `identity_owned` in columns.
The expiry sweep uses `binding_expires_at`, which writers derive from the JSON document.

**TODO** Evaluate a binding table with typed subject and expiry fields and a child row per
PolicySet reference keyed by UID. Preserve reference order and distinguish a missing target
from a same-name replacement. Keep free-form condition messages out of the expiry and
authorization queries. Verify upgrade, expiry and deletion behavior before retiring duplicate
JSON fields and the old-writer projection trigger.

## Running

Staging runs it from
[`cluster/cdk8s/agentplane/policy_controller.py`](../../cluster/cdk8s/agentplane/policy_controller.py),
with its YAML settings following [`config.proto`](config.proto). The staging chart
includes Crossplane resources for the GitOps policy catalog. Locally, write `config.yaml`
with the service identities admitted to your PolicyService.

```yaml
policy_namespace: agentplane-staging
kubernetes:
  subject_namespaces: [agentplane-staging]
  accounts_namespace: agentplane-staging-k8s-accounts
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
  bb run //agentplane/policy_controller/cmd:policy-controller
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

### Policy reference UID backfill

Migration 20 fills missing UID pins in PolicyBindings, ServiceAccountGrants and
credential-bearing PolicySet rules. It snapshots the policy catalog under the normal
policy writer lock. It uses the binding's stored Identity foreign key for Identity
subjects. An absent target receives the zero UUID, so later creation under that name
does not confer authority. Existing nonempty pins stay attached to their original record.
The migration updates the catalog revision and wakes policy watches when it changes rows.

Roll out and verify the UID-aware readers and writers **before** deploying a binary that
contains migration 20. Keep referenced policy and credential deletions and reuse paused
through the backfill. An older writer could erase pins on a later update, and an older
reader could follow the reused name. The migration only knows the catalog current at
cutover. It cannot reconstruct an older incarnation from a name-only record.

Check that the Goose history contains version 20 and that the current PolicyService
snapshots carry the expected pins, including the zero UID for intentionally unresolved
references, before resuming those operations. Roll back the serving image to the
UID-aware writer release if necessary and keep migration 20 applied. Returning to a
name-following release requires a reviewed cutover that accounts for any reused names.

### Direct set reference backfill

Deploy migration 22 after migration 21 and after all PolicyService writers emit direct
set references. Migration 22 copies the existing ordered names and pins into
`policySetRefs` and `roleSetRefs` under the policy writer lock. It preserves unknown
fields, stale pins and unresolved zero UUIDs. A missing pin stops the migration.
Investigate the affected record before retrying. Never infer a historical UID from a
current name.

### Retiring the old set fields

Before deploying readers that require direct references, verify migration 22 in
`policy_controller_goose_version`. Every serving and rollback Policy Controller
must write both representations. Run this read-only check against the policy
database. It must return no rows. A query error also blocks rollout.

```sql
WITH records AS (
    SELECT kind, name, object->'spec' AS spec,
           CASE kind WHEN 'PolicyBinding' THEN 'policySet' ELSE 'roleSet' END AS prefix
    FROM policy_object WHERE kind IN ('PolicyBinding', 'ServiceAccountGrant')
), fields AS (
    SELECT kind, name, spec->(prefix || 's') AS names,
           spec->(prefix || 'Uids') AS pins, spec->(prefix || 'Refs') AS refs
    FROM records
)
SELECT kind, name FROM fields
WHERE coalesce(json_array_length(refs), 0) = 0
   OR json_array_length(names) IS DISTINCT FROM json_array_length(refs)
   OR EXISTS (
       SELECT FROM json_array_elements(refs) WITH ORDINALITY AS r(ref, pos)
       WHERE coalesce(ref->>'name', '') = '' OR coalesce(ref->>'uid', '') = ''
          OR ref->>'name' IS DISTINCT FROM names->>(pos::int - 1)
          OR ref->>'uid' IS DISTINCT FROM pins->>(ref->>'name')
   )
   OR EXISTS (
       SELECT FROM json_object_keys(pins) AS p(key)
       WHERE NOT EXISTS (SELECT FROM json_array_elements_text(names) AS n(value) WHERE n.value = p.key)
   );
```

After rollout check PolicyService watch health, reader conditions and realized
RBAC. Roll back to the dual-write release with migration 22 applied if necessary.
A map-only writer can erase direct references on edit. If one ran, repeat the
check and repair affected rows from their recorded pins before proceeding.

Before deploying the direct-only writer, upgrade the app, Crossplane provider,
launcher retry comparison and their rollback images. Verify that readers consume
field 5 alone and that edits and retries preserve exact pins when fields 2 and 4
are absent. Repeat the check above **before** the first direct-only write.
PolicyService reserves fields 2 and 4 and writes only ordered references. Existing
dual-format rows remain readable. Crossplane still accepts names for lookup.

### Removing stored projections

Deploy migration 23 only after every active and rollback writer emits direct
references alone. During mixed deployment, run the migration 22 query with
`WHERE names IS NOT NULL OR pins IS NOT NULL` applied to the input of its
final SELECT, so it checks agreement only on rows still carrying an old field.
Migration 23 validates every direct reference under the writer lock and aborts
the transaction on missing or inconsistent pins. Investigate any such record
using its original grant evidence. Never repair it by looking up the name.

After migration 23 the following query must return no rows. Verify policy
watches advance, reader conditions remain current and realized RBAC is unchanged.
A rollback must still read and write direct references alone; `8eb639d` is the
earliest supported rollback image. A dual writer could restore the old fields after
the migration has already run.

```sql
SELECT kind, name FROM policy_object
WHERE (kind = 'PolicyBinding' AND (
          object->'spec'->'policySets' IS NOT NULL OR object->'spec'->'policySetUids' IS NOT NULL
          OR coalesce(json_array_length(object->'spec'->'policySetRefs'), 0) = 0))
   OR (kind = 'ServiceAccountGrant' AND (
          object->'spec'->'roleSets' IS NOT NULL OR object->'spec'->'roleSetUids' IS NOT NULL
          OR coalesce(json_array_length(object->'spec'->'roleSetRefs'), 0) = 0));
```

### UID-only PolicyBindings

After the Crossplane provider reconciles, check the stored bindings in the policy
database. The query counts each binding once per column, even when it references
several sets. A binding can have both live and missing targets.

```sql
WITH bindings AS (
    SELECT p.identity_owned, EXISTS (
               SELECT 1 FROM policy_create_key k
               WHERE k.kind = p.kind AND k.record_uid = p.uid
                 AND k.key LIKE 'crossplane-provider-agentplane/%'
           ) AS crossplane,
           p.object #> '{spec,subject,identity}' AS subject,
           p.object #> '{spec,policySetRefs}' AS refs
    FROM policy_object p WHERE p.kind = 'PolicyBinding'
)
SELECT crossplane, identity_owned, count(*) AS bindings,
       count(*) FILTER (WHERE subject->>'name' <> '') AS named_subjects,
       count(*) FILTER (WHERE EXISTS (
           SELECT 1 FROM json_array_elements(refs) r
           JOIN policy_object s ON s.kind = 'PolicySet' AND s.uid::text = r->>'uid'
           WHERE r->>'name' = s.name
       )) AS named_live_sets,
       count(*) FILTER (WHERE EXISTS (
           SELECT 1 FROM json_array_elements(refs) r
           WHERE NOT EXISTS (
               SELECT 1 FROM policy_object s
               WHERE s.kind = 'PolicySet' AND s.uid::text = r->>'uid'
                 AND (coalesce(r->>'name', '') = '' OR r->>'name' = s.name)
           )
       )) AS missing_or_mismatched_sets,
       count(*) FILTER (WHERE
           coalesce(subject->>'uid', '') IN ('', '00000000-0000-0000-0000-000000000000')
           OR coalesce(json_array_length(refs), 0) = 0
           OR EXISTS (
               SELECT 1 FROM json_array_elements(refs) r
               WHERE coalesce(r->>'uid', '') IN ('', '00000000-0000-0000-0000-000000000000')
           )
       ) AS missing_or_zero_pins
FROM bindings GROUP BY crossplane, identity_owned ORDER BY crossplane, identity_owned;
```

For Identity-owned grants, track `named_subjects` and `named_live_sets`.
Missing references can keep their original names and UIDs while live siblings
still grant access. Verify both names and UIDs before removing any name:
a mismatched pair currently grants nothing.

`crossplane` identifies the original creator. Match the declaration's
`status.atProvider.uid` to the binding record UID and check `Synced` before
attributing a record to an active manager. Reconciled `Always` references
should be UID-only. Named `IfNotPresent` references may retain names to
preserve their original pins. ServiceAccount subjects lack Identity pins.

#### Pin a timed Crossplane declaration

For a standalone, unlabelled, timed PolicyBinding using the default
`IfNotPresent` policy, [pin_timed_binding.sql](pin_timed_binding.sql) generates
a JSON Patch from the existing pins. Use a read-only connection to the policy
database for the same cluster. From this directory, with `namespace` and
`binding` set:

```bash
declaration=$(kubectl -n "$namespace" get policybindings.agentplane.m.allegedly.works "$binding" -o json)
patch=$(psql -XAtq -v ON_ERROR_STOP=1 -v declaration="$declaration" -f pin_timed_binding.sql)
```

An empty result means skip. The query requires a synced declaration, matching
create key, record UID, expiry, subject and ordered set list. Each name must
still match its pinned UID. It skips explicit set pins and resolution overrides.
For GitOps declarations, edit the source instead.

Review the patch and use a server dry run before applying it:

```bash
kubectl -n "$namespace" patch policybindings.agentplane.m.allegedly.works "$binding" --type=json -p "$patch" --dry-run=server -o yaml
```

To apply the reviewed patch, repeat without `--dry-run=server`. It tests the
declaration UID and resource version. Regenerate after any concurrent change.
Verify that `Synced` is true after reconciliation and that the same stored
binding now has UID-only references and the original expiry.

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
