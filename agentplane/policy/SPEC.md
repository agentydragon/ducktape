# Policy Controller

PolicyService stores Identity permissions and expires PolicyBindings. Kubernetes RBAC is managed by GitOps.

## Settings

`AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE` must name one readable YAML document matching
[`config.proto`](config.proto). Unknown keys are logged and ignored. Namespace scopes, listener addresses,
component service allowlists come from that file. The PostgreSQL URL is supplied through
`AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL`.
The optional [Kubernetes configuration](README.md#kubernetes-mode) requires an
EnvironmentService peer for Environment checks. It can also enable
workload certificate issuance. In API-only mode, `policy_namespace` is a
catalog scope and operations requiring live Environment evidence return `UNAVAILABLE`.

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

CreatePolicyBinding and UpdatePolicyBinding require UIDs for the individual
subject and each ordered PolicySet reference. GrantIdentityPolicyBinding
accepts PolicySet names and resolves them under the writer lock.

PolicyService uses field 5 for ordered references and reserves former fields 2
and 4. Crossplane declarations can still specify names and lookup policy.

### Where names still matter

Crossplane resolves Identity and PolicySet names before submitting the
binding to PolicyService. The store requires a canonical UUID for
each individual subject and set reference. A UID can become stale after a deletion.
Readers skip that reference; a replacement needs a new pin.

| Reference                                              | Effect of reusing a name                                                                                                                                    |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| PolicySet                                              | Only the pinned UID grants access. Reusing a name does not transfer access.                                                                                 |
| Identity subject or Session target                     | Explicit Identity UIDs do not follow replacements.                                                                                                          |
| Environment in an access rule                          | Only the Environment UID participates in matching. A name alone grants no access.                                                                           |
| Environment bound Identity                             | An explicit UID follows that Identity across Environments. `self` compares the current binding to the caller on each request.                               |
| EgressCredential                                       | Grants require a UID. Crossplane resolves names. A replacement credential does not match. The referenced Secret is read by name so its contents can rotate. |
| Native ServiceAccount, Role, ClusterRole and namespace | Kubernetes RBAC uses names. Recreating an account or role can restore access through an existing binding.                                                   |

For the matching rules see [Environment access](../controlplane/environments/client/access/policy.go),
[session access](client/sessionaccess/policy.go),
[LLM route access](client/routeaccess/policy.go) and [credential resolution](../egress/internal/policy/index.go).

## Typed permissions

A PolicySet contains one to 256 ordered grants. Each grant selects one permission.
A storage inventory read takes no arguments. An LLM route grant lists 1 to 256 distinct route IDs,
matched exactly; no route is granted by default. A Session or Environment permission
uses the operations of that resource only. Every operation in an Environment grant
applies to each listed selector; a single selector must match all of its constraints.
Use separate grants for different operation/target pairs. Binding a Session requires
a bound Identity constraint. Evaluate self against the caller even for a shared binding.
`OPERATION_CREATE` requires every selector in its grant to be
`bound_identity: {self: true}`, without an Environment UID. PolicyService
rejects any other create selector. `OPERATION_DELETE` has the same selector
semantics as suspend. Neither operation grants Session placement or execution.

Enforcers dispatch on the selected permission, retaining its original index for
diagnostics. A missing permission or unknown constraint invalidates the set.
Crossplane compiles its declaration before submission. The declaration encoding
also fixes the historical create digest independently of the pinned record.

## Grants

A `PolicyBinding` grants until deletion or expiry. It pins each PolicySet by UID.
`DeletePolicySet` refuses with `FAILED_PRECONDITION`, naming the bindings, while any binding pins the set.
The subject pins one Identity by UID, or is `allIdentities: true`. Only policy managers can use
`subject: {allIdentities: true}` on CreatePolicyBinding or UpdatePolicyBinding.
This grants the referenced sets to every live Identity in the policy namespace,
including future ones. It never matches a ServiceAccount or a direct service peer.
An all-Identities binding cannot carry the `identity-uid` ownership label.
The `identity` and `allIdentities` fields are mutually exclusive, and explicit
`allIdentities: false` is invalid. The retired ServiceAccount `namespace` and `name`
fields are reserved; a write that carries them is refused.
Operator grants still require one Identity.

Every `auto_approve` evaluator requires a nonempty Action list.
An approval does not grant access to resources checked by the receiving service.

Operator grants use `GrantIdentityPolicyBinding`. Each direct service caller needs a
`service_caller_methods` entry for the exact RPC. A read grant does not grant writes.
The gRPC listener verifies service clients against `rpc.spiffe.ca_file`; a service certificate
proves only its listed service identity. Operator writes refuse bearer and workload credentials,
and delegation is configured separately for [Actions](#actions).

`PolicyService.CreateIdentity`, also granted per RPC, creates an Identity of the
requested name and description in the policy namespace, with no owner: its creator deletes it.
`ALREADY_EXISTS` if the name or operator login is taken. A launch creates the Identity, grants it PolicySets, then
creates the environment naming it, as three operations (operator, 2026-11-11).

`PolicyService.GrantIdentityPolicyBinding`, behind the same allowlist, binds known PolicySets to one
exact Identity incarnation. The service checks the live Identity by name and UID in the transaction
that creates the binding, which also records the Identity's foreign key. Deleting an Identity deletes
its owned grants in one transaction. Other bindings referencing the Identity block its deletion.
PolicyBinding responses carry the `identity-uid` label so readers can verify the incarnation while
composing effective grants.

No PolicyBinding, PolicySet or EgressCredential has an Environment owner. Their retired owner
fields stay reserved. PolicyService refuses to read or write a stored record carrying a field it
does not know, so a retired owner can never read as an unowned grant.

**Restoring a backup.** The retirement census of 2026-12-29 found no record carrying a retired
owner. Before restoring an older backup or serving another catalog, confirm that is still true:
such a record blocks catalog reads, watches and the deletion of its Identity.

Workload credential verification returns the acting Identity UID and, for an Environment runner,
the Environment UID. Pod, VMI, Certificate and Secret coordinates retain their
Kubernetes meaning.

`RevokeIdentityPolicyBinding` removes an Identity-owned grant, after checking the live Identity UID,
the observed binding UID and revision, its subject and ownership. It refuses Flux-managed records
and bindings that the Identity does not own.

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
a same-named successor. Grant each policy mutation separately in `service_caller_methods`.

### Admin grants

An `admin` grant lists one or more distinct services. For now, only Identities with an OIDC login
may hold it. PolicyService refuses an admin binding to an Identity without a login or to
`allIdentities`, and refuses adding admin to a PolicySet with such a binding. This applies to
`GrantIdentityPolicyBinding` and direct policy writes.

A service that enforces the grant uses it only for methods it already admits from the Action
Service's SVID. The service still identifies the caller as the delegated Identity. `SERVICE_EGRESS`
covers `agentplane.egress.EgressAdminService` and `agentplane.egress.EgressRulesService`.
`EgressRulesService.GetRules` already returns the caller Identity's own rules.

For Threads, `admin {threads}` gives an Action the operator's scope on the admitted
methods: list and read Threads, post as the operator participant, and edit only messages
authored by that participant. The revision records its Action provenance. Lifecycle RPCs
remain governed by their App-only rules.

## Identity records

The [Identity store](internal/identitystore/identities.go) assigns each Identity a UUID. Deletion
leaves a tombstone. Reusing the name creates a new incarnation. The settings parser logs and
ignores the retired `identity_store` key.

An Identity can carry an `oidc_login`: the exact issuer and subject of a sign-in. The pair is unique
among live Identities. Like the description, it is immutable and part of the create idempotency
digest. Get and Watch return the login. The CreateIdentity Action does not accept it; a direct
PolicyService writer must declare it.

For now, an Identity with an OIDC login cannot back Environments, Sessions, Connections, or
workload credentials. Having a login grants no authority on its own.

The catalog revision advances in commit order and survives restart. Creates and reads return
the Identity's last change revision. [WatchIdentities](api/policy_service.proto)
reports the revision of the read it ends on `caught_up`, the Identity's revision on `upsert`
and the deletion revision on `removed`. The watch
checks for changes on PostgreSQL notifications and every five seconds to recover missed
notifications. Readiness checks the database and change listener.

`ResolveIdentityReference` reads the live name and UID by either key. It is not an Action, and
only service callers with an explicit entry for the RPC in `service_caller_methods` can use it.
Neither the watch nor the full-record `GetIdentity` grant implies access to this RPC.

The Crossplane provider uses ordinary reader and writer permissions. It keys `CreateIdentity`
by its object's UID and passes the recorded Identity UID to `DeleteIdentity`. The same deletion
checks apply to every authorized writer.

### Selection by UID

Actions, the condition reporters, claim owners and the Crossplane provider select Identities by
UID. A rejected claim sync leaves the previous claims in place, and Action box cleanup uses
the exact registration, Pod and credential IDs.

PolicyService checks any supplied name against the selected UID. It retains
registration names and namespaces for Kubernetes lookups and resolves Identity names from
live records for new registrations. A standing declaration that supplies both an Identity
name and an explicit UID must match the same live record before creation.

### Identity claims

`claim_owner_kinds` maps exact service SPIFFE IDs to the claim kind they own (`CLAIM_OWNER_KIND_{ENVIRONMENT,SESSION,CONNECTION}`); only
those services may call `RegisterIdentityClaim`, `ReleaseIdentityClaim` and `SyncIdentityClaims`, and a
claim's owner kind is derived from the caller's entry, never from a request field, so an owner can neither
register, release nor sync another kind's claims. It defaults to empty,
which denies the methods.

- `RegisterIdentityClaim` takes `identity_uid` and `claim_key`. An unknown or deleted UID or a mismatched
  optional name returns `NOT_FOUND`. An Identity with an OIDC login returns `FAILED_PRECONDITION`.
  A retry returns the record-set revision without advancing it.
  The transaction holds a shared lock on the Identity. `DeleteIdentity` takes the same row for
  update before reading claims, so only one of two concurrent operations can succeed.
- `ReleaseIdentityClaim{identity_uid, claim_key}`: idempotent; an unknown claim, or one of a deleted
  Identity, is OK.
- `SyncIdentityClaims`: client-streaming chunks, the one with `last` completing the sync in one transaction;
  a stream that ends without `last` is `INVALID_ARGUMENT` and changes nothing. The caller kind's claims
  registered before the stream was opened (the fence, on the database clock) become exactly the eligible claims
  sent; claims registered after the fence stay, so an owner opens the stream before it lists its objects.
  The service returns claims with a dead UID, mismatched optional name, or OIDC login in `gone`
  without storing them.

### Deleting an Identity

`DeleteIdentity` requires the namespace, name and observed UID. A different live UID returns
`ABORTED`. [The deletion transaction](internal/identitystore/identities.go) checks these
references in order. The first nonempty group returns `FAILED_PRECONDITION` with
`PreconditionFailure` details.

| Blocking reference                                                | Violation type                                          | Subject                                       |
| ----------------------------------------------------------------- | ------------------------------------------------------- | --------------------------------------------- |
| Claim on this UID                                                 | `EnvironmentClaim`, `SessionClaim` or `ConnectionClaim` | Claim key (first 100 ordered by kind and key) |
| Unrevoked workload registration pinned to this UID                | `WorkloadCredential`                                    | `namespace/name`                              |
| PolicyBinding referencing this UID that the Identity does not own | `PolicyBinding`                                         | Binding name                                  |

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
reads them through `WatchEgressCredentials` over its SVID connection. Get requires a policy manager's
SVID or an [Action](#actions) run as an Identity; the mutating methods require a policy manager's SVID
or an Action delegation with a PolicyService admin grant. Creation is idempotent per service and key,
so a retried create never adopts a same-named foreign record. Update
and deletion require the exact record UID.

## Actions

Methods with an `action` annotation form the `policy` Action group. On them, the actors that
`service_delegation` names may send a [delegation envelope](../docs/delegated_authorization.md) for a
live Identity; staging names the Action Service. Such a caller runs ordinary reads without a
reader role, since policy records hold no secret values (operator, 2026-12-30).
For writes, PolicyService accepts a listed writer or policy manager, or an Action Service SVID
delegating with Action provenance for an Identity that holds a live PolicyService admin grant.
PolicyService checks the grant against its own database. Delegation gives no access to the
service-only claim, watch, or workload credential methods. A delegated Action cannot attach an OIDC
login to a new Identity. Keyed reads (`create_idempotency_key`) require the same caller proof as
writes and use the same service receipt namespace for both forms of Action Service execution.

### Granting and revoking permissions

Use [`GrantIdentityPolicyBinding` and `RevokeIdentityPolicyBinding`](api/policy_service.proto) to
request permission changes. Approving the grant Action and executing it binds existing PolicySets to
the target Identity UID. The request fixes the absolute `expires_at`: approving access until 14:00
at 13:45 leaves 15 minutes. Omit it for access lasting until revoked. Retrying the grant with the same
idempotency key preserves its deadline. To extend access, grant a replacement with a new deadline and
idempotency key, then revoke the old binding by UID after the replacement succeeds.

Review the target, PolicySet rules, deadline and caller's reason in the Actions queue. The rules
shown can change between review and execution. **Decided by Rai, 2026-12-31 at 13:05 UTC: “Warn on
the card only”.** The Action does not record a reviewed revision or refuse to execute because the
PolicySet changed. Later edits also affect active bindings. The review warns when a set contains
Action auto-approval or service administration.

## Workload credentials

`WatchEnvironmentWorkloadIdentity` lets the Environment controller follow the Identity of an exact
registration owner in its configured namespaces. It emits an empty subject when that owner
has no record and reconfirms the subject periodically for the downstream reader check.
It also reports whether the issuer marked the current registration generation ready. The
Environment controller watches while issuance is pending and rechecks the binding through
`EnsureWorkloadRegistration` on readiness. The scheduled retry covers lost events.

Workload registrations live in the controller's PostgreSQL database and are served through
PolicyService as typed rows. A verified certificate's full URI selects the registration UID
through the issuance ledger. PolicyService reads the live registration and its acting Identity
by UID. Environment watches use the Environment UID across registration changes. With `kubernetes.workload_issuance` set, the
controller hosts the
[workload-identity issuer](../identity/credentials/README.md) for the registrations of those
namespaces. It is their status's only writer, and the only creator of Certificates for
three-segment workload URIs:

- A record gets a credential ID, and so the URI `spiffe://agentplane/<namespace>/<name>/<id>`, and a
  Secret name in status before its Certificate exists.
- The first incarnation the controller sees bound for an ID becomes the accepted one. When the
  binding later differs from it, cleared or replaced, a fresh ID is minted; nothing else rotates an
  ID.
- A new record owned by an Environment or created with a binding gets `svid-<name>-<id>`. An initially unbound
  record without an Environment owner gets `svid-<name>` so a standing Deployment can name it. The Secret name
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
[`WatchPolicyBindings`](api/policy_service.proto) selects one exact Identity UID,
all Identity subjects or all bindings.
Readers must supply a selector. They can also watch PolicySets and Identities,
use `GetIdentity` for a record missing from their watch or call
`ListPolicySetNames` for a sorted snapshot.

`ListPolicyBindings` uses the same read admission as `GetIdentity` and reads PostgreSQL
directly, so a committed grant is visible as soon as its RPC returns. Its required `identity_uid`
selects one live Identity incarnation; it excludes expired bindings, bindings for other Identities
and bindings for all Identities. It returns `NOT_FOUND` for an absent Identity. Pages are sorted
by binding name; pass `next_after_name` as `after_name` with the same UID to continue.
Each page is a fresh snapshot. Purging an expired binding is not required for the list to omit it.
Each binding includes its expiry and pinned PolicySet UIDs. To find a set by UID, resolve
the names from `ListPolicySetNames` with `ResolvePolicySetReferences` and match the UID.
Check the UID returned by `GetPolicySet` before using the grants: a replacement may
have taken the name since the lookup.

An Identity selector compares the binding's stored `identity_uid` foreign key. It never resolves or
falls back to the subject name.
The typed `spec.subject.identity.uid` is the only RPC representation of a binding's subject UID.
Every stored binding decode checks it against `identity_uid`; an `allIdentities`
subject requires a null column. `DeleteIdentity`
independently checks references and refuses the deletion.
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
projection; policy specs and status come from the generated schema. PolicySet rules carry credential
UIDs; this API neither exposes credential values nor resolves EgressCredential metadata.
