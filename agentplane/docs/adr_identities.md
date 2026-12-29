# ADR: Identities, credential forms and launch

Decided by the operator between 2026-11-05 and 2026-11-30 and deployed. Open questions (Session-scoped
Identities, deletion enforcement, binding changes) stay in the
[identity plan](../plans/identity_and_kubernetes_accounts.md) and
[Identity ownership](../plans/identity_ownership.md).

## One Identity, three credential forms

The Agentplane `Identity` is the one identity source (2026-11-10). Each credential form is an
explicit, named mapping to one `Identity`:

- an X.509 SVID over mTLS for workloads ([workload authentication](workload_authentication.md));
- an OAuth2 access token from the MCP edge's own authorization server for external MCP clients
  ([MCP edge](../mcp_edge/README.md#authority));
- Kubernetes' own authentication, only toward the Kubernetes API
  ([agent RBAC](../../cluster/docs/agent_rbac.md#kubernetes-accounts)).

SVIDs, not ServiceAccount tokens, authenticate agent workloads, and first-party services verify the
SVID themselves. No agent gets a ServiceAccount by default: a Kubernetes account is a resource that
several Identities may act as, granted separately, and the egress proxy acts as it by impersonation
(2026-11-05). Identity records live in PolicyService ([`agentplane/AGENTS.md`](../AGENTS.md#identities)).

## The record and its declaration

Decided 2026-11-26 to 2026-11-30.

- **PolicyService owns the record**, in the Policy Controller's own PostgreSQL database. Identity is
  "a pretty clear case" for an Agentplane-owned record (operator, 2026-11-26): the reference
  invariants need one transaction, which Kubernetes lacks across objects. The Dispatcher's database
  would co-locate Session claims, but every service's authentication would then depend on it.
  Inbox, History and Connection copies stay in their own databases as UID pins and learn "Identity
  gone" from the watch.
- **A claims table enforces the delete rule.** An owner (Environment Controller, Dispatcher, MCP edge)
  registers a claim on an Identity incarnation before it commits the row that names it, and releases
  it when the row goes. `DeleteIdentity` fails in one transaction while claims exist; a reconciler
  repairs a claim an owner left behind or missed. It is a stopgap for references held outside this
  database. Rejected: a two-phase delete that marks `deleting` and asks each owner, because it needs
  every owner reachable and cannot answer for a deleted and recreated owner.
- **The Git declaration is a Crossplane managed resource** of kind `Identity` in
  `agentplane.m.allegedly.works`. Its name is the external name by default; the record's UID is
  reported in its status, not its `metadata.uid`. The provider uses the ordinary `GetIdentity`,
  `CreateIdentity` (idempotency key from the object's UID) and `DeleteIdentity` (with the recorded
  UID); there are no Crossplane-only RPCs and no marker of the declaration on the record. Another
  caller may delete a declared record, and the provider then reports the loss rather than
  recreating it. A same-name record with another UID is a conflict the provider reports and never
  adopts or deletes. Deleting the declaration deletes the record unless claims exist; until then
  its finalizer holds it, so a Flux prune waits for the claims.
- **Readers keep one `WatchIdentities` stream per process** through `policy/client/identitycache` and
  answer lookups locally, refusing when the stream is not current. Rejected: a PolicyService RPC per
  authenticated request, which makes the Policy Controller a hard dependency of all authentication.
  A miss in a current view reads through with `GetIdentity`, so a create in one service is visible to
  another at once. Every verifier stays fail-closed once its view is stale past the grace; the Environment
  Controller gates only starts (#20889).

## Lifetime

No Environment owns an Identity (2026-11-05): a central Session attaches and
detaches environments, and a standing agent moves between Environments. The creator decides the
lifetime: Flux for a standing agent, the app at launch until the operator finishes the agent.
Deleting an environment never deletes its Identity. Deleting an Identity is refused while an
Environment, open Session or Connection names it (2026-11-30;
[Policy Controller SPEC](../policy/SPEC.md)).

## Isolation

An Identity is the isolation boundary (2026-11-10). A Session has one Identity; Sessions sharing an
Identity have the same access, so isolation means different Identities. Several environments may be
bound to one Identity. Sessions of the same Identity may message each other without a grant; a
cross-Identity send needs a Session grant with `send_inbox_message` on the recipient's Identity. Acting
in a workload is implied for its bound Identity; explicit lifecycle control needs a grant
([environment rules](adr_environment_rules.md)).

## Launch is three operations

Settled 2026-11-11. No environment operation creates or deletes an Identity:

1. Create the `Identity`.
2. Grant it the launch's PolicySets with ordinary `PolicyBinding`s naming it as subject.
3. `CreateEnvironment` naming the Identity, or bind an existing stopped environment to it.
   `CreateEnvironment` takes no PolicySets.

The app's launch form may run the three as one action for the caller; they stay separate operations
underneath. A launch that fails after step 1 leaves the Identity and its grants, which the app's unreferenced filter shows. On environment delete, the app offers to delete
the Identity too when nothing else names it; PolicyService's claims make the refusal authoritative.
An Environment's workload registrations are labelled with it and revoked at its teardown, so they never
outlive it; standing registrations count on their own. Central Sessions name their Identity at
`CreateSession`.
