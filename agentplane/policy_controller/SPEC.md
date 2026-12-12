# Policy Controller

Grants ServiceAccounts access by named, reusable sets, so a person chooses "basic cluster
diagnostics" rather than hundreds of per-namespace RoleBindings. It owns `PolicyBinding` expiry for
every rule type, and reads the Kubernetes rules of PostgreSQL `PolicySet` records,
`ServiceAccountGrant` and
`KubernetesRoleSet`, and of `ManagedServiceAccount`.

## Settings

`AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE` must name one readable YAML document matching
[`settings.py`](settings.py). Unknown keys are rejected. Namespace scopes, listener addresses,
component service allowlists come from that file. The PostgreSQL URL is supplied through
`AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL`.
Kubernetes client configuration and telemetry still use their infrastructure environment.
Kubernetes runs by default. With `kubernetes_enabled: false`, the binary serves the same PostgreSQL
catalog over TLS without a Kubernetes client or reconciliation manager; the policy namespace is
only a catalog scope. Database expiry still runs, but native effects and owner collection require
Kubernetes reconciliation. Sandbox grants, Sandbox revocations and launcher grants require live
Sandbox evidence from EnvironmentService. Kubernetes mode requires `environment_service`; in API-only
mode these checks return `UNAVAILABLE` if it is not configured.

## Expiry

PolicyBinding readers filter expired bindings at their deadline. The Policy Controller removes
expired bindings and reconciles their native effects.

For ManagedServiceAccount and ServiceAccountGrant the service records expiry in PostgreSQL in a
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
An edit that omits a UID preserves the existing pin for that name. To adopt a replacement,
submit its UID explicitly. Retrying a keyed create returns the original record.

A missing Identity rejects the write. A missing set gets the all-zero UUID and grants
nothing, even if a set later appears under that name. This differs from an absent UID
on a legacy record, which readers temporarily resolve by name.

Deploy readers before writers. Pause target deletion and name reuse during the overlap.
Once all old writers have drained, backfill legacy records and verify that no references
lack UIDs. Then remove name-only resolution and redundant stored names in follow-up
changes. Names remain useful for input and display.

## Grants

- A `PolicyBinding` in the controller's policy namespace grants by existing: creating one allows,
  deleting one takes that back. It names one ServiceAccount, which must live in one of
  the controller's subject namespaces, or one `Identity`, and `PolicySet` names in its own
  namespace. An Identity binding selecting no Kubernetes rules reports `KubernetesReady=True`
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
verify clients with `grpc_tls.client_ca_file`. Bearers, workload SVIDs and delegation envelopes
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

Both creates take an optional `idempotency_key` of 1 to 200 characters of UTF-8 (AIP-155). Without
one, behavior is as above. With one, an identical retry answers with the original result: the same
Identity incarnation, or the same binding. The key reused for a different request is
`ALREADY_EXISTS`, as is a key whose object is being deleted, which is never adopted. A
CreateIdentity key is scoped by the Identity name; an Identity of that name the key did not create
is `ALREADY_EXISTS` too. A grant key is scoped by the Identity incarnation: its binding is named
after the Identity with a suffix derived from the Identity UID and the key, so a retry meets the
first call's live binding and reuses that grant.

Generic `CreatePolicySet` and `CreatePolicyBinding` support optional create keys scoped to the
authenticated service, kind, and name. A matching retry returns the same active record incarnation.
The key survives deletion. A retry for a deleted original or a changed request returns
`ALREADY_EXISTS`. Readers can supply the key to a Get request to recover the UID of their still-live
create after a lost response. Update and Delete take the named record's UID. A stale UID cannot act on
a same-named successor. Policy mutations require the separate `policy_manager_services` role.

**Identity record store.** Identities live in the Policy Controller's PostgreSQL database for policy writes and
transactional deletion. The single-valued `identity_store` setting never selected a backend and has been removed from
the authoring model, rendered configuration and parser. During the rollout, the compatible parser first accepted
either the existing `database` setting or omission and rejected other values. The chart, staging config, fixtures and
authoring model then stopped emitting it; the parser field was removed only after that config reached every replica
and all old config had been replaced. Strict known-field decoding now rejects a stale `identity_store` key. An Identity's
UID is a UUID assigned at creation. The record set has one `revision`, a counter bumped inside every
transaction that changes it (so it follows commit order and survives a restart); each Identity carries the
revision of its last change as `Identity.revision`, `CreateIdentityResponse`
returns it, and `WatchIdentitiesResponse.revision` is the snapshot's revision on `snapshot_complete`, the
Identity's on `upsert`, and the deletion's on `removed` (absent on `snapshot` chunks). A deleted Identity stays
as a tombstone, and its name may be created again. `WatchIdentities` re-reads on a database `NOTIFY` and every 5 s, so a lost `NOTIFY` delays a frame by
at most one tick. Readiness includes the database and its change listener. `CreateIdentity` with an
`idempotency_key` is a unique key plus a request digest: the same key and request returns the first
Identity (even from a concurrent retry), the same key with another request is `ALREADY_EXISTS`, and a key
whose Identity was deleted is `ALREADY_EXISTS` too.

The Crossplane Identity provider has no RPC of its own: it is listed in `reader_services` and `writer_services` and uses
`GetIdentity`, `CreateIdentity` (keyed by its object's UID) and `DeleteIdentity` (with the UID it recorded). No record is
protected from any caller with `DeleteIdentity`.

**Identity claims.**
`claim_owners` maps exact service SPIFFE IDs to the claim kind they own (`sandbox|session|connection`); only
those services may call `RegisterIdentityClaim`, `ReleaseIdentityClaim` and `SyncIdentityClaims`, and a
claim's owner kind is derived from the caller's entry, never from a request field, so an owner can neither
register, release nor sync another kind's claims. It requires `grpc_tls.client_ca_file` and defaults to empty,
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
- `DeleteIdentity` (also `validate_only`, with the same refusal and no change) fails `FAILED_PRECONDITION` while any claim exists, in the one transaction that
  would tombstone the row, with one `PreconditionFailure` violation per claim: `type` `SandboxClaim`,
  `SessionClaim` or `ConnectionClaim`, `subject` the claim key (at most 100, in kind and key order).
  The checks of PolicyBindings and WorkloadCredentials below are not claims: they run first, stay advisory
  (a reference created concurrently is not fenced).

`PolicyService.DeleteIdentity`, behind the same writer allowlist, deletes one Identity by name and
observed UID, then deletes the PolicyBindings it owns in the same database transaction. It refuses an Identity
named by a PolicyBinding whose `identity-uid` label does not match its UID: such a binding names a
subject by name only, so it would grant a later Identity of the same name. It also refuses while a
`WorkloadCredential` in a
namespace the workload-identity issuer serves has an Identity subject with the same name and either no UID or the
current UID, since that workload acts as it. A credential pinned to a different UID does not block deletion.
That refusal is `FAILED_PRECONDITION` with a `PreconditionFailure` violation per binding
(type `PolicyBinding`, subject its name) and per credential (type `WorkloadCredential`, subject
`namespace/name`). The check is advisory; a reference created between the read and the delete is
not fenced.

## Kubernetes account intent

PolicyService's Get/Create/Update/Delete methods for ManagedServiceAccount, ServiceAccountGrant and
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

A ManagedServiceAccount creates a ServiceAccount in the accounts namespace and records its UID.
The worker also keeps an EgressCredential and a PolicySet named `k8s-account-<name>`. The
credential uses the Kubernetes ServiceAccount source and a Bearer token target; the set has one
cluster-internal egress rule for the local API server. Existing PolicyBindings can grant use of
that set. The native effects are explicitly reconciled by the worker, without a Kubernetes
ownerReference to database intent. A validating admission policy limits the controller's credential
writes and prevents taking over a static or foreign credential. The worker never adopts a
same-named ServiceAccount, EgressCredential or PolicySet belonging to another owner.

On removal the worker withdraws the PolicySet and deletes the credential, ServiceAccount and
controller-owned native bindings for that account incarnation. Revocation needs to remove the
bindings: RBAC matches by name and impersonation does not require a ServiceAccount object.
Per-grant cleanup is independent: a name-based ServiceAccountGrant can bind a later account of
the same name if it still expresses active intent. No legacy owner references or UIDs are imported.

## Workload credentials

Workload registrations live in the controller's PostgreSQL database and are served through
PolicyService. Each keeps the shape of a `WorkloadCredential`. With `workload_issuer` and
`workload_namespaces` set, the controller hosts the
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

A registration change wakes the leader's issuer at once; `binding_sweep_interval_seconds` bounds a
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
