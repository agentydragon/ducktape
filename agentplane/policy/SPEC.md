# Policy Controller

PolicyService stores Identity permissions and expires PolicyBindings. Kubernetes RBAC is managed by GitOps.

## Settings

`AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE` must name one readable YAML document matching
[`config.proto`](config.proto). Unknown keys are logged and ignored. Namespace scopes, listener addresses,
component service allowlists come from that file. The PostgreSQL URL is supplied through
`AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL`.
The optional [Kubernetes configuration](README.md#kubernetes-mode) requires an
EnvironmentService peer for Sandbox owner checks. It can also enable
workload certificate issuance. In API-only mode, `policy_namespace` is a
catalog scope and operations requiring live Sandbox evidence return `UNAVAILABLE`.

## Expiry

Readers filter bindings at their deadline. [Database cleanup](internal/controller/database.go)
runs in both modes. Expiry withdraws that binding's contribution to
[access](#revocation-timing). The account's [native RBAC](#kubernetes-access)
persists.

GitOps standing declarations should omit expiry; to recreate a removed record, create a new
Crossplane declaration with a new UID.

## Reference resolution

PolicyService resolves Identity subjects and PolicySets in the same
transaction that writes the referring record. A supplied UID must match the live target.
Retrying a keyed create returns the original record. Missing Identities and unknown
UID-only targets reject the write. A missing or empty stored UID grants nothing.

A matching ownership label cannot substitute for an Identity subject UID.

PolicyService stores only the UID of a PolicyBinding's subject Identity and
each ordered PolicySet reference. Creation can resolve names under the writer
lock. Missing targets fail admission. On update, supply the UIDs returned by
PolicyService. Any supplied names must match those UIDs.

PolicyService uses field 5 for ordered references and reserves former fields 2
and 4. Crossplane declarations can still specify names and lookup policy.

### Where names still matter

PolicyService accepts names in requests. The store refuses a binding unless its
Identity subject and ordered set references are pins with only a canonical UUID. The
wire types still carry names so admission can validate them and readers can reject
unexpected named pins. A well-formed UID can become stale after a deletion.
Readers skip that reference; a replacement needs a new pin.

| Reference                                              | Effect of reusing a name                                                                                                                                     |
| ------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| PolicySet, Identity subject or session target          | No access transfers. A stored name invalidates the pin.                                                                                                      |
| Sandbox in an inbox or Environment rule                | The Sandbox UID must match. A supplied name is an additional constraint.                                                                                     |
| Environment bound Identity                             | An explicit UID follows that Identity across Environments. A legacy name must also match. `self` compares the current binding to the caller on each request. |
| Inbox tag or `allSandboxes`                            | Membership is dynamic. A new Sandbox matching the selector is in scope.                                                                                      |
| EgressCredential                                       | Lookup uses the name and checks the UID. A replacement credential does not match. The referenced Secret is read by name so its contents can rotate.          |
| Native ServiceAccount, Role, ClusterRole and namespace | Kubernetes RBAC uses names. Recreating an account or role can restore access through an existing binding.                                                    |

For the matching rules see [Environment access](../controlplane/environments/client/access/policy.go),
[inbox access](client/inboxaccess/policy.go), [session access](client/sessionaccess/policy.go)
and [credential resolution](../egress/internal/policy/index.go).

## Typed permissions

A PolicySet contains one to 256 ordered grants. Each grant selects one permission.
A storage inventory read takes no arguments. A Session or Environment permission
uses the operations of that resource only. Every operation in an Environment grant
applies to each listed selector; a single selector must match all of its constraints.
Use separate grants for different operation/target pairs. Binding a Session requires
a bound Identity constraint. Evaluate self against the caller even for a shared binding.

Enforcers dispatch on the selected permission, retaining its original index for
diagnostics. A missing permission or unknown constraint invalidates the set.
Crossplane compiles its declaration before submission. The declaration encoding
also fixes the historical create digest independently of the pinned record.

## Grants

A `PolicyBinding` grants until deletion or expiry. It pins each PolicySet by UID.
The usual subject pins one Identity by UID. Only policy managers can use
`subject: {allIdentities: true}` on CreatePolicyBinding or UpdatePolicyBinding.
This grants the referenced sets to every live Identity in the policy namespace,
including future ones. It never matches ServiceAccounts or direct service peers.
An all-Identities binding cannot have an owner or other subject fields.
The `identity` and `allIdentities` fields are mutually exclusive. A legacy
ServiceAccount uses only `namespace` and `name`. Explicit `allIdentities: false`
is invalid, even with a ServiceAccount name and namespace.
Launcher and operator grants still require one Identity.

The `auto_approve` evaluator `caller_identity` selects by resolved execution mode alone.
It accepts no Action list or profile ID. Other evaluators require a nonempty Action list.
An approval does not grant access to resources checked by the receiving service.

Roll out PolicyService and the relevant readers before writing these bindings.
Older readers do not recognize the new subject and cannot grant it to an Identity.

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
composing effective grants. Environment ownership is independent of this Identity pin.

PolicySets and PolicyBindings identify an owning Environment only by `environment_owner`.
It carries the exact Environment UID and a flag for controller management. PolicyBinding
responses expose both fields. PolicyService rejects a malformed UID, mixed ownership
encodings or a retired Sandbox owner reference on either kind of record. It checks the
stored owner even when previewing or deleting an Identity with owned bindings. A matching
Identity label cannot turn an unsupported grant into an Identity grant. Watch readers
withdraw an unsupported binding, including a replacement for a previously valid grant.
Historical backfills preserve ownership evidence. Credential ownership is unchanged.

Only a matching operator grant can be revoked through the Sandbox operation.
Cleanup removes Environment-owned bindings and sets only after EnvironmentService reports
the exact UID absent and the transaction confirms the same record UID and revision.
An unavailable service or a deletion in progress leaves the grant in place.

`PutSandboxLauncherGrant` writes the Environment UID in `environment_owner` on each new
launcher PolicySet and PolicyBinding. It leaves `controller_managed` false and preserves
the binding's separate launcher Identity pin and ownership label. A matching retry leaves
each existing record and revision untouched. If only the binding was revoked, reissuing
the grant pins the new binding to the original set UID. A same-named Environment with a
different UID must wait for cleanup before creating its own records.

**Deployment and rollback.** The operator's retirement census found zero PolicySets and
zero PolicyBindings with legacy Sandbox owners. Before deploying strict readers to another
catalog or restoring a backup, confirm both counts are zero. An unsupported record can
block a catalog read or cleanup sweep. Resolve any remaining grants with dual readers
before proceeding. This change performs no data conversion.

The rollback floor is #28380 (`b987d0f250`), which writes typed owners. Keep every launcher
writer at or above that floor while strict readers are active. The dual readers introduced
in #28369 (`f3f4736197`) understand typed grants, but that release still writes legacy owners.
Restoring such a writer would require pausing grant issuance and restoring dual readers
across PolicyService, cleanup, watch consumers and UI before resuming writes. Repeat the
census before returning to strict readers.

Workload credential verification already requests exact typed proof and keeps the legacy
reply for older verifiers. Pod, VMI, Certificate and Secret coordinates retain their
Kubernetes meaning.

`RevokeIdentityPolicyBinding` removes an Identity-owned grant, after checking the live Identity UID,
the observed binding UID and revision, its subject and ownership. It refuses Flux-managed records
and records with other owners. Only operator-managed Environment grants are revocable through the Sandbox operation.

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
the Identity's last change revision. [WatchIdentities](api/policy_service.proto)
reports the revision of the read it ends on `caught_up`, the Identity's revision on `upsert`
and the deletion revision on `removed`. The watch
checks for changes on PostgreSQL notifications and every five seconds to recover missed
notifications. Readiness checks the database and change listener.

The Crossplane provider uses ordinary reader and writer permissions. It keys `CreateIdentity`
by its object's UID and passes the recorded Identity UID to `DeleteIdentity`. The same deletion
checks apply to every authorized writer.

### UID-only client rollout

Upgrade every PolicyService replica before switching Actions, the condition reporters,
claim owners and the Crossplane provider to UID-only requests. During rollback, restore the
previous clients first. Older servers require names on some of these calls. A rejected
claim sync leaves the previous claims in place, and Action box cleanup must keep using
the exact registration, Pod and credential IDs.

PolicyService checks any supplied legacy name against the selected UID. It retains
registration names and namespaces for Kubernetes lookups and resolves Identity names from
live records for new registrations. A standing declaration that supplies both an Identity
name and an explicit UID must match the same live record before creation.

### Identity claims

`claim_owner_kinds` maps exact service SPIFFE IDs to the claim kind they own (`CLAIM_OWNER_KIND_{SANDBOX,SESSION,CONNECTION}`); only
those services may call `RegisterIdentityClaim`, `ReleaseIdentityClaim` and `SyncIdentityClaims`, and a
claim's owner kind is derived from the caller's entry, never from a request field, so an owner can neither
register, release nor sync another kind's claims. It defaults to empty,
which denies the methods.

- `RegisterIdentityClaim` takes `identity_uid` and `claim_key`. An unknown or deleted UID or a mismatched
  optional name returns `NOT_FOUND`. A retry returns the record-set revision without advancing it.
  The transaction holds a shared lock on the Identity. `DeleteIdentity` takes the same row for
  update before reading claims, so only one of two concurrent operations can succeed.
- `ReleaseIdentityClaim{identity_uid, claim_key}`: idempotent; an unknown claim, or one of a deleted
  Identity, is OK.
- `SyncIdentityClaims`: client-streaming chunks, the one with `last` completing the sync in one transaction;
  a stream that ends without `last` is `INVALID_ARGUMENT` and changes nothing. The caller kind's claims
  registered before the stream was opened (the fence, on the database clock) become exactly the live claims
  sent; claims registered after the fence stay, so an owner opens the stream before it lists its objects.
  The service returns claims with a dead UID or mismatched optional name in `gone` and omits them from the live set.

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

## Kubernetes access

The [account chart](../../cluster/cdk8s/agentplane/kubernetes_accounts.py) defines static
ServiceAccounts and the credentials used to impersonate them. GitOps binds roles directly
to those accounts. To give an Identity temporary access, bind the account's use PolicySet
with an expiry. This grants the entire account profile; choose an account with the
required scope. Revoking the binding leaves other holders and native bindings intact.
Reusing an account name restores its native permissions. Retire the account's use
policy, credential and bindings together.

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

`WatchSandboxWorkloadIdentity` lets the Sandbox controller follow the Identity of an exact
registration owner in its configured namespaces. It emits an empty subject when that owner
has no record and reconfirms the subject periodically for the downstream reader check.
It also reports whether the issuer marked the current registration generation ready. The
Sandbox controller watches while issuance is pending and rechecks the binding through
`EnsureWorkloadRegistration` on readiness. The scheduled retry covers lost events and
older PolicyService replicas that omit the readiness field.

Workload registrations live in the controller's PostgreSQL database and are served through
PolicyService as typed rows. A verified certificate's full URI selects the registration UID
through the issuance ledger. PolicyService reads the live registration and its acting Identity
by UID. Environment watches use the Environment UID across registration changes; legacy name
notifications also wake readers during a rolling update. With `kubernetes.workload_issuance` set, the
controller hosts the
[workload-identity issuer](../identity/credentials/README.md) for the registrations of those
namespaces. It is their status's only writer, and the only creator of Certificates for
three-segment workload URIs:

- A record gets a credential ID, and so the URI `spiffe://agentplane/<namespace>/<name>/<id>`, and a
  Secret name in status before its Certificate exists.
- The first incarnation the controller sees bound for an ID becomes the accepted one. When the
  binding later differs from it, cleared or replaced, a fresh ID is minted; nothing else rotates an
  ID.
- A new record of a Sandbox's or with a binding gets `svid-<name>-<id>`. An initially unbound
  record no Sandbox holds gets `svid-<name>` so a standing Deployment can name it. The Secret name
  stays fixed for that credential ID, including its first Pod binding. A later ID rotation always
  gets `svid-<name>-<id>`, including when an accepted binding is cleared.
- `Ready` turns True once the Certificate for the current ID is Ready and its Secret holds the key
  pair. Superseded generations' Certificates are then deleted, and their Secrets once those
  Certificates are gone.
- A Certificate carries its registration's UID in a label and an annotation, not an owner
  reference. It is swept with its Secret once that registration is revoked.

Registration changes and readiness transitions on issuer-owned Certificates wake the leader's
issuer at once. The issuer keeps its five-second retry for pending issuance and missed Certificate
events. `binding_sweep_interval` bounds missed registration notifications. A store first started
on an empty database serves no registrations from earlier installs. Each writer registers its
workloads again, under new credential IDs.

## Revocation timing

The shared reader enforces expiry independently of database cleanup. The proxy
[rechecks active requests](../egress/SPEC.md#live-revocation) on expiry or a policy
change. An independent grant can still authorize the same request.

## Policy resource watches

`PolicyService` serves the policy namespace on every controller replica.
[`WatchPolicyBindings`](api/policy_service.proto) selects one legacy ServiceAccount,
one exact Identity UID, all Identity subjects or all bindings.
Readers must supply a selector. They can also watch PolicySets and Identities,
use `GetIdentity` for a record missing from their watch or call
`ListPolicySetNames` for a sorted snapshot.

An Identity selector compares the binding's stored `identity_uid` foreign key. It never resolves or
falls back to the subject name. The old name selector's field number and JSON name are reserved;
the UID selector uses a new field number so mixed-version clients and servers fail closed during rollout.
Binding responses expose that stored UID as `subject_identity_uid`, separate from the writable
spec. This lets an `every_identity` watch group bindings without attaching one Identity
incarnation's grants to a same-named replacement.
The server revalidates the service certificate at admission, before each stream frame, and while
idle; an expired or refused certificate ends the stream.

Each stream sends one `upsert` per resource in name order, `caught_up`, then coalesced resource
upserts and UID-fenced removals ([set watches](../docs/grpc_services.md#watch)). A failed watch
ends the RPC; a client must mark the data stale and reconnect for a fresh snapshot. The independent watches do not provide an atomic cross-kind view.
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
