# Policy Controller

Grants ServiceAccounts access by named, reusable sets, so a person chooses "basic cluster
diagnostics" rather than hundreds of per-namespace RoleBindings. It owns `PolicyBinding` expiry for
every rule type, and is the reader of the Kubernetes rule types of `PolicySet`
(`agentplane/crds/manifests/crd-policysets.yaml`), of `ServiceAccountGrant` and
`KubernetesRoleSet`, and of `ManagedServiceAccount`.

## Settings

`AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE` must name one readable YAML document matching
[`settings.py`](settings.py). Unknown keys are rejected. Namespace scopes, listener addresses,
component service reader/writer allowlists come only from that file; generic environment
overrides are not supported. This service has no service-specific runtime Secret settings.
Kubernetes client configuration and telemetry still use their infrastructure environment.

## Expiry

The controller deletes a `PolicyBinding`, `ServiceAccountGrant` or `ManagedServiceAccount` once
its `expiresAt` passes, and is the only deleter. The pass that deletes one also treats it as gone,
removing what it kept in the same pass. Until it is deleted, an expired object is absent to
readers too: the shared reader (`agentplane/policy/reader`) skips a `PolicyBinding` past its
`expiresAt` and tells its watchers at that instant, so a controller outage does not extend a
grant. Liveness is derived from `expiresAt` in that one reader; individual services never carry
expiry logic of their own. These three kinds are the only ones with an expiry. An object that a GitOps tool owns must not set `expiresAt`, or the tool recreates it.

An owner's clock is the only clock. A binding or grant that a `ManagedServiceAccount` owns goes with
the account and must not set its own `expiresAt`. Admission cannot see ownerReferences, so the
controller checks this instead. Such an object reports `KubernetesReady` `False` with reason
`ConflictingExpiry`, keeps no native bindings and is not expired until the conflict is removed.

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

`PolicyService.GrantSandboxPolicyBinding` and `RevokeSandboxPolicyBinding` are the operator write
boundary. `writer_services` lists the exact service SPIFFE IDs allowed to write;
an empty list denies writes. `reader_services` independently lists the exact service SPIFFE IDs
for the policy read methods. Neither role implies the other, and both require the gRPC listener to
verify clients with `grpc_tls.client_ca_file`. Bearers, workload SVIDs and delegation envelopes
are refused. A service certificate proves only its listed service
identity; it does not prove a Kubernetes account, UID, or Pod. Grant requires the exact live Sandbox
UID, its controller-owned ServiceAccount, and existing unique PolicySet names. It stores the Sandbox
UID in a non-controller owner reference. Revoke requires the caller's Sandbox UID and observed
PolicyBinding UID, deletes only a binding carrying that non-controller owner reference to this
Sandbox incarnation (an Identity-owned or ownerless binding is refused), refuses Flux and
Sandbox-controller ownership, and deletes with both Kubernetes UID and resourceVersion
preconditions.

`PolicyService.CreateIdentity`, behind the same writer allowlist, creates an Identity of the
requested name and description in the policy namespace, with no owner: its creator deletes it.
`ALREADY_EXISTS` if the name is taken. A launch creates the Identity, grants it PolicySets, then
creates the environment naming it, as three operations (operator, 2026-11-11).

`PolicyService.GrantIdentityPolicyBinding`, behind the same allowlist, binds known PolicySets to one
exact Identity incarnation (name and UID, `NOT_FOUND` for another or a deleting one). The binding's
subject is the Identity and it carries the label `agentplane.allegedly.works/identity-uid: <Identity UID>`
(no ownerReference), so `DeleteIdentity` does not count it and deletes it after removing the Identity;
a later Identity of the same name inherits none of its grants. A sweeper on the replica holding its PostgreSQL lease deletes
labeled bindings whose UID names no live Identity, which repairs a crash between the delete and the
cascade and a grant that raced the delete. `PolicyBinding.owner_references` on the wire still carries an
Identity reference, synthesized from the label. The shared policy reader checks the Identity owner UID
as well as the caller UID, so this remains true until the sweeper runs and when another owner retains
the binding. Bindings created before the label carry an Identity ownerReference instead and are treated
alike; Kubernetes garbage collection removes them. A declarative binding without an Identity owner
continues to follow its subject name.

Both creates take an optional `idempotency_key` of 1 to 200 characters of UTF-8 (AIP-155). Without
one, behavior is as above. With one, an identical retry answers with the original result: the same
Identity incarnation, or the same binding. The key reused for a different request is
`ALREADY_EXISTS`, as is a key whose object is being deleted, which is never adopted. A
CreateIdentity key is scoped by the Identity name; an Identity of that name the key did not create
is `ALREADY_EXISTS` too. A grant key is scoped by the Identity incarnation: its binding is named
after the Identity with a suffix derived from the Identity UID and the key, so a retry meets the
first call's binding and never creates a second. While Identities and PolicyBindings are custom
resources, the created object records the key and a SHA-256 digest of the rest of the request in
the `agentplane.allegedly.works/{idempotency-key,request-digest}` annotations, which PolicyService
owns; a retry that meets an existing object compares them. In the database store the
key is a unique key and the digest a column.

**Identity record store.** `identity_store: kubernetes` keeps the record in `Identity` custom resources.
`identity_store: database` keeps it in the Policy Controller's PostgreSQL database (no committed manifest
selects it yet); the Identity RPCs behave the same unless this section says otherwise. A database Identity's
UID is a UUID assigned at creation. The record set has one `revision`, a counter bumped inside every
transaction that changes it (so it follows commit order and survives a restart); each Identity carries the
revision of its last change as `Identity.revision`, `CreateIdentityResponse`/`DeclareIdentityResponse`
return it, and `WatchIdentitiesResponse.revision` is the snapshot's revision on `snapshot_complete`, the
Identity's on `upsert`, and the deletion's on `removed` (absent on `snapshot` chunks; the fields stay unset
while Kubernetes holds the record). A deleted Identity stays as a tombstone, and its name may be created
again. `WatchIdentities` re-reads on a database `NOTIFY` and every 5 s, so a lost `NOTIFY` delays a frame by
at most one tick. Readiness includes the database and its change listener. `CreateIdentity` with an
`idempotency_key` is a unique key plus a request digest: the same key and request returns the first
Identity (even from a concurrent retry), the same key with another request is `ALREADY_EXISTS`, and a key
whose Identity was deleted is `ALREADY_EXISTS` too.

`DeclareIdentity` (database store only; `UNIMPLEMENTED` while Kubernetes holds the record) creates the
Identity with `declared` set and the declaration key, or updates the description of an Identity of that
name carrying the same declaration key. An Identity with another declaration key, or one created through
`CreateIdentity`, is `FAILED_PRECONDITION`: a declaration never takes a record over. `DeleteIdentity`
refuses a declared Identity (`FAILED_PRECONDITION`). `WithdrawDeclaredIdentity{name, uid, declaration}`
deletes the declared Identity (a tombstone, a revision bump) and its owned PolicyBindings when the UID and
declaration key match; another UID or key is `FAILED_PRECONDITION`, an absent Identity answers with no
revision. While claims exist it is refused the same way as `DeleteIdentity` (below) and leaves the record.
It does not run `DeleteIdentity`'s checks of PolicyBindings and WorkloadCredentials.

**Identity claims** (database store only; `UNIMPLEMENTED` while Kubernetes holds the record).
`claim_owners` maps exact service SPIFFE IDs to the claim kind they own (`sandbox|session|connection`); only
those services may call `RegisterIdentityClaim`, `ReleaseIdentityClaim` and `SyncIdentityClaims`, and a
claim's owner kind is derived from the caller's entry, never from a request field, so an owner can neither
register, release nor sync another kind's claims. `declaration_services` lists the Identity provider's service
SPIFFE IDs, which may call only `DeclareIdentity` and `WithdrawDeclaredIdentity` and hold no other
PolicyService role. Both require `grpc_tls.client_ca_file`; both default to empty, which denies the methods.

- `RegisterIdentityClaim{identity_name, identity_uid, claim_key}`: `NOT_FOUND` unless a live Identity has that
  name and UID (a wrong or tombstoned UID is refused), so no claim ever names a deleted incarnation; a repeat
  is OK. It answers the record-set revision and does not bump it. The claim row is written under a shared row
  lock on the Identity, which `DeleteIdentity` and `WithdrawDeclaredIdentity` take for update before they read
  the claims: of a concurrent register and delete exactly one wins.
- `ReleaseIdentityClaim{identity_uid, claim_key}`: idempotent; an unknown claim, or one of a deleted
  Identity, is OK.
- `SyncIdentityClaims`: client-streaming chunks, the one with `last` completing the sync in one transaction;
  a stream that ends without `last` is `INVALID_ARGUMENT` and changes nothing. The caller kind's claims
  registered before the stream was opened (the fence, on the database clock) become exactly the live claims
  sent; claims registered after the fence stay, so an owner opens the stream before it lists its objects.
  Claims naming a dead incarnation are not stored and are returned in `gone`.
- `DeleteIdentity` (also `validate_only`, with the same refusal and no change) and
  `WithdrawDeclaredIdentity` fail `FAILED_PRECONDITION` while any claim exists, in the one transaction that
  would tombstone the row, with one `PreconditionFailure` violation per claim: `type` `SandboxClaim`,
  `SessionClaim` or `ConnectionClaim`, `subject` the claim key (at most 100, in kind and key order).
  The checks of PolicyBindings and WorkloadCredentials below are not claims: they run first, stay advisory
  (a reference created concurrently is not fenced), and behave the same in both stores.

`PolicyService.DeleteIdentity`, behind the same writer allowlist, deletes one Identity by name and
observed UID with UID and resourceVersion preconditions, then deletes the PolicyBindings it owns. It refuses an Identity carrying Flux's `kustomize.toolkit.fluxcd.io/name` label,
which Flux would recreate, and an Identity named by a PolicyBinding that the Identity's UID does not own (label or owner reference): such a binding names a subject by name only, so it would grant a later Identity of
the same name. It also refuses while a `WorkloadCredential` in a namespace the workload-identity
issuer serves has an Identity subject with the same name and either no UID or the current UID,
since that workload acts as it. A credential pinned to a different UID does not block deletion.
That refusal is `FAILED_PRECONDITION` with a `PreconditionFailure` violation per binding
(type `PolicyBinding`, subject its name) and per credential (type `WorkloadCredential`, subject
`namespace/name`). The check is advisory; a reference created between the read and the delete is
not fenced.

Kubernetes does not transact a Sandbox read with a PolicyBinding create. Grant checks the exact
Sandbox and ServiceAccount before and after creation, and attempts UID/resourceVersion-guarded
cleanup if either identity changed. A replacement between those checks can still see a transient
name-based ServiceAccount grant before cleanup or owner-reference garbage collection; the owner UID
prevents that binding from belonging to a later Sandbox incarnation. Revoke's resourceVersion
precondition prevents deleting a binding edited or replaced after its read.

## ServiceAccount grants

- A `ServiceAccountGrant` in the policy namespace attaches `KubernetesRoleSet`s in its own
  namespace to one ServiceAccount, named by namespace and name. Its role sets'
  `role_binding` and `cluster_role_binding` rules mean what the `PolicySet` Kubernetes rule types
  mean, and the controller keeps their native bindings exactly as it keeps a binding's: one per
  grant, role and namespace; additive across grants and bindings on one account; converged on
  every change; never adopted on name alone; a recreated ServiceAccount bound afresh. A grant's
  native bindings carry its name and UID in place of a binding's, so a grant and a binding never
  share or prune each other's.
- A grant binds whatever ServiceAccount currently has its name; only `ManagedServiceAccount` refuses
  a foreign account of the same name.
- A role set naming a role the controller has no `bind` permission for reports `ApplyFailed`: the
  apiserver refuses the native binding.
- The ServiceAccount may live in a subject namespace or the accounts namespace, in the cluster the
  controller runs in.
- Its status is a binding's: `KubernetesReady` with reasons `Applied`, `SubjectNotWatched`,
  `SubjectMissing`, `RoleMissing`, `RoleSetUnavailable`, `ConflictingExpiry` or `ApplyFailed`, and
  `status.missingRoles`.

## Managed ServiceAccounts

- For a `ManagedServiceAccount`, the controller creates a ServiceAccount of the same name in the accounts namespace, labeled with the account's UID, and records that
  incarnation in `status.serviceAccount`. One deleted by hand is recreated.
- A ServiceAccount at that name without this account's UID label is never adopted: the reconcile
  fails, `status.serviceAccount` stays unset and `KubernetesReady` is `False` with reason
  `ServiceAccountConflict` until the name is free. One created for an earlier
  account of the same name is deleted and replaced.
- It also keeps the account's use, as cdk8s renders it for a static account
  (`cluster/cdk8s/agentplane/kubernetes_accounts.py`), both named `k8s-account-<name>` in the policy
  namespace and controlled by the account, so garbage collection removes them with it: an
  `EgressCredential` with source `kubernetesServiceAccount` naming the created ServiceAccount and
  target `Authorization` `schemeToken` `Bearer`, and a one-rule `PolicySet`, an `egress` rule for the
  local API server host with `clusterInternal`, whose `credentialRef` names that credential. A
  binding naming the set lets its subject act as the account through the proxy. Both are written
  only after the ServiceAccount is the account's own, and restored when edited or deleted by hand.
- An `EgressCredential` or `PolicySet` at that name the account does not control, or one being
  deleted, is never adopted: `KubernetesReady` is `False` with reason `EgressCredentialConflict` or
  `PolicySetConflict` until the name is free. An earlier account's of the same name block a new one
  until garbage collection removes them.
- A `ValidatingAdmissionPolicy` (`cluster/cdk8s/agentplane/managed_account_admission.py`) admits the
  controller's `EgressCredential` and `PolicySet` writes only in that shape, controlled by the one
  `ManagedServiceAccount` they are named for, and never an update of an object that account did not
  already control; its RBAC on both kinds cannot name objects and covers the whole policy namespace.
- Once the account is gone, through expiry, its owner's deletion or by hand, the controller deletes
  the ServiceAccounts labeled with its UID and, in the same pass, every native binding on each of
  them, whichever binding or grant keeps it. No ownerReference reaches across namespaces, and no
  finalizer holds the account. Grants, bindings, the credential and the use set the account owns go
  by garbage collection.
- Its `KubernetesReady` condition is `Created`, `ServiceAccountConflict`, `EgressCredentialConflict`,
  `PolicySetConflict`, or `ConflictingExpiry` naming each binding or grant it owns that sets its own
  `expiresAt`.
- Deleting the ServiceAccount is not revocation by itself: RBAC matches by name, and impersonation
  needs no ServiceAccount object. The native bindings are the authority, which is why they go in
  the same pass; a grant whose ServiceAccount is missing keeps none (`SubjectMissing`).

## Workload credentials

With `workload_issuer` and `workload_namespaces` set, the controller hosts the
[workload-identity issuer](../identity/credentials/README.md) for the `WorkloadCredential`s of those
namespaces. It is their status's only writer, and the only creator of Certificates for
three-segment workload URIs:

- A record gets a credential ID, the URI `spiffe://agentplane/<namespace>/<name>/<id>` and a
  Secret name in status before its Certificate exists.
- The first binding the controller sees for an ID becomes `status.acceptedBinding`. When
  `spec.binding` later differs from it, cleared or replaced, a fresh ID is minted; nothing else
  rotates an ID.
- A new record with a controller owner or a binding gets `svid-<name>-<id>`. An initially
  ownerless, unbound record gets `svid-<name>` so a standing Deployment can name it. The Secret name
  stays fixed for that credential ID, including its first Pod binding. A later ID rotation always
  gets `svid-<name>-<id>`, including when an accepted binding is cleared.
- `Ready` turns True once the Certificate for the current ID is Ready and its Secret holds the key
  pair. Superseded generations' Certificates are then deleted, and their Secrets once those
  Certificates are gone. A deleted record's Secrets go once the garbage collector removes its
  Certificates.

## Revocation timing

Expiry takes effect when the controller deletes the `PolicyBinding` or grant, and deletion when it
deletes the native bindings. While it is not running, the shared reader already treats an expired
binding as absent, but its native bindings keep granting: nothing in the API server expires them.

## Status

Each `PolicyBinding` carries a `KubernetesReady` condition, applied under the controller's own field
manager so other readers' conditions stay. It is `Applied`, or `False` with reason
`SubjectNotWatched`, `SubjectNotServiceAccount` (Kubernetes rules selected for an identity subject), `SubjectMissing`, `RoleMissing`, `PolicySetUnavailable`, `ConflictingExpiry` or `ApplyFailed` and a
message naming what is wrong. Reasons are informational. With it the controller applies
`status.missingRoles`: each Role (with its namespace) or ClusterRole the binding's rules name that does
not exist. It is checked once the subject resolves and holds even when applying the rest fails
(`ApplyFailed`). The CRD schemas reject malformed sets and bindings.

## Policy resource watches

`PolicyService` serves the policy namespace on every controller replica. `WatchPolicyBindings`
observes bindings for one ServiceAccount, one Identity name, or every Identity subject;
`WatchPolicySets` observes PolicySets; `WatchIdentities` observes Identities; `GetIdentity` reads
one Identity from the Identity store itself (the API server or the database), for a reader whose view has not yet seen it; and
`ListPolicySetNames` returns one sorted snapshot of the PolicySet names visible to the caller. A
configured reader service may select any explicit ServiceAccount or Identity subject, see every
set and watch or get Identities. A binding watch requires a selector: the service has no implicit account.
The server revalidates the service certificate at admission, before each stream frame, and while
idle; an expired or refused certificate ends the stream.

Each stream sends snapshot chunks, `snapshot_complete`, then coalesced resource upserts and
UID-fenced removals. It opens Kubernetes watches before reading the snapshot, so an intervening
change is revisited. A closed or failed Kubernetes watch ends the RPC; a client must mark the data
stale and reconnect for a fresh snapshot. The watches do not provide an atomic cross-kind view.
No fixed timer forces healthy clients to reconnect.

The Kubernetes Go resource types and their validation markers remain authoritative. Explicit `proto`
field numbers on those types generate the resource protobuf messages at build time. Do not renumber
or reuse a field number. Kubernetes metadata carried by the public policy resource envelope is a
projection; policy specs and status come from the generated schema. PolicySet rules name credential
references; this API neither exposes credential values nor resolves EgressCredential metadata.
