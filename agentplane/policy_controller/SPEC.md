# Policy Controller

Grants ServiceAccounts access by named, reusable sets, so a person chooses "basic cluster
diagnostics" rather than hundreds of per-namespace RoleBindings. It owns `PolicyBinding` expiry for
every rule type, and reads the Kubernetes rules of PostgreSQL `PolicySet` records,
`ServiceAccountGrant` and `KubernetesRoleSet`.

## Settings

`AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE` must name one readable YAML document matching
[`config.proto`](config.proto). Unknown keys are logged and ignored. Namespace scopes, listener addresses,
component service allowlists come from that file. The PostgreSQL URL is supplied through
`AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL`.
Kubernetes client configuration and telemetry still use their infrastructure environment.
Kubernetes runs when `kubernetes` is set.
Without it, the binary serves the same PostgreSQL
catalog over TLS without a Kubernetes client or reconciliation manager; the policy namespace is
only a catalog scope. Database expiry still runs, but native effects and owner collection require
Kubernetes reconciliation. Sandbox grants, Sandbox revocations and launcher grants require live
Sandbox evidence from EnvironmentService. Kubernetes mode requires `environment_service`; in API-only
mode these checks return `UNAVAILABLE`.

## Expiry

PolicyBinding readers filter expired bindings at their deadline. The Policy Controller removes
expired bindings and reconciles their native effects.

For ServiceAccountGrant the service records expiry in PostgreSQL in a
loop that does not wait for Kubernetes requests. In Kubernetes mode, the leader runs that loop. A successful Delete RPC also records intent to remove the exact UID.
Pending removal reserves the name, excludes the record from new realization, and remains visible
on Get as `removal_requested_at`. The same rules apply to explicit KubernetesRoleSet deletion.
Updates cannot resurrect expired or pending records. Get returns NotFound after the worker has
confirmed removal. A successful Kubernetes delete request can leave a finalizing object; cleanup
requires observed absence. A target outage can therefore leave working RBAC after the expiry or
revocation commits. Work resumes from PostgreSQL on retry, including after leader replacement.
GitOps standing declarations should omit expiry; to recreate a removed record, create a new
Crossplane declaration with a new UID.

## Reference resolution

PolicyService resolves Identity subjects, PolicySets and KubernetesRoleSets in the same
transaction that writes the referring record. A supplied UID must match the live target.
Retrying a keyed create returns the original record. Missing Identities and unknown
UID-only targets reject the write. A missing or empty stored UID grants nothing.

Complete the [migration 20 backfill](README.md#policy-reference-uid-backfill) before
rolling out readers that require pins. A matching ownership label cannot substitute
for an Identity subject UID.

PolicyService stores only the UID of a PolicyBinding's subject Identity and
each ordered PolicySet reference. Creation can resolve names under the writer
lock. Missing targets fail admission. On update, supply the UIDs returned by
PolicyService. Any supplied names must match those UIDs.

ServiceAccountGrants follow the same rules for ordered `roleSetRefs`. Migration
30 removes a name only when it matches the live KubernetesRoleSet UID. Roll
out the UID-aware RBAC reader and Crossplane provider before migration 30.
Migration 31 requires UID-only references on insert and spec changes, while
allowing status updates and revocation of stale grants.
A missing or conflicting pin grants nothing. Repair requires an explicit UID.

PolicyService uses field 5 for ordered references and reserves former fields 2
and 4. Crossplane declarations can still specify names and lookup policy. Follow
the [rollout checks](README.md#retiring-the-old-set-fields) before switching writers
and [check the stored references](README.md#uid-only-policybindings) afterward.

### Where names still matter

PolicyService accepts names in requests. The RPC writer encodes admitted Identity
subjects and ordered set references as `storedPin` values with only a UUID. The
wire types still carry names so admission can validate them and readers can reject
unexpected named pins. A well-formed UID can become stale after a deletion.
Readers skip that reference; a replacement needs a new pin.

| Reference                                                        | Effect of reusing a name                                                                                                                                     |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| PolicySet, KubernetesRoleSet, Identity subject or session target | No access transfers. A stored name invalidates the pin.                                                                                                      |
| Sandbox in an inbox or Environment rule                          | The Sandbox UID must match. A supplied name is an additional constraint.                                                                                     |
| Environment bound Identity                                       | An explicit UID follows that Identity across Environments. A legacy name must also match. `self` compares the current binding to the caller on each request. |
| Inbox tag or `allSandboxes`                                      | Membership is dynamic. A new Sandbox matching the selector is in scope.                                                                                      |
| EgressCredential                                                 | Lookup uses the name and checks the UID. A replacement credential does not match. The referenced Secret is read by name so its contents can rotate.          |
| Native ServiceAccount, Role, ClusterRole and namespace           | Kubernetes RBAC uses names. Recreating an account or role can restore access through an existing binding, even when the KubernetesRoleSet pin is unchanged.  |

For the matching rules see [Environment access](../environments/access/policy.go),
[inbox access](../policy/inboxaccess/policy.go), [session access](../policy/sessionaccess/policy.go)
and [credential resolution](../egress/internal/policy/index.go).

## Grants

- A `PolicyBinding` in the controller's policy namespace grants by existing: creating one allows,
  deleting one takes that back. PolicyService requires one Identity subject on creates,
  updates and launcher grants. It pins that Identity and the selected PolicySets in the
  policy namespace by UID. Existing ServiceAccount bindings remain readable and continue
  to reconcile until deleted or expired.
  An Identity binding selecting no Kubernetes rules reports `KubernetesReady=True`
  with zero native bindings. Selecting Kubernetes rules for an Identity reports
  `SubjectNotServiceAccount`: an identity reaches Kubernetes only by acting as an account a
  `ServiceAccountGrant` provisions.
- A `kubernetes_role_binding` rule binds an existing Role or ClusterRole in each namespace it names;
  `kubernetes_cluster_role_binding` binds an existing ClusterRole cluster-wide. Namespaces are named,
  never selected. Rules never define permissions of their own.
- The API server enforces native RoleBindings and ClusterRoleBindings, which the controller keeps:
  one per binding, role and namespace, with the ServiceAccount as its only subject. Grants are
  additive and independent: revoking one binding never removes what another grants, and a binding
  whose other sets are missing or invalid still grants the rest.
- Every change to a set, a binding or a subject account converges the native bindings: missing ones
  are created, and those no existing binding grants are deleted, including after a rule, namespace or set is removed. So does a change to the native
  bindings themselves: one deleted or edited by hand is restored.
- A recreated ServiceAccount with a previous one's name gets new native bindings; those of the old
  account are deleted, since RBAC matches subjects by name alone.
- The controller claims a missing native binding name with create, then applies its managed labels,
  annotations, subjects and roleRef with server-side apply. Existing bindings are checked uncached;
  their UID and resourceVersion guard the apply against concurrent replacement or edits. It deletes
  stale grants explicitly, including old ServiceAccount UIDs, and replaces a managed binding if its
  immutable roleRef differs. An object at a desired name that does not carry this controller's
  ownership labels and binding identity is a collision; it is never adopted.
- The controller never creates a binding to a role that does not exist; it binds the role once it
  appears. It touches only native bindings carrying its label and its own policy namespace, so
  several Agentplane instances' controllers share a cluster.

New operator grants use `GrantIdentityPolicyBinding`. The legacy `RevokeSandboxPolicyBinding`
method remains available to revoke existing Sandbox-owned grants. `writer_services` lists the exact service SPIFFE IDs allowed to write;
an empty list denies writes. `reader_services` independently lists the exact service SPIFFE IDs
for the policy read methods. Neither role implies the other, and both require the gRPC listener to
verify clients against `rpc.spiffe.ca_file`. Bearers, workload SVIDs and delegation envelopes
are refused. A service certificate proves only its listed service
identity. Revoke requires the Sandbox UID and the
binding's observed UID. The binding must belong to that Sandbox incarnation and name its acting
Identity. Revoke refuses Flux-managed bindings. The delete checks the record UID and revision.

`PolicyService.CreateIdentity`, behind the same writer allowlist, creates an Identity of the
requested name and description in the policy namespace, with no owner: its creator deletes it.
`ALREADY_EXISTS` if the name is taken. A launch creates the Identity, grants it PolicySets, then
creates the environment naming it, as three operations (operator, 2026-11-11).

`PolicyService.GrantIdentityPolicyBinding`, behind the same allowlist, binds known PolicySets to one
exact Identity incarnation. The service checks the live Identity by name and UID in the transaction
that creates the binding, which also records the Identity's foreign key. Deleting an Identity deletes
its owned grants in one transaction. Other bindings referencing the Identity block its deletion.
PolicyBinding responses carry the `identity-uid` label so readers can verify the incarnation while
composing effective grants. They pass through stored Kubernetes owner references.

`RevokeIdentityPolicyBinding` removes an Identity-owned grant, after checking the live Identity UID,
the observed binding UID and revision, its subject and ownership. It refuses Flux-managed records
and records with other owners. Sandbox-owned grants remain revocable through the Sandbox operation.

Both creates take an optional `idempotency_key` of 1 to 200 UTF-8 characters. An identical
retry returns the original live record, even for concurrent requests. Reusing a key with a
different request returns `ALREADY_EXISTS`.

- `CreateIdentity` checks the key across the whole Identity catalog, including tombstones.
  A different name with the same key, a taken name with another key, or a retry after deletion
  returns `ALREADY_EXISTS`.
- `GrantIdentityPolicyBinding` scopes the key to the Identity incarnation. It derives the binding
  name from the Identity name, UID and key. Without a key each call creates a new grant.

Generic `CreatePolicySet` and `CreatePolicyBinding` support optional create keys scoped to the
authenticated service, kind, and name. A matching retry returns the same active record incarnation.
The key survives deletion. A retry for a deleted original or a changed request returns
`ALREADY_EXISTS`. Readers can supply the key to a Get request to recover the UID of their still-live
create after a lost response. Update and Delete take the named record's UID. A stale UID cannot act on
a same-named successor. Policy mutations require the separate `policy_manager_services` role.

## Identity records

The [Identity store](internal/identitystore/identities.go) assigns each Identity a UUID. Deletion
leaves a tombstone. Reusing the name creates a new incarnation. The settings parser logs and
ignores the retired `identity_store` key.

The catalog revision advances in commit order and survives restart. Creates and reads return
the Identity's last change revision. [WatchIdentities](../policy/v1/policy_service.proto)
reports the snapshot revision on `snapshot_complete`, the Identity's revision on `upsert`
and the deletion revision on `removed`. Snapshot chunks have no frame revision. The watch
checks for changes on PostgreSQL notifications and every five seconds to recover missed
notifications. Readiness checks the database and change listener.

The Crossplane provider uses ordinary reader and writer permissions. It keys `CreateIdentity`
by its object's UID and passes the recorded Identity UID to `DeleteIdentity`. The same deletion
checks apply to every authorized writer.

### Identity claims

`claim_owner_kinds` maps exact service SPIFFE IDs to the claim kind they own (`CLAIM_OWNER_KIND_{SANDBOX,SESSION,CONNECTION}`); only
those services may call `RegisterIdentityClaim`, `ReleaseIdentityClaim` and `SyncIdentityClaims`, and a
claim's owner kind is derived from the caller's entry, never from a request field, so an owner can neither
register, release nor sync another kind's claims. It defaults to empty,
which denies the methods.

- `RegisterIdentityClaim{identity_name, identity_uid, claim_key}`: `NOT_FOUND` unless a live Identity has that
  name and UID (a wrong or tombstoned UID is refused), so no claim ever names a deleted incarnation; a repeat
  is OK. It answers the record-set revision and does not bump it. The claim row is written under a shared row
  lock on the Identity, which `DeleteIdentity` takes for update before it reads
  the claims: of a concurrent register and delete exactly one wins.
- `ReleaseIdentityClaim{identity_uid, claim_key}`: idempotent; an unknown claim, or one of a deleted
  Identity, is OK.
- `SyncIdentityClaims`: client-streaming chunks, the one with `last` completing the sync in one transaction;
  a stream that ends without `last` is `INVALID_ARGUMENT` and changes nothing. The caller kind's claims
  registered before the stream was opened (the fence, on the database clock) become exactly the live claims
  sent; claims registered after the fence stay, so an owner opens the stream before it lists its objects.
  Claims naming a dead incarnation are not stored and are returned in `gone`.

### Deleting an Identity

`DeleteIdentity` requires the namespace, name and observed UID. A different live UID returns
`ABORTED`. [The deletion transaction](internal/identitystore/identities.go) checks these
references in order. The first nonempty group returns `FAILED_PRECONDITION` with
`PreconditionFailure` details.

| Blocking reference                                                | Violation type                                      | Subject                                       |
| ----------------------------------------------------------------- | --------------------------------------------------- | --------------------------------------------- |
| Claim on this UID                                                 | `SandboxClaim`, `SessionClaim` or `ConnectionClaim` | Claim key (first 100 ordered by kind and key) |
| Unrevoked workload registration pinned to this UID                | `WorkloadCredential`                                | `namespace/name`                              |
| PolicyBinding referencing this UID that the Identity does not own | `PolicyBinding`                                     | Binding name                                  |

`validate_only` checks the same references without changing the catalog or reserving the result.
On success a real delete removes the Identity's own grants and tombstones the Identity together.
A registration pinned to another UID does not block deletion.

## Kubernetes account intent

PolicyService's Get/Create/Update/Delete methods for ServiceAccountGrant and
KubernetesRoleSet use PostgreSQL only. `reader_services` admits read callers and
`policy_manager_services` admits mutations. Staging only authorizes the Crossplane provider SVID
to manage this catalog. Creates can use a caller-scoped idempotency key; updates and deletion
require the exact record UID. Kubernetes admission and RBAC still authorize each target effect.

A ServiceAccountGrant attaches role sets to a named ServiceAccount in the accounts namespace or a
configured subject namespace. Multiple grants add independently; each names explicit namespaces
and existing roles, and never defines permissions itself. The controller resolves the current
ServiceAccount UID and labels grants by PostgreSQL record UID, subject UID and source.
`KubernetesReady` reports apply errors and missing roles, sets or subjects. Missing roles or sets
do not block the remaining valid ones. A role set pending removal stops contributing to all
grants; its record is retained until the worker completes a grant sweep without outstanding cleanup.

The controller reads existing ServiceAccounts. The [standing account chart](../../cluster/cdk8s/agentplane/kubernetes_accounts.py)
declares the ServiceAccount, EgressCredential, PolicySet and grant independently. Grant expiry
removes the grant's native bindings and leaves the account intact. RBAC matches by name, so a
live grant can bind a replacement ServiceAccount. Deleting an account alone does not revoke
impersonation. Remove its grants and access to its credential when retiring the account.

## Egress credential definitions

`EgressCredential` definitions live in PostgreSQL and are served through PolicyService. A
definition holds only a source reference (a Secret key or a Kubernetes ServiceAccount) and exact
presentation targets; no secret value is part of an API message or database row. The egress proxy
reads them through `WatchEgressCredentials` over its SVID connection. Get and the mutating methods
require a policy manager's SVID. Creation is idempotent per caller and key, and a keyed lookup uses
the authenticated caller, so a retried create never adopts a same-named foreign record. Update
and deletion require the exact record UID, and refuse a record with a managed owner
(`FailedPrecondition`). Never resolve a name collision by copying ownership metadata.

## Workload credentials

Workload registrations live in the controller's PostgreSQL database and are served through
PolicyService. Each keeps the shape of a `WorkloadCredential`. With `kubernetes.workload_issuance` set, the
controller hosts the
[workload-identity issuer](../identity/credentials/README.md) for the registrations of those
namespaces. It is their status's only writer, and the only creator of Certificates for
three-segment workload URIs:

- A record gets a credential ID, the URI `spiffe://agentplane/<namespace>/<name>/<id>` and a
  Secret name in status before its Certificate exists.
- The first binding the controller sees for an ID becomes `status.acceptedBinding`. When
  `spec.binding` later differs from it, cleared or replaced, a fresh ID is minted; nothing else
  rotates an ID.
- A new record of a Sandbox's or with a binding gets `svid-<name>-<id>`. An initially
  ownerless, unbound record gets `svid-<name>` so a standing Deployment can name it. The Secret name
  stays fixed for that credential ID, including its first Pod binding. A later ID rotation always
  gets `svid-<name>-<id>`, including when an accepted binding is cleared.
- `Ready` turns True once the Certificate for the current ID is Ready and its Secret holds the key
  pair. Superseded generations' Certificates are then deleted, and their Secrets once those
  Certificates are gone.
- A Certificate carries its registration's UID in an annotation, not an owner reference, and is
  swept with its Secret once that registration is revoked.

A registration change wakes the leader's issuer at once; `binding_sweep_interval` bounds a
missed wakeup. A store first started on an empty database serves no registrations from earlier
installs: each writer registers its workloads again, under new credential IDs.

## Revocation timing

Expiry takes effect when the controller deletes the `PolicyBinding` or grant, and deletion when it
deletes the native bindings. While it is not running, the shared reader already treats an expired
binding as absent, but its native bindings keep granting: nothing in the API server expires them.

## Status

Each `PolicyBinding` carries a `KubernetesReady` condition, written by the controller while preserving
other readers' conditions. It is `Applied`, or `False` with reason
`SubjectNotWatched`, `SubjectNotServiceAccount` (Kubernetes rules selected for an identity subject), `SubjectMissing`, `RoleMissing`, `PolicySetUnavailable`, `ConflictingExpiry` or `ApplyFailed` and a
message naming what is wrong. Reasons are informational. With it the controller applies
`status.missingRoles`: each Role (with its namespace) or ClusterRole the binding's rules name that does
not exist. It is checked once the subject resolves and holds even when applying the rest fails
(`ApplyFailed`). PolicyService validates sets and bindings on writes; Crossplane declarations also
have CRD admission schemas.

## Policy resource watches

`PolicyService` serves the policy namespace on every controller replica. `WatchPolicyBindings`
observes bindings for one ServiceAccount, one exact Identity UID, or every Identity subject;
`WatchPolicySets` observes PolicySets; `WatchIdentities` observes Identities; `GetIdentity` reads
one Identity from PostgreSQL for a reader whose watch has not yet seen it; and
`ListPolicySetNames` returns one sorted snapshot of the PolicySet names visible to the caller. A
configured reader service may select any explicit ServiceAccount or Identity subject, see every
set and watch or get Identities. A binding watch requires a selector: the service has no implicit account.
An Identity selector compares the binding's stored `identity_uid` foreign key. It never resolves or
falls back to the subject name. The old name selector's field number and JSON name are reserved;
the UID selector uses a new field number so mixed-version clients and servers fail closed during rollout.
Binding responses expose that stored UID as `subject_identity_uid`, separate from the writable
spec. This lets an `every_identity` watch group bindings without attaching one Identity
incarnation's grants to a same-named replacement.
The server revalidates the service certificate at admission, before each stream frame, and while
idle; an expired or refused certificate ends the stream.

Each stream sends snapshot chunks, `snapshot_complete`, then coalesced resource upserts and
UID-fenced removals. A failed watch ends the RPC; a client must mark the data stale and reconnect
for a fresh snapshot. The independent watches do not provide an atomic cross-kind view.
No fixed timer forces healthy clients to reconnect.

Set `include_egress_diagnostics` on `WatchPolicyBindings` to see missing sets, invalid sets and
their parse errors, and the original egress rule positions that still resolve. Each such watch
resolves sets and bindings from the same PostgreSQL snapshot using the proxy's parser. A set-only
change can produce a binding upsert with the same binding resource version. Rule positions refer
to the supplied set UID and generation; compare these before annotating rules from the independent
set watch. Diagnostics are catalog data; they do not check subject liveness, binding expiry,
credentials, or propagation to a proxy.

The database rejects persisted `EgressReady` and `ActionsReady` conditions. The proxy
can watch all bindings. Consumers can probe a proxy to check which grants it has applied.

The Kubernetes Go resource types and their validation markers remain authoritative. Explicit `proto`
field numbers on those types generate the resource protobuf messages at build time. Do not renumber
or reuse a field number. Kubernetes metadata carried by the public policy resource envelope is a
projection; policy specs and status come from the generated schema. PolicySet rules name credential
references; this API neither exposes credential values nor resolves EgressCredential metadata.
