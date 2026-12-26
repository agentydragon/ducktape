# Agentplane service and storage boundary review

Choose code, deployment and database boundaries independently. Which operations must
commit together? Which must survive each other's failure? With comparable APIs, security,
reliability and performance, strongly prefer fewer deployments (e.g. 3–5 over 15).

## Decisions to make

- [Placement](#how-to-choose-a-boundary) — compare merging PolicyService or Actions into
  another binary (operator, 2026-12-22). Test the [workflows](#what-agentplane-must-support)
  against each candidate. [Review checklist](#service-and-database-review-checklist)
- [Linked deletion](#how-should-deleting-a-record-treat-the-records-linked-to-it) —
  decide cascade, revocation, refusal or retention per link. Can retiring a compromised
  Identity revoke access even with an offline client? Keep attribution by UID, account
  for mid-turn loss and inventory name-following grants before dropping [claims](#when-is-a-distributed-identity-claim-worth-keeping).
- [Environments](#what-is-an-environment-across-backends) — choose record granularity,
  [compute lifetime](#when-does-an-environment-need-running-compute) and a
  [command API](#who-can-run-commands-in-an-environment). Apply the operator's
  [Action box direction](#could-an-action-box-be-an-execution-only-environment).
- [Delegation](#who-may-delegate-work-to-another-agent) — trace launch, assignment,
  reply and revocation. Decide [Action authority](#how-should-an-action-choose-its-authority),
  linked credentials and the [MCP boundary](#who-owns-an-action-submitted-through-an-mcp-connection).
- [Identity references](#where-does-agentplane-use-names-and-where-uids) — settle
  trusted sender UIDs, dangling references and [attachment key rollout](#where-does-workload-registration-end-and-provisioning-begin).
- [Session data](#must-history-participate-when-a-native-session-changes-hosts) —
  test native moves with History offline. Choose [journal owners](#who-retains-raw-events-for-each-harness)
  and a coordinator for [purge by Session ID](#delete-one-session-by-id).
- [Gateway](#where-should-the-proxy-run) — rehearse inference cutover and rollback.
  Decide who may spend, where routes terminate and how [revocation](#proxy-revocation-requirement)
  works during a partition.

[Task DAG](task_dag.md) · [Service map](../docs/system_overview.md#system-overview) · [Architecture options](architecture_overview.md)

## What Agentplane must support

Test each installation with unused listeners, credentials, databases and startup
dependencies absent. Choose a [cluster-free workflow](kubernetes_decoupling.md)
with no API server on either side.

- **External MCP.** Authenticate a Connection, apply the Identity's approval policy,
  complete a remote Action and retrieve its decision and outcome without the proxy,
  interception CA, hosted compute, Sessions, sampler or History.
- **Central sampler.** Resume from durable state with a provider and no native harness.
  Start with [zero Environments](session_environment_model.md#a-central-session-can-use-zero-one-or-many-environments)
  for inference and remote Actions. Creation still requires a target despite lazy
  executor acquisition. Verify Identity, inbox and available tools after a replica roll.
- **Managed compute.** Run native Codex or Claude Code without the sampler or external
  MCP. Explore host networking or offline operation when the model permits. An
  [Identity may run any command in its own Environment](#who-can-run-commands-in-an-environment)
  without per-command approval.
- **Standalone egress.** Connect an independently hosted OpenClaw workload using
  workload authentication, Identity, bound rules and proxy credential substitution.
  Omit Kubernetes, Actions, MCP, Sessions, History and the sampler.

Grant and withdraw destinations, credential use and Kubernetes access mid-turn without a
relaunch. Include [active streams and queued work](#how-should-capability-revocation-work-across-services).

### Where a test can already omit the API server

The [external MCP test](../mcp_edge/cmd/external_actions_integration_test.go) completes
an auto-approved remote Action. [Policy readers](../policy/reader/fixture_test.go)
and [admission informers](../action_service/internal/admission/informer/informer_test.go)
exercise PostgreSQL-backed watches, namespace isolation, binding status and failure.
Keep Kubernetes for real Secret watches, Pod mounts, RBAC and rollout routing.
[Full installation and remaining dependencies](kubernetes_decoupling.md#kubernetes-coupling-that-remains)

### What should keep running during a service outage?

Apply [replica continuity](../docs/principles.md#components-roll-and-fail-independently)
to ordinary rolls. Also fail a whole deployment or shared dependency. Replicas cannot
cover a bad release everywhere.

- Roll Dispatcher between input acceptance and delivery. Recover accepted work and
  preserve uncertain outcomes without repeating effects. Replace a sampler replica
  several minutes into compaction. Another replica must resume the Session and accept
  the next input without operator recovery or resubmission.
- Disconnect Dispatcher or Environments during a hosted turn. New input may wait,
  but the harness should continue with available tools. Replacing the harness's
  own Environment raises [separate recovery questions](#must-history-participate-when-a-native-session-changes-hosts).
- Stop Actions. Preserve chat, direct shell and proxy egress (operator, 2026-12-14).
  Actions-backed Thread writes or future sampler commands can fail. Show failed posts
  and edits to their authors.
- Disable diagnostics. Preserve continuation and recovery state. Can retained
  conversations stay readable through a Sessions outage? No standalone History
  installation is required. If requested recording fails mid-turn, choose between
  stopping, showing a transcript gap or letting the operator decide. Weigh lost
  model inputs, Action evidence, cache diagnostics and cost data.
- Stop the integration app. Unrelated work must continue. Prefer independent UI rolls.
  A shared rollout needs multiple replicas and uninterrupted work.

## How to choose a boundary

Compare each change with keeping the current owner. Trace a workflow such as Session
start, marking cycles, blocking calls, deferred work and independent recovery.

1. Name recurring configuration, credentials, migrations, backup, storage, telemetry
   and diagnosis costs added or removed. Include Git/Flux, certificate and trust
   management, LiteLLM and provider dependencies.
2. Assume the workload-facing process is compromised. A proxy may present an
   upstream key without granting its use on a new host. An MCP listener may submit
   without approving or executing. Minimize [who may assert an Identity](../docs/delegated_authorization.md)
   and check what each receiver can verify. Compare a shared policy implementation
   with a shared watch and process privileges.
3. Identify operations that must exclude each other (e.g. bind a Connection vs
   delete its Identity). Shared storage can give separate roles a transaction.
   Favor consistent recovery over independent restores. Restoring an open Session
   must preserve its deletion guard while that rule applies.
4. Measure whether History, Dispatcher and sampler load diverge before splitting for
   scale. More native Sessions may grow only the first two. Assume Kubernetes RAM
   and disk reports suffice for now. Leave token, cost and bandwidth quotas out.

### Who manages Agentplane resources?

Default to Agentplane-owned storage behind the owning API. Justify exceptions such
as Kubernetes owning the Pod a Sandbox requests. Keep the Git-authored Identity
declaration. The optional [Crossplane provider](../../cluster/providers/agentplane/README.md)
uses the same validation, authorization and lifecycle rules as any caller.
Use [versioned migrations](../postgres/migrate/README.md#postgresql-baselines).
A new baseline needs a separate decision and fresh and deployed schema tests.

For any further Kubernetes retirement, warn before a disruptive roll and give recovery
steps. Verify API reads, writes and cleanup in staging. For credentials, reconnect an
existing Session and run its next turn. Transfer surviving owner references before
removing native writers, readers, reconcilers, watches and clients. Remove switches
from configuration before binaries. Retire CRs, CRDs and RBAC and verify absence.
After the last Kubernetes operation, remove the client, kubeconfig bootstrap, network
access and token mount. Test startup and authenticated use without an API server.

## Service and database review checklist

For each area, record ownership, rebuildable copies, atomic writes and cleanup, then
justify process placement, privileges and optional dependencies. Consult the
[database catalog](../../cluster/cdk8s/agentplane/service_database.py) and
[roles](../../cluster/cdk8s/agentplane/database.py). Separate databases on one
CloudNativePG cluster still lack a shared transaction.

- **Policy and credentials.** Can another binary host PolicyService while protecting
  grant writes and [workload issuance](#where-does-workload-registration-end-and-provisioning-begin)?
  Which objects merit GitOps declarations? [Kubernetes access](#who-owns-requests-for-kubernetes-accounts-and-access)
- **Actions and MCP.** Which approval writes commit together? Should the public listener,
  OAuth and Connection records share the service or store? Which executors need separate
  credentials or isolation? Preserve compute approval and preset discovery through
  [broker replacement](../action_service/orchestration_v1/README.md).
- **Sessions and providers.** Which commands, leases, mail, acknowledgements and
  [subscriptions](#who-matches-observations-and-who-delivers-them) share admission and
  deletion? Compare retained events and settlements, rebuildable views, provider
  continuation and the [sampler outbox](#minimal-sampler-retention).
- **Runtime and executors.** Separate [placement and routing](#which-deployment-routes-a-session)
  from observed backend state. Check which Runtime, journal, harness and workspace data
  must stay local or survive suspension. Compare Pod companions, guest services and
  Firecracker helpers by process and disk access.
- **Proxy and relays.** Decide which duties stay beside a workload or outside the guest
  for Pod sidecars, VM launchers and `haku-gitlab-ci-egress`. [Gateway options](#where-should-the-proxy-run)
- **App, frontend and CLI.** Keep the [app a client](../docs/service_boundaries.md#the-integration-app-is-a-client).
  Find backend owners for any Thread titles, draft revisions,
  replay data, acknowledgements or presets needed without the app. Which browser state
  is disposable? Compare serving static files from the app with independent hosting.
  Check direct CLI configuration and [launch grant editing](../app/frontend/TODO.md#identity-grants-in-the-sandbox-launch-form).
- **Experimental and parked.** After the [Thread trial](thread_spike.md), decide if
  takeover requires its own service and store. Revisit the [Git index](../x/indexing/README.md)
  only on revival. What would justify coupling its clone, rebuildable index or worker to the control plane?

### Who matches observations and who delivers them?

Keep [Dispatcher lifecycle](../controlplane/session_dispatcher/README.md#subscription-management)
and [provider matching](../controlplane/session_dispatcher/README.md#provider-subscriptions)
separate. Actions and Threads publish their own events. [GitHub Observer](../github_observer/README.md)
owns scan progress and checkpoints. Keep separate databases even in staging.
Advance the provider checkpoint after Dispatcher commits delivery. Retry the same key
and bytes across a crash between commits. [Replay coverage](../controlplane/session_dispatcher/dispatcher/provider_integration_test.go)

Decide how much GitHub state authorized watches can share. A and B watch PR comments,
C watches mergeability. Close B before delivery. Only A should receive the comment,
once, even on retry. Miss a webhook and recover a still-visible comment by polling.
Report observed changes, health and last successful reconciliation on the subscription.
A poll cannot recover every edit or a comment deleted between scans. No separate
outage notice is required.

## How should deleting a record treat the records linked to it?

Choose one rule per [kind of link](#four-kinds-of-link) across resources
(operator, December 5). Test [candidate rules](#candidate-rules) against the
[ownership mechanisms](#existing-ownership-mechanisms-to-review) and recovery cases.

### What should stop, and what should disappear?

Start with the operator's goal for each resource. What harm would keeping the record cause
once it can no longer authorize work or cause a controller to create anything? Conversely,
what would we lose by erasing it? Use these cases to decide which operations to offer:

- **Retire an Identity.** A closed Session may still need to show who ran it. Could we keep
  the Identity readable by UID while refusing new binds and revoking existing access? Review
  [which claims should still block retirement](#when-is-a-distributed-identity-claim-worth-keeping).
- **Withdraw Kubernetes access.** Record who lost access and when. Remove or expire
  the [account-use binding](#who-owns-requests-for-kubernetes-accounts-and-access)
  without disturbing other holders. Prevent a standing declaration from regranting
  access. If retiring the account itself, track native RBAC removal separately.
- **Retire a Sandbox.** Prevent wake and reprovisioning, stop compute and preserve undelivered
  journals. Decide separately whether to keep the workspace for recovery or reclaim its storage.
- **Close a Session.** Preserve unread mail, underlying Actions and
  [subscription cancellation](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state).
  [Concurrency coverage remains](task_dag.md#session_close_subscriptions--cancel-subscriptions-on-close).
- **Purge Session data.** If the goal is to erase sensitive content or reclaim space, specify
  which [stored copies](#which-records-can-stay-as-stubs-and-which-data-needs-a-real-delete)
  must go, when, and what evidence of the Session can remain.

For each case, state who can read the retained record, whether it can be reactivated and
what proves the operation finished. If “archive” only hides an item from a list, it cannot
promise that access or reconciliation has stopped.

### When does deletion favor keeping records together?

For each cascade option, name the intermediate state that would be unacceptable and who
could observe it. If two changes must commit together, that favors having one service own
both records in one database. Waiting for both deletions before returning success still
allows other callers to see a partial result.

For example, must a Sandbox and its launcher grant disappear together, or must the grant
only stop authorizing new work when the Sandbox is retired? If authorization checks the
target's live UID at that point, the binding could remain until a sweep removes it. If a
caller can still exercise the grant, explain how to close that window. Compare the cost of
coordinating separate services with moving the records into one transaction.

### Should Agentplane support Kubernetes-style owner references?

Should a caller be able to mark resources for cleanup together by recording an owner's UID
on each dependent? Compare that option with defining cascades per resource kind. For example,
could a coordinator Session own a temporary Sandbox it creates for a worker? What should happen
if another Session starts using that Sandbox before the coordinator is deleted?

For each proposed link, explain why the dependent should share the owner's lifetime, who can
set or remove the link, and whether multiple owners are allowed. Decide separately whether the
owner's deletion waits for cleanup or hands it off durably. For a Sandbox, either path must
account for [what must stop before an Environment can go away](#what-must-stop-before-an-environment-can-go-away).

### Who controls the lifetime of a PolicyBinding?

**Tentative operator preference (2026-12-13):** an Identity could own every PolicyBinding
that names it as the subject, provided the relationship stays 1:N. The
[binding schema](../policy/api/resourcev1/policy_types.proto) gives each binding one subject, so several
Identities cannot share a binding even when they share PolicySets. This proposal excludes
ServiceAccount subjects.

Deletion policy remains open. PolicyService could refuse Identity deletion while bindings
exist or cascade to them. If cleanup must finish before deletion completes, compare a single
transaction with a finalizer that waits for cleanup. A Sandbox could still trigger earlier
revocation of a launcher grant.

The [proposed PolicyBinding Actions](identity_ownership.md#proposed-policybinding-actions)
need a rule for grants that link several records. For example, a launcher grant gives one
Identity access to a worker Environment and Sessions of the worker Identity. What should happen
to the binding when the launcher Identity, worker Identity or Environment goes away? For each
link, decide whether deletion should block, remove the binding or leave it in place, and who
can revoke it while all three records exist. Keep the choice of how to represent ownership
open until those cases are settled.

### Existing ownership mechanisms to review

PolicyService already implements several lifetime rules for PostgreSQL records. Kubernetes
does not collect these records, even when they carry Kubernetes-style owner references.

- **Identity grants.** [Binding insertion](../policy/internal/rpc/sandbox_bindings.go)
  pins the subject in `identity_uid` and sets `identity_owned` when the
  [identity-uid label](../policy/resolution/records.go) matches. The
  [store](../policy/internal/identitystore/policies.go) distinguishes bindings that
  block Identity deletion from owned bindings removed in the deletion transaction.
- **Sandbox launcher grants.** The [writer](../policy/internal/rpc/launcher.go)
  puts a Sandbox owner reference on both the PolicySet and PolicyBinding. For an Identity
  subject it **also** sets the ownership label on the binding. Deleting that Identity can
  therefore remove the binding while the Sandbox and PolicySet remain. In the other direction,
  the [owner sweep](../policy/internal/controller/database.go) treats a deleting
  Sandbox as live until its exact UID is gone. It retains a record if any recognized owner
  is live and defers collection on lookup errors. It does not count the Identity label as an
  owner reference.

**Direction:** converge on one ownership model. Choose one authoritative way to express
ownership and plan how to migrate existing records and retire competing sources of truth.
Cleanup may still use a local transaction or a cross-service sweep. Both should derive the
same decision from the same links.

Test both deletion orders for the launcher grant: should losing **either** party
end the grant, or should it survive until the **last** owner disappears? Simply moving the
Identity label into the owner list could change that answer. Specify what happens to the
remaining PolicySet, who can [revoke the binding](../policy/internal/rpc/identities.go)
while both parties exist, and how to keep a same-name replacement from inheriting a grant.

### Stuck Sessions and Sandboxes

[Staging evidence and prior incidents](../debug/2026_12_12_staging_wedges.md)

On 2026-12-11 the operator reported several stuck Sessions and Sandboxes in the app.
The [one-off cleanup](../debug/2026_12_12_staging_wedges.md#one-off-cleanup) found two failed Sessions still open
on a deleted Sandbox and no pending Sandbox deletion. For each example, compare what the app
offers with the state each service reports. Identify the requested transition, what prevents
progress, who can retry it and what the operator can safely do if that owner never returns.

Review [reachable Session states](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states)
against [Sandbox deletion policy](session_lifecycle.md#deleting-a-sandbox-with-open-sessions)
and [cleanup ownership](#what-must-stop-before-an-environment-can-go-away).
Which combinations are temporary, and which need a recovery path?

### What each delete does today

| Deleting                    | Linked record                                                      | Today                                                                                                                                                                                                                                                                                                |
| --------------------------- | ------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Identity                    | PolicyBindings it owns                                             | Removed in the delete transaction.                                                                                                                                                                                                                                                                   |
| Identity                    | An unowned PolicyBinding naming it, a live WorkloadCredential      | Delete refused.                                                                                                                                                                                                                                                                                      |
| Identity                    | A Sandbox, Session or bound Connection with a claim                | [Claims](#when-is-a-distributed-identity-claim-worth-keeping) block deletion. Closed Sessions on live placements and open Sessions retaining detached input still hold claims.                                                                                                                       |
| Identity                    | Historical attribution, including retained Sessions without claims | Keep the UID for authorized reads.                                                                                                                                                                                                                                                                   |
| Identity                    | Its Crossplane declaration                                         | The declaration's finalizer waits while the delete is refused.                                                                                                                                                                                                                                       |
| Sandbox                     | Pod or VM, state PVC, WorkloadCredential and certificates          | The controller waits for workload removal, deletes storage, revokes the credential and removes the Sandbox row.                                                                                                                                                                                      |
| Sandbox                     | PolicySets and PolicyBindings it owns (launcher grants)            | Removed by the Policy Controller's next owner sweep, after the Sandbox is gone.                                                                                                                                                                                                                      |
| Sandbox                     | Its running workload                                               | Delete refused until the Sandbox is suspended.                                                                                                                                                                                                                                                       |
| Sandbox                     | Sessions hosted on it                                              | App blocks deletion with open Sessions. [Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states) preserves admission. Eligible native input waits for handoff. [Notices wait](task_dag.md#mailbox_notice_deleted_environment--resolve-notices-without-a-live-placement). |
| Sandbox                     | Its Identity                                                       | Kept. Settled: deleting an environment never deletes its Identity.                                                                                                                                                                                                                                   |
| Environment template        | Sandboxes with its UID                                             | Allowed. A stopped Sandbox fails its next start with `TemplateNotFound` until explicitly repointed to a current template UID.                                                                                                                                                                        |
| PolicySet, EgressCredential | Bindings, rules and grants referencing it                          | Allowed today. UID-pinned references leave dangling links; same-name records do not satisfy them. The 2026-12-12 postflight found no legacy set-name lists/maps or incompatible rows after migration 23; retain the direct-reference rollback boundary until its supported readers are confirmed.    |
| Connection                  |                                                                    | No delete. Unbind revokes its grants; Action requests it already made are still decided and dispatched.                                                                                                                                                                                              |
| Session                     |                                                                    | No delete. [Close](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state) holds the queue, preserves the mailbox and cancels subscriptions.                                                                                                                                  |

[`DeleteIdentity`](../policy/internal/rpc/identities.go) · [Owner sweep](../policy/internal/controller/database.go) · [Sandbox deletion](../controlplane/environments/SPEC.md#deletion) · [`EndSandbox`](../controlplane/session_dispatcher/internal/store/terminal.go) · [`UnbindConnection`](../mcp_edge/api/connection/connection_service.proto)

### Four kinds of link

1. **Ownership.** The linked record exists only for the deleted one: a Sandbox's Pod and PVC, a
   launcher grant, an Identity's own bindings. Every delete already cascades these. They differ only
   in timing: one transaction where both share a database, a finalizer or a later sweep otherwise.
2. **Live use.** A workload, Session, bound Connection or registration
   can hold an Identity claim. Sandbox deletion requires suspension.
   An open Session may outlive its placement.
3. **Configuration reference.** A record refers to a target whose availability affects its next
   action: a binding's PolicySets, a rule's EgressCredential, a
   Sandbox's template, an unowned binding's Identity. UID-aware references stay pinned and do not
   adopt a same-name successor; an unowned binding blocks deleting its pinned Identity. The
   documented direct-reference rollback boundary remains a rollout constraint for policy set
   references.
4. **Attribution.** History, Action requests, egress decisions and mailbox senders record who did
   something. Nothing blocks on them and nothing deletes them. They keep the UID, or the name where
   [no UID is stored](#where-a-name-is-the-durable-reference).

### Which records have independent utility?

Operator direction, 2026-12-14:

- **Inbox:** treat the inbox as part of one Session. Consider using the Session ID as
  the inbox ID everywhere. Defer standalone or shared inboxes until several Sessions
  actually need to receive messages jointly.
- **Subscription:** require a delivery destination. [Subscriptions](../subscriptions/docs/api.md)
  already target a Session by ID. A stopped Session still has an inbox, even if it
  cannot process a message immediately.
- **Policy binding:** require a current subject. A binding has no independent use once
  its subject is gone. A new Identity with the same name cannot inherit the binding.

These dependencies leave a choice on deletion: remove dependent records with their target
or require their removal first. Retaining evidence of earlier deliveries or grants is a
separate question.

**History** records work Agentplane executes. Those records can remain useful after
execution ends. There is no expected use case for third parties to submit histories of
work they execute outside Agentplane.

### Candidate rules

- **Ownership: cascade, finished before the owner's delete completes.** Inside the delete
  transaction where both share a database, otherwise in the owner's finalizer, which would take over
  the launcher-grant sweep. Why: an owned record means nothing alone, refusing would make operators
  delete records they never created, and a completed delete should leave nothing behind.
- **Live use: one rule for every target, refuse or revoke.** Refuse names the users until they stop,
  as Identity claims do today. Revoke lets the delete proceed and holders fail closed on the dead
  UID. A service could refuse by default but allow an explicit cascade that stops users first. Identity
  deletion's choice is "Decide later"
  ([`RECORD_COLOCATION_DESIGN`](task_dag.md#record_colocation_design--which-records-share-a-database-or-service)).
  Compare both with detachment. Refusal keeps the Sandbox. Stopping a
  detached Session rules out native recovery.
- **Configuration reference: refuse while referenced.** Why: once references hold
  [UIDs](#what-the-direction-changes), a dangling reference never recovers, so allowing the delete
  only moves the failure to the referrer. Policy referrers and targets share PolicyService's
  database, so one transaction checks them. Costs: Kubernetes RBAC lets a RoleBinding name a missing
  Role, so this differs from it. A Git commit that removes a record and its referrer converges only
  as Crossplane retries the refused delete. Templates need the same check in EnvironmentService once
  both records live there.
- **Attribution: never block, never cascade.** Keep the UID and show the record as deleted. Why:
  history must outlive what it describes, and a block from history would make deletion impossible.
- **Every delete can preview its effect.** A `validate_only` delete, as `DeleteIdentity` already
  offers, names what refuses it and what it would remove. The web UI shows that answer instead of
  its own checks, which
  [disagree with the server](identity_ownership.md#three-delete-checks-that-disagree). Why: the
  record's owner is the only one that sees every link. The frontend decides whether to ask for
  confirmation. The service checks the requested operation against current links at deletion time.

### Should a deleted Identity stay readable as a deactivated record?

The operator, December 5: "one thing i wonder: should we maybe keep around deactivated identity
records, for things like "yes this identity used to exist like 2 months ago for a one-off sandbox
but it's been deactivated"?"

PolicyService already keeps the row. `DeleteIdentity` sets `deleted_at` and keeps the UID, name,
description and creation time, and nothing prunes it. The unique name index covers live rows only,
so a new Identity can take the name while each earlier incarnation keeps its own row. Only
Identities deleted since PolicyService's database became the store have one. Nothing reads these
rows back: `GetIdentity` looks up live names, `WatchIdentities` lists live records and reports a
deletion only for UIDs the reader holds, and the web UI lists live Identities.

[Identity table](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/policy_controller/internal/identitystore/migrations/00019_baseline.sql) · [Store](../policy/internal/identitystore/identities.go)

Showing deactivated Identities would take:

- A read by UID that also returns deactivated records with their `deleted_at`, for the web UI and
  History. Deactivated incarnations can share a name, so a read by name lists them by UID.
- No change to `identitycache` or any authorization path: a deactivated UID still counts as absent,
  so the record serves attribution only.
- A decision on reactivation. Recreating the name gives a new UID today. Bringing back the same UID
  would restore authority to every Connection and Session still pinned to it.
- A retention rule only if the table grows; the rows are small.

Either live-use rule fits. Under refuse, the Identity is deactivated once its users let go; under
revoke, at once. Attribution links then resolve to the deactivated record instead of to nothing.
Environments could keep deactivated records the same way once theirs move to the database.

### Which operations assume the caller runs in a Sandbox?

**Direction, December 11.** Identify a message sender by the authenticated Identity UID.
A Sandbox can tell the recipient where the sender ran. It should be optional provenance.
Two Sandboxes can share one Identity, and an Identity can act without either. Never infer
an old sender UID from a current name or let a caller supply its own verified provenance.

**Direct messages.** [Dispatcher admission](../controlplane/session_dispatcher/dispatcher/mailbox.go)
rejects caller-supplied attribution from an Identity workload. It takes the sender Identity
from authentication and requires a named Sandbox controller owner even when the recipient
Session runs as that same Identity. The trusted service path supplies the sender and Sandbox
name itself. Both the [store](../controlplane/session_dispatcher/internal/store/mailbox.go) and the
[mailbox schema](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/session_dispatcher/migrations/dispatcher/00042_baseline.sql) require the
name. Only the Sandbox UID is optional today.

- **Sender and receipts.** Within a Session mailbox, the sender Identity name and UID scope
  the pending-message quota and idempotency key. An authorized retry from another Sandbox
  with that Identity, key, body and `from_session` label returns the original entry and its
  original provenance. Changing the body or label conflicts. An Identity caller retrieves
  a receipt by message ID and sender Identity pair, independent of the sending Sandbox.
- **Recipient.** The Session's execution Identity can send to itself without a grant.
  Other senders need `send_message` under `session_inbox_access`. Dispatcher checks the live
  Environment against the Session's Sandbox UID and evaluates the target and inbox tags.
  Removing the sender owner check would expand admission even for self-mail. Decide who may
  send to an unattached Session before changing these rules.
- **Optional provenance rollout.** After the sender policy decision, relax the storage check
  and both append paths together. Make the [CLI](../cli/internal/notifications/mailbox.go)
  and [App](../app/frontend/notifications/notification_status.tsx) omit the Sandbox label
  when absent. Keep caller-supplied attribution forbidden for Identity workloads.

**History writers.** [Runtime ingress](../history_service/internal/ingress/ingress.go)
takes the writer Identity from authentication and the execution Sandbox UID from the
WorkloadCredential's controller owner. [History](../history_service/README.md#session-writer-and-execution-sandbox)
pins both on first push. Central Sessions use the sampler service writer and announced
Sandbox. Reassignment needs an authorized change of execution host that fences the old
writer; sharing an Identity does not authorize a second host to append.

**Launcher grants.** [PolicyService](../policy/internal/rpc/launcher.go)
checks the launcher Identity UID as the grantee. The launched Sandbox owns the grant's
lifetime and is the exact target for mail. Session read, control and create grants target
the child execution Identity, so their scope can include other Sessions of that Identity.
Create also grants Environment read and bind for the exact Sandbox and bound Identity.
Preserve those placement and cleanup checks when decoupling Session lifetime from its host.

[Follow-up inventory](task_dag.md#identity_subject_audit--find-operations-that-assume-a-sandbox-caller)

### What has to survive a mailbox append retry?

The Dispatcher can commit a mailbox entry and lose the reply before the provider records its
progress. Both the [Action source](../action_service/internal/subscriptions/provider.go)
and [GitHub fanout](../github_observer/internal/sources/github/publication/fanout/deliveries.go)
append before advancing their source checkpoints. Replaying that work is safe because
[`AppendMailboxEvent`](../controlplane/session_dispatcher/internal/store/mailbox.go) looks up the Session,
provider and source event key in the same transaction that assigns the mailbox cursor. Equal
payload bytes reuse the entry and add any newly matching subscription; different bytes under
that key are a conflict. Acknowledging a cursor does not delete the entry.

**Decision:** Notifications keeps track of how far each subscription has read. The Dispatcher
stores the provider and its source event ID on the mailbox entry. On retry, it uses
`(session_id, provider, source_event_key)` to find the original entry and return its cursor.
Expiring a GitHub webhook body also need not expire a mailbox copy that the
Session can still read.

This matters if we add mailbox retention. Deleting an acknowledged entry while the mailbox
still accepts appends would also forget its key: a late replay could acquire a new cursor and
wake the Session again. Before reclaiming entries, decide whether to stop appends permanently
for that Session, bound the source replay window, or retain enough information to recognize
a replay and reject a conflicting payload. History projection retention does not settle this
choice: the Dispatcher answers the append from the mailbox.

### Which records can stay as stubs, and which data needs a real delete?

**Operator preference, December 13.** Prioritize reclaiming the gigabytes used by History
and the central sampler. A full purge that removes the Session record itself is acceptable,
as is retaining a small stub after removing its content. Neither option is required.
For small records such as Sandboxes and Identities, soft deletion is an acceptable default
where it simplifies the design. A separate purge for housekeeping is lower priority.

Today on `devel` nothing deletes a Session's bulky data:

- History deletes rows only to repack raw events into blocks, drop streamed deltas once their
  completion settles, and replace projection rows. No path removes a Session's history.
  [History compaction](../history_service/internal/storage/compact_history.go)
- The central sampler deletes rows to repack journal blocks and to clear working state such as
  drained notifications. None removes a Session. Its one Session delete was a migration that dropped
  Sessions from before Identities.
  [Sampler repack](../sampler/internal/sessionstore/compact_journal.go)
- The Dispatcher has no Session delete, so commands, receipts and mailbox entries stay.
  [`SESSION_AND_INBOX_LIFETIME`](task_dag.md#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes)
  owns explicit deletion and says to preserve unread entries and History until then.
- A native harness can use a [managed HarnessStore](session_environment_model.md#derive-store-assignment-from-the-volume-reservation).
  Deleting the host releases its reservation and preserves the managed Volume. Sandbox-owned
  state follows host deletion. History retains exported entries in either case.

A candidate split, for review:

- **Small records stay deactivated.** Identity and Environment rows remain as the stubs
  that attribution links resolve to: UID, name, owner, and creation and deactivation times.
  Wherever names must be unique, enforce uniqueness only among live records in the same scope,
  as [Identity already does](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/policy_controller/internal/identitystore/migrations/00019_baseline.sql).
  Reusing a name creates a new UID. Historical links still resolve to the old UID.
- **Purge Session content to reclaim space.** Trace context items, tool outputs and provider
  requests and responses kept for debugging through both stores, including journals, packed
  blocks and derived views. Compare deleting the Session entirely, so old links return
  “not found”, with keeping a stub that shows “content purged”. In either case, verify
  that the underlying payloads are gone and measure space reclaimed in each store. Hiding
  the transcript while keeping a full copy for replay would defeat the goal.
- **Decide the trigger separately.** Compare explicit purge with expiry after a Session stops.
  Decide separately how to retain mailbox entries and other records outside History and the
  sampler. Closing a Session need not erase its content.
- **Retention is separate from the link rules.** Deleting an Identity still never removes History,
  but History's own retention rule can.
- **One owner finishes a delete** that spans services when another is down.
  [Delete one Session by ID](#delete-one-session-by-id)

### Still open

- Refuse or revoke for live use, for Identities and Environments alike.
  [Sandbox with open Sessions](task_dag.md#sandbox_delete_open_sessions--what-deleting-a-sandbox-does-to-its-open-sessions)
- Whether configuration references refuse.
  [Policy records](task_dag.md#policy_delete_referenced--what-deleting-a-policy-record-that-others-name-does)
- What deleting a Session removes, and whether its History is owned or attribution.
  [Delete one Session by ID](#delete-one-session-by-id)
- Whether deactivated Identities become readable, and to whom.
  [Deactivated records](#should-a-deleted-identity-stay-readable-as-a-deactivated-record)
- How long to keep Session data, what triggers a purge and whether to retain a stub.
  [Stubs and bulky data](#which-records-can-stay-as-stubs-and-which-data-needs-a-real-delete)
- Where a check that spans services runs: claims, a finalizer marker, or a foreign key in a shared
  database. [Identity claims](#when-is-a-distributed-identity-claim-worth-keeping)

[Task](task_dag.md#linked_delete_rules--one-deletion-rule-per-kind-of-link)

## Environment placement and execution

### Which deployment routes a Session?

[Sessions](../controlplane/README.md) serves Dispatcher and EnvironmentService on `sessions:8080`. A delivery worker holds a Session lease. The Sandbox owner reconciles workloads, binds incarnations and publishes assignments. [Schema ownership](../controlplane/session_dispatcher/README.md#schema-changes).

For hosted Sessions, Dispatcher calls HarnessHost through [Runtime Gateway](../runtime_gateway/SPEC.md) on `runtime-gateway:8082`. For central Sessions, Dispatcher calls Sampler directly. Sampler uses the gateway for Executor operations. The gateway also relays controller lifecycle calls and observations. A restart loses local connections without moving Sessions or authorizing replay.

### Control plane, Kubernetes backend and Runtime gateway

Use the [component diagram](control_plane_components.md) to review proposed interfaces against [current routing](#which-deployment-routes-a-session).

- **Control plane.** Keep distinct
  Session and Environment APIs. Only this component accesses the shared PostgreSQL database for
  Sessions, Environments and Volumes. It owns desired state, backend assignment, reservations,
  admission, wake policy and placement.
  Crossplane can submit declarations through the management API.
- **Kubernetes backend inside the control plane.** Keep the reconciler as Go code with
  direct Kubernetes clients. Management supplies pinned inputs from Environment records. It renders templates,
  manages Pods, VMs and claims, and interprets native watches. Preserve workload UIDs,
  attachments and resource readings for diagnosis. Expose guarantees to placement: a cold
  restart with retained disks cannot satisfy a requirement to preserve processes.
- **Runtime gateway.** Authenticate callers and Runtimes, maintain connections, observe boot
  identity and readiness, and fence calls to the intended incarnation. Forward native
  `HarnessHost` calls from Dispatcher, `Executor` calls from the sampler and lifecycle calls
  such as Quiesce. Report Runtime observations separately from infrastructure status. Handling
  workload traffic requires neither Kubernetes management authority nor database credentials.

The whole control plane can exercise its Kubernetes ServiceAccount permissions. Limit
those grants to the necessary operations and namespaces. Have cluster administrators
enforce workload restrictions independently through admission policy, including which
ServiceAccounts and Secrets a Pod may use. A separate provisioner would make sense if
a cluster owner needed independent authorization or the API server were unreachable
from the control plane. Neither requires defining a universal provisioning protocol now.

#### Where the transaction ends

[Wake debit and generation](../controlplane/session_dispatcher/README.md) commit together. For a native Session's [store reference](session_environment_model.md#derive-store-assignment-from-the-volume-reservation), consider checking the reservation against concurrent teardown in the same transaction. Keep Session identity and provenance
after the Environment is gone. A commit cannot prove that a process stopped or a disk detached.
Before reuse, reconcile Runtime shutdown evidence and the backend's storage release evidence.

After a commit, reconcile the latest desired generation against live resources.
Recheck ownership and UID pins before mutations and resynchronize after watch gaps.
A failed read never proves removal. Volume creation already uses [durable allocation recovery](control_plane_components.md#storage-and-recovery) across provider calls.

Use authenticated gRPC for the Runtime gateway. The control plane authorizes registration
and incarnation changes. Gateway replicas [watch assignments](../controlplane/environments/internal/service/SPEC.md#runtime-assignments) independently. The Sandbox owner binds the workload. Operators can inspect expected endpoints even when all replicas are down. Losing a connection proves neither shutdown nor safe takeover. Define
replacement and revocation before supporting Runtime-initiated connections.

#### Provisioning and connection direction are independent

Today Environments and the Runtime Gateway dial managed Runtimes. A future Docker backend could use the Docker
API whether the gateway or Runtime dials. A user could instead enroll a
laptop and start a process that authenticates to the gateway and announces its capabilities,
with no provisioner at all. A name alone cannot claim an existing registration. Disconnecting
leaves the registration intact; revoking it grants no right to erase the laptop's files.
Expose start, wake, storage and transfer operations only where supported.

Test the boundary without Kubernetes: run the control plane with PostgreSQL, an in-process
fake backend and a local Runtime through the gateway. Exercise shutdown,
reconnect and stale reports during store transfer. Separately test an enrolled Runtime without
a provisioner and, once supported, a central chat Session without any Environment.

### What is an Environment across backends?

An **Environment** is the durable target a Session selects. Its registration holds its UID,
name and acting Identity binding. A Session can select it before a runtime connects and keep
targeting the same UID after the runtime disconnects or restarts.
The runtime reports readiness when it attaches. A request to start or stop compute is optional.
A locally started process should be able to attach without a Kubernetes object.

**Records.** Sandbox records and templates are rows in the Environment schema
([Environments](../controlplane/environments/README.md)); Kubernetes owns the concrete Pods or VMs and reports
their state. Git-authored `EnvironmentTemplate` declarations write through EnvironmentService; an
Environment kind is [`ENVIRONMENT_DECLARATIONS`](task_dag.md#environment_declarations--declare-environments-through-crossplane).
The operator chose (December 4) to start with today's monolithic record and revisit granularity
after the move. Splitting registration, credential binding, attachment and provisioning intent
remains open.

**Open design question.** Which parts need their own records? For example, an optional field on
the Environment could express the desire to run managed compute. Giving a provisioning request
its own ID would let a caller refer to an earlier request after a new one supersedes it. Do we
need that operation? Similarly, readiness can be learned from a reconnecting runtime. Which
attachment facts must a replacement replica remember to avoid routing commands to a stale runtime?
The answers inform the API, table layout and owning service.

Prefer **Environment** in the design and phase out “Sandbox” as terminology permits.

**Decided, 2026-12-14.** Persistent storage has its own lifetime. Operators can provision,
keep and delete storage without attaching compute. Releasing a Pod, VM or Firecracker
microVM leaves the workspace and any persistent harness state intact.

**Selected direction: Environment as a composition.** Keep the named Environment.
It brings together an Identity, compute configuration and references to independently
managed storage. Start with one **Volume** resource with a purpose, `Workspace` or
`HarnessStore`. Purpose describes what the data is for; layout describes how a backend
can mount it. Replacing the workspace changes one Volume reference. Hosted Sessions
still need the original harness data to resume.

**TODO (`LINKED_DELETE_RULES`):** Should the App's Environment deletion dialog offer an
unchecked "Also delete Volumes" checkbox? Show which workspace and harness store would
be deleted and let the operator keep either one. Consider whether the App can request
each selected Volume's deletion after the Environment releases it, and how to report
any Volume that remains because another Environment attached it.

**[Independent Volumes](../controlplane/environments/internal/service/SPEC.md#independent-volumes).** Environments Postgres records the Volume ID, purpose,
desired configuration and exact backing reference. Kubernetes answers whether the
referenced PVC still exists. Extend the [current claim UID and layout checks](../controlplane/environments/SPEC.md#state-pvc)
to independently managed Volumes. Show the last observation and its age separately
from the operator's intent to keep or delete the Volume.

- Before the first binding, report provisioning. Once bound, check the claim in the service's
  configured cluster by namespace, name and UID. Even a matching PVC can be pending, terminating or lost.
  A bound claim alone cannot establish that a harness can read its database.
- If Kubernetes confirms the pinned claim is missing or a different UID occupies the
  name, report that the original backing is unavailable. Preserve the reference for
  diagnosis. Never silently provision an empty replacement, adopt the new claim or
  delete it during cleanup. The underlying data may still be recoverable.
- If the API is unreachable or access is denied, report unknown with the reason.
  Recheck before a new attachment and use a UID precondition for deletion.

For example, delete a harness PVC while compute is stopped, then create an empty PVC
under its old name. A wake must explain why the Session cannot resume and leave the new
claim untouched. The Session and its retained History remain addressable.

How should the operator distinguish an intentionally idle Environment from one waiting
for a requested compute instance to start?

**Proposal for replacing shared compute (2026-12-14).** Can [hosted Sessions](session_environment_model.md#session-relationships)
resume on replacement compute using the Environment's Volume references and shared
acting Identity? A provisioner could select a compatible template,
recheck the Identity UID and authorization, and issue a fresh workload credential for
the replacement compute. Decide when a default template suffices and when the operator
needs to pin one.

Test this with two Sessions that share a harness store and wake simultaneously. Both
should reach one replacement host. Could the store ID coordinate those requests even
after a workspace change? A stale request naming the old workspace must not start a
second host against the same store.

**Decided, 2026-12-14.** Manage workspace and harness storage independently. An operator
can delete a workspace and attach a fresh one while retaining the native Session stores.

**Preferred grouping:** one harness storage object per Environment that hosts Sessions.
One Codex app-server already serves multiple Sessions there. A single PVC could hold both
its database and the Claude Code data for all hosted Sessions. Each harness keeps its own
files, but the operator manages their storage together, separately from the workspace.
Keeping either store alone should not [block Identity deletion](identity_ownership.md#3-deleting-an-identity).

**Replace the workspace while keeping harness storage.** An operator wants to reclaim
disk space by deleting a large shared workspace, then resume the same hosted Sessions
with a fresh workspace. This gives the Codex and Claude Code stores a reason to outlive
both compute and workspace files.
How would each resumed Session learn that files it remembers may no longer exist?
Attaching a different existing workspace would be a useful option later, but has no
immediate use case. A fresh workspace requires neither moving nor forking an existing one.

Defer tracking which Identity previously used a workspace. If operators need help avoiding
accidental exposure of sensitive files, the app could show that information when attaching
a workspace. Prior use would neither grant nor block attachment.

Use [quiescence](#what-must-stop-before-an-environment-can-go-away) to test proposed object
boundaries. For each part we could replace or delete independently, ask which work must stop
and which obligations survive. Could a separate Session host record track responsibility for
local journals until History acknowledges them, even after the Pod is gone? Compare that with
tracking the same obligations on the Environment record.

The Sandbox UID still fences Dispatcher placement and is retained in History. The controller seals
Sessions and deletes workload resources by UID label before removing the Sandbox row; it does not
rely on Kubernetes garbage collection. [Environments](../controlplane/environments/README.md#design-notes)

With Identity claims enabled, Environments registers its Sandbox claims with PolicyService.
PolicyService refuses Identity deletion while a claim exists, and the owner periodically syncs
its claims across the database boundary. [Identity claims](../policy/SPEC.md#identity-claims)

Consider two ways the same Environment could become available. In one, Agentplane is asked
to keep it running; a provisioner creates the Pod or container. In the other, an operator
registers the Environment, obtains a workload credential and starts the runtime locally.
The runtime authenticates and reports ready for commands in either case. Docker could be
used either way: the important distinction is who is responsible for starting it.

Distinguish the durable Environment registration (which Environment Sessions address), the
credential binding (which peer may attach to that UID), the current runtime attachment
(which instance is reachable and ready), and optional provisioning intent (what to create
or stop and which backend object fulfills it). These have different lifetimes: a certificate
can rotate without changing the Environment, and a runtime can disconnect without its process
having exited. For an externally started runtime, report that it is unreachable and await
reconnection. Only a provisioner that owns a running-state request should consider creating
a replacement, after checking the substrate. This distinction need not imply separate services.

If we add a Crossplane declaration, start with existence and configuration. Leave suspend and
resume to lifecycle operations; a later Git reconciliation should leave an operator-suspended
Environment suspended. A successful resume request and an Environment ready for a Session are
distinct observations regardless of backend.

**Automatic idle suspension is optional in the design.** The operator rarely uses it.
If it complicates a proposed lifecycle, compare what we could simplify by dropping it
with what manual suspend, resume and safe shutdown would still require. No removal is planned.

#### When does an Environment need running compute?

Today an operator creates an Environment first and manages its lifecycle separately from
the Sessions that use it. Explicit controls made the transitions easier to reason about.
Keeping compute running with no active Sessions may be convenient, but the operator does
not require it. Whether an Environment needs to exist before its first use is also open.

**A workspace is useful without allocated compute.** An operator pauses work for a few
days and releases the Environment's CPU and RAM. On return, they should be able to resume
the same hosted Session with both their workspace edits and the Codex or Claude Code
harness state intact. Both must survive compute removal, even if stored separately.

Compare explicit control with creating an Environment on the first request to host a
Session and releasing compute when the last Session closes or all Sessions go idle.
How would an operator tell why compute stayed up, stopped or restarted, especially if new
work arrived during shutdown?

An [Action box](#could-an-action-box-be-an-execution-only-environment) could use the same
provisioning path without ever hosting a Session. A build running there still needs compute
even with zero Sessions. Conversely, a caller might finish with the box long before its
Session closes. What signals that the caller is done, and who cleans up if it disappears?

#### What must stop before an Environment can go away?

**Open design question.** Why should deleting an Environment require one operation that
coordinates compute shutdown, Session admission, journal sealing and delivery to History?
For each dependency, name the guarantee that would fail without it. Compare the current
[deletion protocol](../controlplane/environments/SPEC.md#deletion) with a design where each owner can
finish its own work after another owner goes offline.

Consider whether hosting Sessions has a lifetime of its own alongside registration,
credentials, runtime attachment and provisioning. Test the split against three cases.

- **Unused Environment.** What durable evidence rules out local work and Session journals once
  concurrent starts are fenced? Could deletion finish without starting a Runtime to seal them?
- **Execution only.** Compare an [Action box](#could-an-action-box-be-an-execution-only-environment)
  with an Environment where a central Session runs commands while its harness lives elsewhere.
  Who stops new execution, accounts for outstanding commands and reports uncertain outcomes?
  What evidence lets us skip Session quiescence even if an earlier Runtime hosted a harness?
  What happens to the central Session when it loses this executor?
- **Hosted a harness.** Which local state must survive compute shutdown? Could the host hand
  off a sealed journal for independent delivery to History? What evidence would allow storage
  reclamation if delivery stalls or a previous incarnation cannot return?

An empty list of open Sessions cannot rule out a prior journal or an in-flight start.
Distinguish stopping compute, detaching a host, deleting a registration and reclaiming
storage. For each, identify what must complete synchronously, what can finish later and
who can recover after a crash. This review leaves the object boundaries and protocol open.

#### Sketch: two ways to start an Environment

The rows illustrate responsibilities in two example workflows. They can share API objects,
tables and services. The operator registers an Environment once. Sessions target its UID even
when there is no runtime connected. [Environment record task](task_dag.md#environment_record_granularity--reconsider-the-environment-records-granularity)

| Concept                         | Example fields                                                                                            | Source of truth                                                                |
| ------------------------------- | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| Environment                     | UID, display name, acting Identity UID; derived availability and current attachment                       | Operator chooses the binding; availability follows the attachment.             |
| Runtime credential registration | Environment UID, authorized SPIFFE subject, trust domain, revoked state                                   | Agentplane authorizes attachment; an issuer issues and renews the certificate. |
| Runtime attachment              | Environment UID, runtime instance ID, attachment generation, last seen, command readiness, capabilities   | Runtime reports readiness; Agentplane observes connection loss.                |
| Provisioning request (optional) | Environment UID, backend, template or image, desired running state; observed backend object UID and phase | Operator requests lifecycle changes; provisioner reports what it observes.     |
| Backend object (when managed)   | Pod UID and phase, or container ID and state                                                              | Kubernetes or Docker owns the concrete instance.                               |
| Session                         | Session UID, target Environment UID                                                                       | Dispatch resolves the current attachment when it needs to deliver a command.   |

For workload calls to Agentplane services, including the egress proxy, verify the peer's
SVID and resolve its SPIFFE subject through the active credential registration. That
registration identifies the Environment and the acting Identity UID it was issued for.
Authorize the request using that Identity's current policy. For example, the runtime for
`local-dev` can use a GitHub credential only where its acting Identity has a matching grant.
On rebind, refuse credentials from the previous binding; an old runtime must not acquire the
new Identity's grants merely because the Environment UID stayed the same.

Use [changing Identity together](identity_ownership.md#changing-identity-together) to test
the boundary between Sessions and Environments. Which binding changes must commit together,
and what must happen outside that transaction before work can use the new Identity?

A replacement process qualifies as a successor when it proves possession of the private key
for a valid SVID authorized by the Environment's current credential registration. Certificate
renewal need not preserve the old certificate serial number. Two processes can both satisfy
this check; authentication alone does not choose a command destination. One option is to
make the most recently accepted attachment current and fence its predecessor by generation.
A command already delivered to the old attachment can still have an unknown outcome.

- **Managed Pod:** register `build-box` (UID `env-17`) and authorize its runtime credential.
  A provisioning request for `env-17` asks Kubernetes to run the build image. The provisioner
  reports Pod `pod-81` running. Availability is still `AwaitingRuntime` until authenticated
  instance `rt-9` attaches and reports ready. A replacement Pod gets a new Pod UID and
  runtime instance; the Environment UID remains `env-17`.
- **Local process:** register `local-dev` (UID `env-24`) and authorize its runtime credential.
  Availability is `AwaitingRuntime`; there is no provisioning request. The operator starts
  the process, which attaches as `rt-3` and reports ready. If it disconnects, availability
  becomes `Unreachable`. Agentplane can keep the Session targeted at `env-24` without
  promising to start a new process or replay a command with an unknown outcome.

**Proposed test fixture:** give operators and tests the same way to start the Environment
Runtime on a machine outside Kubernetes. A test starts the real process with a temporary
workspace and a test workload credential. With no cluster or Kubernetes API available,
have a Session execute a command through Agentplane and read back a file it wrote. Stop
the process and verify that the target becomes unreachable. Restart it and verify that
the Session can use the same workspace through the new authenticated attachment.

**Decided for trusted tests (2026-12-14).** The Runtime and local proxy can run as
ordinary processes without Docker or Kubernetes. Use test credentials only. A request
sent through the proxy can exercise authentication and egress policy. This fixture
provides no isolation from host files or processes and cannot enforce proxy use or
protect the proxy's credential from the workload. Use an isolated fixture to test
those guarantees. Support for this mode outside tests remains open.

Build on the [standalone Runtime tests](../env/e2e/README.md). Move command, file and
reconnect tests that need only this path off the cluster. Keep cluster tests for Pod
provisioning, credential mounts and volume lifecycle.

#### Which target does a caller need for a command or a turn?

A hosted harness runs the agent loop for a **Session**. For example, one Codex app-server can
host several Sessions, while Claude Code runs a process per Session. An execution backend runs
commands and handles files in an **Environment**. Agentplane's native executor and upstream
`codex exec-server` are implementations. A hosted Codex Session can use a separate executor.

An Environment can serve as an executor without ever hosting a harness. For example,
the [central sampler](../sampler/SPEC.md) runs the Session loop and uses `exec_command`
to run a command in the Environment's shell, such as Bash. An external MCP agent can
also use a shell while its conversation runs elsewhere.
[Session role boundaries](session_environment_model.md#role-boundaries-and-routing) · [Execution backends](../env/runtime/execution/README.md#backend-configuration)

Runtime already distinguishes these. Dispatcher delivers Session commands through `HarnessHost`.
Runtime reports harness process IDs and their hosted Sessions in operator diagnostics. The typed
`Executor` returns an execution-session ID and scopes process handles to an executor incarnation.
A backend restart can invalidate a process handle while the Session still targets the same
Environment UID. Retrying a command with an unknown outcome can run it twice.
[HarnessHost status](../harness_host/README.md#session-status) · [Executor contract](../env/runtime/execution/executor.proto)

**Decision for the initial API.** A caller addresses a shell command to an Environment UID.
Runtime selects the execution backend. For example, an MCP agent running a build supplies the
same Environment UID whether Runtime uses the native executor or `codex exec-server`.
There is currently no use case for choosing an executor within that Environment. Revisit a
public executor resource if a caller needs to select or authorize one independently. An
Environment can advertise the operations it supports so callers can discover where to run a build.

A turn is addressed to a Session UID. Two Sessions sharing a Codex app-server can already
receive input independently. Harness placement and process diagnostics remain open for review.
[Harness placement decision](task_dag.md#runner_harness_objects_design--decide-process-diagnostics-and-placement-policy)

#### Could an Action box be an execution-only Environment?

**Operator direction, 2026-12-26.** Unify Action boxes with the machinery that makes
Environments, "or at least from similar legos", so that Environments and Action-Service-launched
boxes "have a single interface for both of them eventually". A box-style Environment can still
run a Runtime: "we would just do execution via its exec server, the one sampler uses to run work
in the same place." A box command then runs through the Environment's
[Executor](../env/runtime/execution/executor.proto), as a central Session's commands do, rather
than through Kubernetes `pods/exec`. Quiesce would not make sense for a box-style Environment.
Running one without a harness data volume would.

The operator also raised a possible split, not decided: "unless there ends up being some file that
we do want the runtime to keep, maybe cosi state or something. that might imply we might want to
split, say, volume belonging to the env runtime from volumes belonging to harness states".

Today one state volume holds both kinds of data:

- **Runtime:** `runtime-resources.db`, the COSI store for bootstrap selection and events, Session
  admission records, History ingress acknowledgements and the Environment seal
  ([`cosistate`](../env/runtime/internal/cosistate/state.go)); `execution/` and `commands/` for
  Execution Service and command supervision.
- **Harness:** `sessions/<session>/journal.sqlite` and `sessions/<session>/claude/`
  (`CLAUDE_CONFIG_DIR`); `codex/` (`CODEX_HOME`); in a VM, the harness `HOME` at `/state/home`.

A HarnessStore Volume fills the same template slot, so it carries both. With scoped Runtime state,
the Runtime's COSI store moves to `environments/<environment>/` on that Volume, which separates
it by directory, not by volume. The workspace volume is separate; the executor mounts it and not
the state volume ([Pod template](../../cluster/cdk8s/agentplane/environment_sandbox.py)).

**Operator direction, clarified 2026-12-14.** Action boxes and Session hosts should use
the same type of compute resource and the same mechanism for binding that resource to
an acting Identity. A disposable Action box needs neither persistent store. It can run a
command and be disposed of without acquiring a harness, a Session journal or a dependency
on History. Keep approval and the Action outcome with Actions. The API, storage layout and
migration are still open.

**Open questions (not decided):**

- **Executor access outside a Session.** The Executor proxy admits configured service peers,
  such as the central sampler. How does a caller run a box command on an Environment's
  Executor without a Session, under the
  [acting Identity rule](#who-can-run-commands-in-an-environment)?
- **Runtime state without a harness volume.** Every Environment template requires a state
  volume today ([template schema](../controlplane/environments/templatespec/types.go)), and the
  Runtime opens its COSI store there before it starts supervision. Does a box's Runtime need any
  of that state to survive a restart? If so, is that the separate Runtime volume raised above?
- **Suspend and resume.** Do they apply to a box?

**Working preference.** When the last compute and storage resources are gone, avoid
keeping an empty Environment just to hold a name and configuration. Revisit this if
something needs to address the same target across replacement of all those resources.

Today `sandbox/create` starts a plain Pod from an offered template for the requesting Identity.
`sandbox/exec` runs a bounded script through Kubernetes `pods/exec`. Actions checks its box labels
and the caller's Identity UID. A hosted Environment has a separate inventory and creation path.
Its Executor proxy admits configured service peers. The runtime-model plan already proposes shared
provisioning where the contracts match, and the freezer records eventual convergence.
[Action box contract](../action_service/sandbox/README.md) · [Executor proxy authorization](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization) · [Convergence proposal](task_freezer.md#sandbox_box_convergence--sandboxes-and-action-boxes-as-one-object-type)

Consider an MCP agent asking for a disposable build Environment. The user approves a create
Action showing the template, resources, acting Identity and any grants being requested. Actions
owns the decision and outcome. Environments could fulfill the approved request once, return the
Environment UID, and report when it can execute. The agent could then run a bounded build there
through the Environment's Executor, without creating a hosted Session or a second compute
inventory. The existing `orchestration_v1/launch_sandbox` already calls EnvironmentService after
a launch decision. Box commands keep their bounded results, output limits, disposal and uncertain
outcomes.
[Launch Action](../action_service/orchestration_v1/README.md#the-contract) · [Box tool surface](../action_service/sandbox/README.md#tool-surface)

#### Who can run commands in an Environment?

**Decision.** Command approval follows the Environment's current acting Identity. If an MCP
client acts as X and requests a shell command in a build Environment bound to X, the command
is automatically approved, whatever the script contains. A hosted or centrally sampled agent
acting as X gets the same authority. The command runs with the Environment's existing OS
permissions and X's current grants for egress, external credentials and Kubernetes access.

Match the effective caller's Identity UID to the Environment's current binding when admitting
execution, including when dispatching a queued Action. If the operator rebinds that same
Environment to Y, X loses same-Identity exec access and Y gains it. Refuse a queued command
from X in that case. Recreating an Identity under the same name also gives it a new UID.
Creating an Environment can still require operator approval. Resume, deletion, rebind and Session placement each have
their own authorization.

Dispatcher already rechecks the Session's recorded execution Identity UID before delivering a
queued Session command. A changed binding fails the command with `execution_identity_changed`.
For a standalone shell call, the current `sandbox/exec` Action targets an Action box. A future
Environment exec API can take the Environment UID and use its binding to select the backend.
[Dispatcher delivery](https://github.com/agentydragon/ducktape/blob/360b627535a581f8182bde1c9f9a0d362c7825bf/agentplane/session_dispatcher/dispatcher/delivery.go#L420) · [Action box tools](../action_service/sandbox/README.md#tool-surface)

Today command-box Actions use Action auto-approval policy. The shared design could expose exec
through Actions or directly through Environments. Either route must implement the same binding
check without a per-script prompt.
[Environment authority](../docs/adr_environment_rules.md#decisions) · [Launch and delegation policy](task_dag.md#agent_launch_policy_design--sandbox-launch-and-delegation-policy)

## Delegation and Action authority

### Who may delegate work to another agent?

Walk through this case: a coordinator launches a worker to review a patch. The worker needs to
read the repository and send its finding back. A second worker shares the coordinator's project
but was given a different task. Which operations should succeed for each Identity, and who can
explain a refusal? Repeat the walkthrough using an existing Session instead of a new Sandbox.

- **Launch and assignment.** Who may spend the resources to start a Sandbox, choose its template
  and select the worker's Identity and policy? Which permissions can a coordinator pass on, which
  require an operator, and can the worker delegate again? Distinguish what the worker may do from
  what the coordinator may do to that worker. Policy grants have an Identity as their subject;
  a Sandbox UID can identify the target without deciding the lifetime of either Identity.
- **Message and control.** Can the coordinator send an assignment and the worker reply without
  either gaining access to the other's history, interrupting a turn or submitting commands to a
  sibling? Decide how each recipient is addressed, whose Identity the recipient sees, and whether
  delivery to a suspended worker also authorizes waking it. A service forwarding a request for a
  caller is a separate trust decision from that caller granting authority to another agent.
- **Revocation and recovery.** Revoke the grant after a message is accepted but before it is
  delivered. What does the recipient get, what outcome can the sender see, and whose authority is
  checked on retry? Repeat after the worker Sandbox is replaced under the same name. Account for
  queued work and historical attribution without transferring permissions to the replacement.

The review should produce an allow/deny table for these cases: acting Identity, operation, exact
target, who can grant it, where it is checked, and when it ends. Use it to compare explicit grants
for each direction with defaults attached to a delegation relationship. Include one unrelated
Session and one worker with a different privilege level; a same-Identity example alone cannot
distinguish the designs.

[Delegation workflows](session_delegation_workflows.md) · [Launch policy decision](task_dag.md#agent_launch_policy_design--sandbox-launch-and-delegation-policy) · [Session send authority](session_send_authority.md) · [Launcher grant proposal](https://github.com/agentydragon/ducktape/pull/22902)

### Who owns an Action submitted through an MCP Connection?

**Decision:** once Actions accepts a request from the MCP edge under an authenticated Identity,
that Identity is the submitter. Disconnecting or revoking the Connection prevents further use
of that connection but leaves the accepted request eligible for approval and execution under
the same rules as other requests from that Identity. Retain the Identity UID on the request;
the Connection can be recorded as its origin without looking it up again to approve the Action.

**Process boundary under review.** Today Actions trusts the MCP edge to name the submitting
Identity. When an approved Action calls Dispatcher for that Identity, Dispatcher in turn trusts
Actions. Bringing MCP authentication and Action admission together would remove the first
delegation grant. The preference for fewer delegators weighs in favor of that design. A reason
to keep the public listener separate is that it can submit requests without the database
privileges to write approval decisions or the credentials to execute Actions. Could a process
that owns both MCP authentication and Action admission keep that same limit?

Database placement is a separate question. If the edge disconnects before it receives a
receipt, Actions can resolve a retry using the submission key in its own database. No
Connection update has to commit alongside acceptance today. A one-use Connection grant that
had to be consumed when accepting an Action would change that analysis.

### How should Actions expose Agentplane services?

**Direction:** For first-party services, prefer one Action group per owning gRPC service and one
Action per published RPC. Preserve the backend request, response and semantics: the same target
and preconditions, visibility, pagination, and distinction between command acceptance and completion.
Action admission, execution profile, approval and receipt remain the outer contract. Choose which
RPCs to publish explicitly. Handwritten facades can converge before the generator design is settled.

Reads under `sessions` call only the Session Dispatcher and `history` wraps the History Service, so a client
that wants the live record and the retained view asks each service for its own fact:
`sessions/get_session` for the Dispatcher record, `history/get_session_summary` for the retained
summary, and `history/wait_for_turn` for the next turn completion. `orchestration_v1` still composes
reads and owns launch.

Retire `orchestration_v1` operation by operation once ordinary service Actions and backend-enforced
RBAC can express its workflows. For launch, specify who can create the child Identity, bind which
PolicySets, create the Environment and grant the launcher access to that exact incarnation. Preserve
retry/recovery and cleanup across those steps. An approved call under service authority alone does
not supply that delegation model. [Migration candidates and retirement criteria](task_dag.md#session_tool_surface_consolidation--consolidate-orchestration-and-session-delegation)

### How should an Action choose its authority?

For future linked accounts and credentials, decide who owns each profile,
which callers can discover and use it, and how to revoke and audit it. If two
accounts can run the same Action, can the operator tell which one a pending
request will use? Revoke access before dispatch and define which checks repeat.

Preserve the [execution profile contract](../action_service/README.md#execution-profiles)
for both caller and Action Service authority. Keep requester, execution principal
and authorization basis distinct. Global discovery grants no right to select a
profile. Pin selection at admission, match the exact profile, Action and arguments,
expose no credentials and never fall back after refusal. Keep unprofiled Actions
working. Compare [direct MCP tools](../action_service/README.md#direct-tools)
with generic `request_action` when no bound policy decides.
[Backend checks](../action_service/SPEC.md#session-delegation-actions) · [Orchestration](../action_service/orchestration_v1/README.md)

### What does an Identity reference mean after deletion and recreation?

Today [PolicyService](../policy/v1/policy_service.proto) looks up an Identity by name but asks
for its UID on delete and grant. [ConnectionService](../mcp_edge/api/connection/connection_service.proto)
gets a Connection by UUID; rebinding checks both the Connection version and the target Identity.
These checks protect different things: a UID distinguishes successive holders of a name, and
a version distinguishes edits to the same object.

Proposed convention: use a name for discovery, pin an immutable UID when recording consent,
granting authority or attributing past work, and make any reference intended to follow a
reusable name explicit. For example, if an operator deletes and recreates an Identity named
`builder`, an old Connection should never start acting as the new Identity without a rebind.
A stale delete issued for the old UID must leave the new record alone.

Name reuse and deletion policy are separate decisions. For each reference in the
[ownership inventory](identity_ownership.md), distinguish live authority, owned state and
historical attribution. Compare two consistent rules for live authority: refuse deletion
until references are released, or allow deletion and refuse further use of the deleted UID.
Owned grants can be removed with their owner; history can retain the old UID under either
rule. Settle this contract across components before deciding which need shared storage.
[Deletion rules](#how-should-deleting-a-record-treat-the-records-linked-to-it) extend this to every
record.

### Where does Agentplane use names, and where UIDs?

**Direction, December 5.** The operator first offered a "tentative unconfirmed take": "use uids
internally but allow lookup by name". In reply to the inventory below, they added: "yeah, i think
we should probably just enforce unique names, and otherwise use uid as the canonical identifier".
This review reads that as names unique among live records of a kind, which a lookup needs, and UIDs
in every stored reference and every request between services. Display labels, such as a
Connection's display name or a thread title, stay free text. It extends the convention above from
Identities to every record. Inventory traced on `devel` at 29712d2e from code; the table below is
not a rollout report. Staging verified exact Environment and Policy UID references on 2026-12-12;
the [UID reference task](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup)
records the schemas, scope and detailed evidence. That evidence does not establish client or
rollback-image compatibility, or imply any other service rollout. [Identity ownership](identity_ownership.md#what-names-an-identity)
lists each Identity reference and what deletion does to it; the table below summarizes those.

Every record kind already has a UID that a same-name successor does not share. PolicyService and
the Environments record store assign it to their records, and callers to Sessions; Kubernetes
assigned it while it stored the Sandbox and WorkloadCredential CRs, retired 2026-12-05. The question is which of the two each stored reference and request uses.

| Record                                                  | Stored key                                                                                                                                                                             | Referenced by other records                                                                                                                                                                                                                                                                                                                                                                       | Addressed by callers                                                                                                                                                   |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Identity                                                | `uid` primary key; the name is unique among live records                                                                                                                               | Name and UID: Sessions, Connections, Action requests, mailbox senders, subscriptions, History, claims and Identity-owned bindings. UID pins with name projections: Environment acting Identity, PolicyBinding subjects and active WorkloadRegistration subjects. Legacy egress decisions may lack UIDs. Declarations may still name the Identity.                                                 | `GetIdentity` by name. `DeleteIdentity`, `GrantIdentityPolicyBinding` and `CreateSession` by name and UID. Acting Identity by name and UID. Web UI `/identities/:name` |
| Environment (Sandbox record)                            | `uid` primary key with namespace and name unique ([recordstore baseline](../controlplane/environments/internal/recordstore/migrations/00017_baseline.sql)); the store assigns new UIDs | Name and UID: Session placement, Dispatcher queue, History, launcher grants and the stored acting Identity pair. Template UID is stored with its name projection. Name with optional UID: PolicySet Environment and inbox-access selectors. UID: `DispatchFilter.sandbox_uid`. Mailbox sender: Sandbox name and optional UID. Named after it: its Pod, PVCs, WorkloadCredential and workload SVID | EnvironmentService selects by UID; create takes a name. CLI `environments get --uid UID`. Web UI `/sandboxes/:name`                                                    |
| Environment template                                    | `name` key; `uid` is unique                                                                                                                                                            | UID with name projection: Sandbox template reference. Name only by design: launch presets and derived ConfigMap and sidecar names                                                                                                                                                                                                                                                                 | `ListEnvironmentTemplates` returns names. Get by name; update and delete by name and UID                                                                               |
| Session                                                 | Caller-minted UUID; the App's thread title is presentation                                                                                                                             | By ID: Dispatcher, mailbox, subscriptions, History, claims, App thread                                                                                                                                                                                                                                                                                                                            | By ID in RPCs, the CLI and the web UI                                                                                                                                  |
| PolicySet, PolicyBinding, EgressCredential              | `policy_object` primary key is kind and name; `uid` is unique                                                                                                                          | UID references: a binding's PolicySets and a rule's EgressCredential. Ordered set references keep names for authoring and diagnostics beside their UID; migration 23 removed legacy name lists/maps, confirmed by postflight. Egress decisions record the admitting binding and PolicySet by name                                                                                                 | Get and create by name. Update and delete by name with `record_uid` as a fence; the Crossplane provider supplies it from status                                        |
| Workload registration                                   | PostgreSQL row keyed `uid`, with namespace and name unique among live rows (`workload_registration`; Postgres authority since the 2026-12-05 fresh start; the Kubernetes CR is gone)   | Named after its owner. Subject Identity by name and UID for Sandboxes, Action boxes and reconciled standing registrations                                                                                                                                                                                                                                                                         | SVID URI `spiffe://agentplane/<namespace>/<name>/<credentialID>`; each new binding mints a credential ID                                                               |
| Connection, Action request, subscription, mailbox entry | Opaque ID                                                                                                                                                                              | By ID, with the Identity pinned by name and UID                                                                                                                                                                                                                                                                                                                                                   | By ID. A Connection's display name is presentation only                                                                                                                |

Service SPIFFE IDs, inbox tags, Action groups and launch presets are names by design. They label
configuration rather than records that are deleted and recreated.
[Policy schema](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/policy_controller/internal/identitystore/migrations/00019_baseline.sql) ·
[Dispatcher schema](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/session_dispatcher/migrations/dispatcher/00042_baseline.sql) ·
[EnvironmentService](../controlplane/environments/v1/environment_service.proto) ·
[Sandbox types](../controlplane/environments/sandboxapi/types.go)

#### Where a name is the durable reference

Most of these come from Kubernetes, where namespace and name are an object's key.

1. **A Sandbox's acting Identity.** The Sandbox spec keeps the Identity name and the Environments
   record stores its exact UID. The controller compares that pair with the live record at start and
   its credential pins the UID; a same-name successor does not satisfy the old reference. Creates and
   rebinds require the acting Identity UID. A bound Sandbox's claim makes `DeleteIdentity` refuse.
   [`readIdentity`](../controlplane/environments/internal/controller/identity.go) · [Credential subject](../controlplane/environments/internal/runtimecredentials/requests.go)
2. **A Sandbox's template.** The spec retains a template name for display and watch routing, while
   the record stores the template UID and the controller reads by UID. A same-name template does
   not satisfy an unresolved reference. Staging verified these stored UIDs and the absence of the
   old pin trigger. The template rename discussion,
   [#20747](https://github.com/agentydragon/ducktape/pull/20747), still matters for display and
   configuration references. The record does not pin template content.
3. **References within the policy catalog.** Bindings and grants store ordered `{name, uid}` set
   references; credential rules and Identity subjects carry UID pins. Migration 23 removed the old
   parallel name lists and UID maps after the direct-reference writer rollout; the 2026-12-12
   postflight found no legacy fields or incompatible rows. The retained set name is for authoring and
   diagnostics; matching uses the UID, so a same-name replacement does not satisfy the reference.
   Keep the documented direct-reference rollback boundary until its supported readers are verified.
   The delete policy for a dangling UID reference remains
   [open](task_dag.md#policy_delete_referenced--what-deleting-a-policy-record-that-others-name-does).
   Kubernetes RBAC still names its Role.
   [Policy deletion](../policy/internal/rpc/policy_crud.go)
4. **Declarative subjects.** Crossplane resolves Identity names before writing policy bindings
   and standing registrations. PolicyService refuses Identity deletion while an unowned binding
   or active registration still references that Identity UID. Staging verified the current pins;
   the provider/client rollout and rollback compatibility remain tracked in
   [`UID_CANONICAL_REFERENCES`](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup).
   A different UID requires replacing the declaration so an existing credential cannot authenticate
   as the replacement.
   [Reader matching](../policy/reader/index.go) · [`registration.Identity`](../identity/credentials/registration/registration.go)
5. **Historical attribution.** The exact Identity filter excludes legacy egress decisions
   without a UID. The name filter can span incarnations. Mail pins the sender Identity and
   may also carry the sender Sandbox name and UID. Keep missing provenance distinguishable.
   [Decision filter](../egress/api/admin/egress_admin.proto) · [`MailboxMessage`](../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher.proto)
6. **No record can be renamed.** PolicySets, bindings and the other policy records use their name
   in the primary key. A Crossplane Identity's external name is fixed at creation. A Sandbox's Pod,
   PVCs and WorkloadCredential take its name. A rename means a new record and a rewrite of every
   referrer, as #20747 shows.
7. **Kubernetes namespaces in Agentplane APIs.** `EnvironmentTarget`, `DeleteIdentityRequest`,
   `PolicyResourceIdentity`, `WorkloadRegistrationOwner` and the workload SVID carry one. A
   [cluster-free installation](#what-agentplane-must-support) has none. The
   [attachment key decision](#where-does-workload-registration-end-and-provisioning-begin) already
   drops it from the SVID.

#### Where callers must already hold a UID

EnvironmentService selects an Environment by UID; `GetEnvironmentByName` discovers a live one by
name for the caller to use its UID. The CLI's `sessions create` fills in missing Sandbox and
Identity UIDs from EnvironmentService, or pins them with `--sandbox-uid` and `--identity-uid`.
Identity and policy records can be read by name, and the web UI's `/sandboxes/:name` and `/identities/:name`
routes take a name for lookup and display. Identity deletion targets the UID. The Sandbox cleanup
helper matches Sessions by `identity.uid`; a retained Session without a UID is labeled unknown and
may conservatively match by name. It does not treat a known prior same-name UID as the current
Identity. See the [Identity ownership follow-up](identity_ownership.md#follow-ups).
[CLI](../cli/internal/session_dispatcher/session_dispatcher.go) · [Delete checks](identity_ownership.md#three-delete-checks-that-disagree)

#### What the direction changes

Read "internally" as every stored reference between records and every request between services.
Names stay unique among live records of a kind, as Identity names are today, so a lookup by name
has at most one answer.

- **Stored references hold UIDs.** Environment records store the acting Identity UID and template
  UID; policy references store UID pins for PolicySets, EgressCredentials and RoleSets, and Identity
  subjects have UID pins. Staging verification is recorded in the
  [task DAG](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup).
  Migration 23 removed the parallel legacy set-name lists and UID maps; each ordered set reference
  keeps its name for authoring and diagnostics beside the authoritative UID. Egress decision history
  keeps the acting Identity name with its UID when present; mail identifies its sender by Identity
  UID. A deleted target's direct UID pin does not resolve to a same-name successor.
- **Names are resolved at the edges.** APIs, the CLI and the UI accept a name, resolve it to the
  live UID and show both. A change resolves first and then fences on the UID, as `record_uid` does
  for policy records. Names could then be editable, since nothing durable points at them. A
  template rename would no longer break stopped Sandboxes.
- **Kubernetes namespaces leave the Agentplane API.** A UID is unique without one. Objects the
  provisioner creates can keep Kubernetes names; renaming existing PVCs would need the
  [staging data preservation](../docs/staging_data_preservation.md) procedure.
- **Git declarations still use names.** Have the provider resolve names before calling the API.
  The operator chose per-reference resolution on December 11. Crossplane's standard
  cross-resource references make this an explicit choice per reference: resolve once
  (`IfNotPresent`, the default) or on every reconcile (`Always`). Following a reused name becomes a
  visible property of the declaration. Only an explicit write can adopt a successor. For Ducktape,
  prefer `Always` where Git owns both ends and intends to follow replacements. Crossplane's
  standard references resolve against other managed resources,
  so a declaration naming an API-created record needs a lookup through the Agentplane API instead.
  [Reference policy](https://github.com/crossplane/crossplane-runtime/blob/v1.20.0/apis/common/v1/resource.go)

Already consistent with the direction: Session IDs, Connections, Action requests, subscriptions,
a Dispatcher queue keyed by Environment UID, [commands addressed to an Environment UID](#who-can-run-commands-in-an-environment)
and the [attachment key](#where-does-workload-registration-end-and-provisioning-begin) by
Environment UID and credential ID. The [decided Environment move](#what-is-an-environment-across-backends)
keeps names as declarations or projections beside canonical UIDs. Migrate each reference
independently. Gate direct-only writers and wire-field removal on client and supported rollback-image
compatibility.
[Task](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup)

### When is a distributed Identity claim worth keeping?

[Staging](../../cluster/cdk8s/agentplane/service_database.py) keeps Identities in
`policy`. Sandbox records and Sessions [share](../controlplane/session_dispatcher/README.md#schema-changes)
`session_dispatcher`. A [claim](../policy/SPEC.md#identity-claims) reserves an
exact Identity UID against deletion. Multiple claimants may share it.
Claims grant neither privileges nor ownership.

- [Environments](../controlplane/environments/internal/service/management/access.go) creates the Sandbox
  first to obtain its UID, then registers the claim. The [controller](../controlplane/environments/internal/controller/identity_claim.go)
  gates workload start on the claim. If registration fails, creation attempts to delete the Sandbox.
- [Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#identity-claims) registers before
  committing a Session. Both services periodically reconcile claims.

**Open case: only closed Sessions remain.** Suppose the Sandbox has switched Identities
and nothing else needs the old UID. Compare keeping a blocking claim until the last Session
is purged, retaining a nonblocking record of the former claim by UID, and keeping just the
UID on the Session. Could a [deactivated Identity](#should-a-deleted-identity-stay-readable-as-a-deactivated-record)
remain readable for attribution while it cannot authenticate, receive grants or authorize
work? Decide what a reopen would require and how to prevent a same-name replacement from
inheriting the old relationship.

**Placement and coordination.** Compare combining deployments, sharing a database across
services, and moving just the binding and Identity under one transactional owner. Combining
deployments alone does not make two database writes atomic. A foreign key alone cannot
prevent setting `deleted_at` on a referenced row. For each option, show how a concurrent
bind and deactivation are ordered. If the records stay separate, compare refusing deletion
while claims exist with accepting deletion, fencing new binds and waiting on finalizers.

If deletion blocks, put the authoritative facts that block it within reach of one transaction
where practical. For a Session that might be its Identity UID and whether the Session is open.
Its transcript can retain the UID as attribution without participating in the delete check.
One service can own bind, close and delete operations while other processes call it.

Consider an external claim only for a consumer whose state needs a separate owner and whose
live reference must prevent deletion. If release fails after an unbind commits, deletion stays
blocked until repair; if registration fails, the consumer must decline the new binding. Compare
that cost with moving the authoritative relationship or letting deletion revoke further use
of the old UID. The review has not selected a deletion rule yet.

One option for an external consumer is a Kubernetes-style finalizer per service and Identity
UID. The edge would hold its marker before committing a bind. A delete request would mark
the Identity as deleting, refuse new binds and wait for the marker to clear. If the last
Connection unbinds while PolicyService is down, the edge can later reconcile from its own
records and remove its marker. The current per-Connection claim sync also repairs lost releases.

Removing a shared marker requires coordinating the check for zero bindings with in-flight
binds across edge replicas. Otherwise a reconciler can see zero, then clear the marker just
as another replica commits a bind. A durable pending bind counts until it commits or is
abandoned. A finalizer delays physical removal; whether existing Connections keep authority
during deletion and whether the edge should unbind them are separate product choices.

### Could Connection bindings replace their Identity claims?

A Connection's bound Identity UID and its claim in PolicyService describe the same relationship
in two databases. Binding registers the claim before committing the Connection; unbinding
releases it after commit. A periodic sync repairs discrepancies if the edge stops between
writes. The Connection needs this protocol only while a binding must prevent Identity deletion.

Consider keeping the authoritative Connection-to-Identity binding alongside the Identity.
Binding and deletion could lock the same Identity row: a bind requires a live UID, and deletion
checks for bindings before marking the Identity deleted. One operation then wins even when they
race. The binding itself supplies the deletion check. This could retire claim registration,
release and sync for the MCP edge. Before moving only that record, check how enrollment and
rebind commit today so the move does not recreate a two-database protocol on the edge side.
The public listener can remain a separate process with narrow API permissions.

If Connections and Identities share a database, give the edge its own database role. A narrow
view of live Identity names and UIDs could serve both its picker and exact UID checks. During
enrollment the edge could commit consent and the binding together, using a database operation
that serializes with Identity deletion. A plain read followed by a separate write is not
sufficient: the Identity might be deleted between them. Keep Identity creation and deletion
with their owner; the edge needs neither privilege. This would replace its Identity lookup,
watch and Connection claim RPCs while leaving its ActionService calls intact. The tradeoff is
that changes to the database interface must support the edge versions running during rollout.

### Which Identity dependencies justify sharing a database?

Identity consumers already depend on PolicyService. A proxy checking whether an Identity is
live can look it up or watch for changes. Reading the same PostgreSQL database directly could
avoid an RPC or maintaining a local view, at the cost of coupling the reader to the database
schema and availability. The revocation bound sets how fresh the answer must be.

Session creation shows a stronger reason to share storage. With Identity claims enabled,
Dispatcher registers a claim before committing a Session and must account for a failed commit.
If an open Session should block Identity deletion, storing its open state and Identity
reference in the Identity database could enforce that rule in one transaction. If a Session
may outlive its Identity and lose access, that rule falls away. Neither choice requires its
transcript to share the database. Running components in one process is a further decision about
deployment cost and privileges.
[Dispatcher Identity claims](../controlplane/session_dispatcher/dispatcher/SPEC.md#identity-claims)

## Session transfer, recovery and retention

### Must History participate when a native Session changes hosts?

**Design decision, 2026-12-21.** A native Session should be able to move while
History is offline. The current Runtime exports the retained journal, including
earlier hosts' backlog. History checks placement at ingestion. New Sessions on scoped HarnessStores use this path. Older records keep the handshake below.

A headless agent or an agent using [authored Threads](thread_spike.md#history-while-threads-mature)
may need no central transcript. Keep the operator's History view available during
the experiment. Whether an installation needs History and which Sessions record
to it remain separate questions.

#### What the legacy handshake protects

A native move from A to B involves two kinds of writes:

- **HarnessStore writes.** Before B resumes the conversation, A must no longer be able
  to modify its files. B's [Runtime](../env/runtime/internal/coordinator/session_admission.go)
  checks the retained state, including the source database lock and seal. A History
  acknowledgement cannot stop a process or prove a disk detached.
- **History appends.** History checks the [authenticated writer and execution host](../history_service/README.md#session-writer-and-execution-sandbox).
  Two Environments acting as the same Identity cannot freely append to each other's
  Sessions. Central sampler ingress has a different writer; this example concerns
  native Sessions.

For legacy records Runtime quiescence waits for acknowledgement of the sealed journal. Without a
History client, [Dispatcher disables reattachment](../controlplane/session_dispatcher/dispatcher/attach.go).
With one, it pins B and asks History to [transfer the sealed journal](../history_service/internal/storage/store.go).
History checks the Identity, host, seal and final cursor, then changes the authorized
host without reopening the journal or rewriting earlier events. Dispatcher records
success, asks B to restore and commits the next placement generation.

If History commits but its reply is lost, retrying the same transfer while sealed
is safe. If B disappears, a missing reply cannot tell us whether B ever reopened
the journal. Removing the transfer RPC alone would still leave the wait at quiescence.

#### Protocol for new native Sessions

Keep local closure and export progress separate. Suppose A owns placement
generation 7. History goes offline after acknowledging event 480.

1. **Record locally.** Runtime appends events in Session cursor order to the
   HarnessStore and preserves the generation that produced them. A background
   exporter reads from that journal. It retries later if History or the placement
   lookup is unavailable.
2. **Close locally.** The control plane stops dispatching input and asks A to
   quiesce. A drains, saves recovery state, closes its journal at 500 and reports
   completion. The control plane authenticates that report. It records neither
   journal cursors nor seal fingerprints.
3. **Restore on B.** The control plane verifies A can no longer write the store.
   B inspects the retained state and checks the local seal. Once granted generation
   8, B restores and can append 501. Release queued input after successful restore.
   Neither a sealed History acknowledgement nor a `TransferSealed` call is required.
4. **Resume export.** B opens [`SessionJournalIngress.Push`](../history_service/api/ingress/session_ingress.proto)
   through the [existing CONNECT tunnel](../env/runtime/stream/tunnel.go). The local
   egress sidecar or VM relay and the central egress proxy carry end-to-end mTLS
   between Runtime and History. B announces the Session, store and current generation.
   History authenticates B and asks the control plane whether this exact host and execution
   Identity may export that Session from that store at generation 8. History returns
   its committed cursor (480 here, zero on first contact).
5. **Catch up in order.** B sends 481–500 from generation 7, then 501 from
   generation 8. History rechecks authorization before each batch commit. Serialize
   generation changes and appends per Session so an old stream cannot commit once
   History admits B. Accept identical retries, reject gaps and conflicts, and
   acknowledge only a contiguous committed prefix.

History trusts the authorized Runtime to relay earlier events faithfully. Keep
the producing generation distinct from the uploader. This trust has a cost: if a
consistent snapshot ends at 490 and B resumes at 491, History could miss the loss
of A's last ten events. Revisit independent evidence of the seal if diagnostic
logs must detect rollback or rewriting by the successor.

For lossless recording, retain the last unacknowledged copy across moves and pause
before the disk fills. Decide how to drain the store when no successor takes over.
Disabling recording skips export but still preserves continuation, command receipts
and uncertain outcomes.

#### Alternatives and trade-offs

- Keeping the legacy handshake simplifies writer checks but delays moves during
  an outage.
- A durable placement feed could avoid a lookup per batch. History would have to
  detect gaps and hold unverifiable writes until caught up. Offline grants would
  need a way to reject superseded uploaders.
- A separate durable queue could release the last store before History catches
  up. The queue would have to accept custody first and handle its own backlog.

#### Where should ingestion run?

A shared control plane database could commit writer authorization with placement.
A separate History worker could consume those decisions without putting log queues,
large event writes and retention jobs on the Session admission path. Combining both
services could simplify startup and remove an RPC, but a log backlog or storage outage
could then delay placement and delivery. Compare process and database choices separately.
Test an installation without recording, the move above with a delayed write from A,
a lost upload acknowledgement and a restore behind an acknowledged cursor. Check the next input,
exclusive host access and the evidence visible to an authorized reader in each case.

### Who retains raw events for each harness?

**Open for review.** Aim for one log policy across Claude Code and Codex in Environments
and the central sampler. For each kind of record, name the owning service and backing store,
who can read it, how long each copy survives and who deletes it. Explain any differences by
what the harness exposes or needs for recovery. Keep the [authored Thread](../docs/adr_journal_and_thread.md)
independent of the Session's execution log.

[Supported harnesses](../proto/session.proto) · [Runtime recovery](../env/runtime/SPEC.md#durable-state-and-recovery) · [Sampler evidence and continuation](../sampler/SPEC.md#evidence-and-continuation)

| Harness         | What resumes it today                                                                                                              | What reaches History                                                                                                                                                   |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code     | Claude's native Session files in the Sandbox and Runtime's local SQLite journal                                                    | Claude protocol frames and the observations derived from them                                                                                                          |
| Codex           | Codex's native thread state in the Sandbox and Runtime's local SQLite journal                                                      | App-server requests, replies, notifications and derived observations                                                                                                   |
| Central sampler | `central_sampler` stores provider-native context, frozen requests, command and effect outcomes, pending work and the event journal | The exported journal includes provider and tool evidence, progress and derived observations. Request bodies are reconstructed by the sampler from retained references. |

Today [History](../history_service/README.md) stores received events, settlements and Thread
projections in `sandbox_service`. Native Sessions do not need a sampler database. A projection
can show a tool's output while omitting bytes needed to replay the exchange or continue the model.

**What belongs in the Journal?** Runtime sees the native harness protocol. The sampler also
sees the provider calls it makes internally. Decide which of those details belong in the
sampler's Journal and which are short-lived debugging data. History could expose a common
Session cursor and authorized read API over native records, with a renderer per harness.
Logical buckets by harness and purpose could share a database. Within each store, prefer
one lossless copy of each required body with references from distinct observations.

**What must survive diagnostic expiry?** Each harness must still accept the next input and
recover interrupted work. For the sampler this includes native context, opaque reasoning or
compaction items, request settings, effect outcomes and recovery links. A Session's Journal
can remain readable after the harness can no longer resume it.

**Where can an operator inspect one provider attempt?** Compare keeping a request–response
pair for a limited time at the producer, attaching it to History, or linking to an existing
trace. Keep retries distinguishable. Today History can correlate sampler events by Session
and `correlation_id`. Reconstructing the request also needs the sampler's frozen references.
Preserve [response summaries](../docs/adr_provider_recording.md), parsed events, continuation state and historical wire cursors and digests.

If an incident calls for exact bytes, revisit a
[short-lived recorder](task_freezer.md#llm_http_recorder--short-lived-raw-http-debugging) at the LiteLLM boundary.

The [app's Langfuse searches](../app/frontend/observability/langfuse_search.ts) filter by
Session ID for central sampling and by Sandbox Identity for hosted harnesses. Neither selects
one attempt. Evaluate linking a Journal entry to the matching [LiteLLM model-call
trace](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md) without copying the prompt or
response again. A trace may show what the model returned while omitting the last bytes the
harness received before a stream broke. Test that case, concurrent Sessions sharing an
Identity, retries, rejections before a model call and routes that bypass LiteLLM. Check access,
expiry and Session deletion in Langfuse independently. Missing or expired diagnostics should leave Journal cursors and source links intact
and never block execution.

**The broader journal ownership question remains open.** Releasing HTTP bodies does not
authorize deleting whole event blocks, parsed observations or native harness frames.
For the rest of the journal, compare which outages each option lets an old read tolerate.

- **Keep both copies.** The producer can serve old cursors and repopulate History independently
  while it retains the journal. Price the extra writes, backups and coordinated deletion.
- **History alone after export.** The sampler keeps unexported entries, a recent tail and anything
  needed for recovery. Consider retiring older blocks only below a completed export checkpoint
  for the intended destination. Decide how to recover from a
  History restore behind that checkpoint and handle a deployment with export disabled. A checkpoint
  alone cannot prove the old bytes are dispensable.
- **Producer owns raw events.** History keeps indexes and projections and fetches evidence from
  the producer. How would an authorized reader inspect a native Session after the Sandbox and
  its volume are gone, or a central Session during a sampler outage?

Before choosing, walk each harness through a History outage during a turn, a crash between
History commit and acknowledgement, independent restores, and [Session deletion](#delete-one-session-by-id).
Check that the next input works, an uncertain effect never runs twice, old cursors return the
promised evidence or an explicit removal, and purge reaches every retained copy. No retention
period or transfer of ownership is agreed.

#### Minimal Sampler retention

**Deployment goal (operator, 2026-12-16).** It should be possible to run Sampler with only
the state needed to continue the Sessions it hosts. Once pending work and required handoffs
settle, local storage should scale with those Sessions' current contexts. Longer transcripts,
debug recordings and a fixed tail of exported journal entries must all be optional.

Keep the native items, instructions, tools, opaque reasoning and controls needed to build
the next request after a restart. For each additional record, identify the operation that
still needs it and the point at which it can be released. For example, a frozen request
may be needed for a retry and an unresolved tool call must survive a crash without running
twice. Compaction alone cannot release content still used by another request or Session.

Compare two Sessions with equivalent current contexts and different amounts of pre-compaction
history. After handoff and cleanup, account for any difference in live Sampler bytes and
verify both can resume with History offline. Closing a Session preserves its context.
[Explicit deletion](#delete-one-session-by-id) releases its references while preserving
content needed by other Sessions.

### Delete one Session by ID

**Target for explicit Session deletion (2026-12-14).** Delete the Session's sampler state,
inbox, subscriptions and execution log. This includes context updates, model requests
and responses, tool calls and results, and HTTP logs recorded for that Session.

Preserve [authored Threads](../thread_service/README.md), even after deleting the last
participating Session. An authorized replacement must still read and answer earlier messages
without the deleted Session, its model calls or tool results.

Defer cleanup of individual Codex or Claude Code records on the Environment's persistent
volume. Those local copies may remain after Session deletion. A later cleanup must preserve
other Sessions' data on the same volume.

Once deletion starts, the Session can become inaccessible immediately. Removing a large
Session's History and sampler state can take time even when both services are healthy.
Allow that cleanup to run asynchronously and resume after an outage. Operators may find
it useful to see when deletion starts and when all required cleanup finishes. That status
would exclude deferred cleanup on the harness volume.

Which service tracks unfinished work and retries it after recovery? Use that question
to judge whether grouping Session records would simplify their lifetime.
[Dispatcher](../controlplane/session_dispatcher/README.md) · [Notifications](../github_observer/README.md) · [Central sampler](../sampler/README.md)

## Access and revocation

### Who owns requests for Kubernetes accounts and access?

[GitOps owns standing accounts and native RBAC](../policy/SPEC.md#kubernetes-access).
Agentplane grants an Identity temporary use of an account's full profile through an
expiring PolicyBinding. Check [revocation and expiry](../system_tests/scenarios/egress_native.py)
for one caller while another keeps using the same account. Verify retirement separately.
A reused account name can restore native access.

### Where does an egress credential get its value?

Credential definitions live in PostgreSQL. Crossplane writes static definitions through
PolicyService. Kubernetes still holds the referenced Secrets, and the Crossplane credential
kind is the only credential kind the API serves.

Use the OpenClaw workload without a Kubernetes cluster as a design check: adding another
source later should require no changes to workload grants or to how the workload uses the
proxy. Kubernetes Secrets can be the only static secret source we implement for now. A future
source might resolve an ID to a secret held by Agentplane in PostgreSQL; the review neither
requires that store nor selects it over an external secret store.

## What happens if the proxy cannot record a decision?

The proxy waits for a confirmed PostgreSQL admission record before forwarding. A failed or
ambiguous commit refuses the request, and a proxy that cannot write history reports itself unready.

The record describes admission. A proxy can crash after the commit and before forwarding,
so the record alone cannot establish that the upstream received the request. Preserve the
option of an explicitly configured history-off mode for a future installation. There is no
requirement to build that mode now or to enter it automatically during an outage.

Keep `ListDecisions` and `WatchDecisions` on the proxy. It owns the records, their retention
and the API that explains them. If every proxy replica is down, history queries can wait
until one recovers. Revisit that tradeoff if a concrete use case requires independent reads.

## Where should the proxy run?

Staging runs Egress separately from PolicyService. Admission history belongs to the proxy.
**Open process question.** An optional listener in the policy process would save a deployment and
service identity. A separate proxy process could read grants and write decision logs while only
the control plane can change grants. Both could ship in the same binary. Either layout must
support Actions over MCP with the proxy disabled.

With credential definitions in the policy database, a grant naming a credential could be checked against its definition in the
same transaction. That argument concerns how grants are written. Forwarding a request only
needs the effective grant and a way to resolve its credential. If the proxy runs separately,
its identity can be allowed to resolve credentials without being able to change their
definitions or grant access to a new destination. If both run in one process, code handling
workload traffic shares the process privileges of the policy writer. Prefer a proxy process with its own restricted identity: it handles traffic from workloads,
and a fault in request handling should not give it the authority to rewrite the rules it
enforces. The proxy and policy writer can still share a binary if each runs with only the
credentials for its role.

### Should LLM ingress run in the central egress proxy?

**Decision.** Move the LLM ingress handler into the central egress proxy process. The proxy may
hold the LiteLLM virtual key and present it to the configured LiteLLM upstream on a caller's behalf.
Run one gateway deployment where both features are enabled. An egress-only installation should start
without a model key or catalog. A central sampler that needs only inference should be able to
start the gateway without an interception CA or an egress history database. Keep LiteLLM in
charge of provider routing and budgets. Keep ModelConfig and the Codex catalog beside the
inference handler for now. Both can answer from local configuration during a LiteLLM outage.
[LLM ingress](../llm_ingress/README.md) · [ModelConfig](../llm_ingress/v1/model_config.proto)

The egress binary on `devel` serves egress alone, inference alone, or both listeners. Staging
still routes clients to standalone `llm-ingress`. The opt-in endpoint PR adds a Service for the
combined process. In disposable k3s, direct sampler inference streamed through an outage of egress
admission history while a new CONNECT was refused. A pre-existing hosted Session completed a later
turn after an egress restart. The process was already serving when the database went away. Combined
startup still runs egress migrations before it opens the listeners.
[Serving capability](https://github.com/agentydragon/ducktape/pull/21793) · [Opt-in endpoint and tests](https://github.com/agentydragon/ducktape/pull/21805)

**Proposed grant.** Today any live workload Identity may use the ingress's LiteLLM key. Give
Identities the right to use funded inference through the existing PolicySet and PolicyBinding
mechanism. For example, an external agent can bring its own model and submit an Action over
MCP. An Identity with that permission alone should have no right to spend the operator's model
budget. The operator could later grant funded inference to the same Identity, then withdraw it
while the agent runs. Include this grant in the usual PolicySets bound to Identities that run
hosted or centrally sampled agents, so the first model call needs no separate approval. Check
the effective Identity on each model request. When the gateway observes revocation of the last
applicable grant or reaches its expiry, refuse new calls and
cancel active streams. The provider may already have billed for work when cancellation reaches it.
Staging's `litellm-cheap-experiments` credential grants access to a budgeted, model-limited
upstream key on the egress path. The inference handler currently authorizes any live workload Identity. Reuse policy storage and leave the rule's wire shape open.
[Staging grant](../../cluster/cdk8s/agentplane/egress.py) · [Revocation bound](#proxy-revocation-requirement)

**What the inference route does.** A hosted harness currently reaches ingress through an opaque
CONNECT. The inference endpoint authenticates the workload at the far end of TLS. The central
sampler calls the endpoint directly with its service SVID and typed delegation naming the
effective Identity and Session. Preserve both authentication paths. Ordinary credential
substitution cannot establish which Session made the call. The route must discard caller-supplied attribution,
stamp verified claims, present the key only to its configured LiteLLM upstream, and stream
provider-native responses to the caller. A sampler's delegation applies only on that route.
[Caller and attribution contract](../llm_ingress/README.md#trusted-central-session-attribution) · [Proxy routing](../egress/SPEC.md#decision)

**Cutover for running Sessions.** First bring up the combined gateway while the standalone
ingress still serves its clients. Keep the staging inference Service at
`llm-ingress.agentplane-staging.svc.cluster.local:8080` throughout cutover and rollback.
Hosted Codex uses the HTTP base URL with `/v1` through its sidecar. The sidecar opens a CONNECT
tunnel through the central forward proxy on `egress:8888`. The central sampler uses HTTPS
directly on the inference Service. The combined process serves the two ports on separate
listeners. Change the backend for the inference Service after validating the new listener.
[Service addresses](../../cluster/cdk8s/agentplane/llm_ingress.py) · [Forward proxy](../../cluster/cdk8s/agentplane/egress.py)

Route staging clients only after both authentication paths work on the new listener. Through
cutover and rollback, check that an existing hosted Session reconnects at its original address
with its original credential and accepts another input, and that a direct sampler call succeeds.
A replica roll can close a CONNECT or interrupt a model stream. Preserve the outcome of an
ambiguous provider request and avoid duplicate spend. Drain and retire the standalone deployment
after verifying those paths. Alert the operator if Session recovery requires intervention.
[Staging inference route](../../cluster/cdk8s/agentplane/llm_ingress.py) · [Session resilience](../docs/principles.md#components-roll-and-fail-independently)

**Process boundary.** Today the inference process has narrow network access. Moving its handler
into the proxy also gives that code access to the proxy's interception CA key and other upstream
credentials. A separate process preserves that isolation. Either deployment can use the existing
policy store for inference grants. [Ingress network policy](../../cluster/cdk8s/agentplane/llm_ingress.py)

### How should a sandbox sidecar reach Agentplane services?

Today a hosted harness calls the configured model URL. Its sidecar knows the inference
host and port and the exact SPIFFE identity to expect there. It asks central egress to
open a CONNECT tunnel to that address, then presents the sandbox certificate to the inference
listener through the tunnel. Central also lists the address as a permitted tunnel target
and records admission before dialing. Inference authorizes the model request. Actions and
Sessions have similar HTTP routes. For gRPC, the sidecar maps a local service prefix to
the destination. The chart already derives addresses from service references. The sidecar
reads its routes at startup.
[HTTP routes](../../cluster/cdk8s/agentplane/workload_routes.py) · [gRPC routes](../../cluster/cdk8s/agentplane/platform_routes.py) · [Tunnel targets](../../cluster/cdk8s/agentplane/chart.py) · [Tunnel admission](https://github.com/agentydragon/ducktape/blob/e4e6fb9440ab0d439b7795129041d2d605482cbb/agentplane/egress/internal/proxy/passthrough.go)

**Open question.** Should first-party HTTP routes live on each sandbox sidecar or on the
central egress proxy? The trust decision is whether central should be able to act as a
sandbox Identity when it calls another Agentplane service. Other things being equal, we
prefer to keep that authority out of central. It handles traffic from many sandboxes.
If Dispatcher trusted central's own credential to submit input as Identity X, a compromised
proxy could submit input to X's Session even if X had made no request.

We would also like central to be the only outbound hop a sandbox needs to reach. Central
could map stable service names to backend addresses and carry end-to-end mTLS. That would
let a backend move without a sidecar update while the destination still authenticates the
sandbox. Terminating the request at central changes who must vouch for the caller.

- **End-to-end mTLS through central.** Central looks up the logical name and opens a tunnel.
  The sidecar can verify the destination with one naming rule if service certificates carry
  the corresponding identity. Today the short name `sessions` maps to
  `spiffe://agentplane/session-dispatcher`. A common convention would require choosing
  canonical names or adding the logical DNS names to server certificates. The Dispatcher still
  sees the sandbox certificate. If a route points to the wrong service, the handshake fails.
- **Gateway terminates the workload request.** The sidecar authenticates central. Central
  authenticates the sandbox, looks up the logical name, verifies the backend certificate and
  originates the backend request. This is a reverse proxy for first-party calls. A successful
  CONNECT from today's opaque tunnel only confirms tunnel admission. On a new gateway-to-Sessions
  connection, the Dispatcher sees the gateway certificate. To authorize `SubmitInput` as the
  sandbox, it would need to accept the gateway as an actor for that method and verify the
  effective Identity and its current authority. The current Dispatcher delegation
  profile requires Action provenance. A gateway forwarding ordinary sandbox traffic has no
  Action receipt.
  [Dispatcher caller proof](../controlplane/session_dispatcher/dispatcher/SPEC.md#caller-proof) · [Delegated authorization](../docs/delegated_authorization.md)

A mixed design is also open. For inference the combined process owns the handler and could pass
it the Identity authenticated on the sidecar connection. Sessions has a separate receiver that
can verify the sandbox itself. Would preserving that proof justify operating two kinds of route?
Compare each with using one rule throughout, including how an operator audits the caller and
how revocation reaches an open stream. Direct mTLS from a managed sandbox remains an alternative
if reachability during a central outage matters more than a single entry point. The local gRPC
listener also routes by method prefix. Moving HTTP routes alone leaves that table in the sidecar.
The current staged rollout preserves the hosted CONNECT path.

### Who can act for an Agentplane Identity today?

The staging configuration on `devel` grants three service identities explicit caller delegation.
Each presents its own service certificate. The receiver checks the actor, permitted method,
effective Identity UID and applicable resource permissions. The actor supplies the provenance.
These are configured trust relationships, not a live cluster audit.
[Delegated authorization](../docs/delegated_authorization.md) · [Staging configuration](https://github.com/agentydragon/ducktape/blob/221d2ea5c20ccfa881b7a6b9ed9126abd926a2a1/cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml)

- **MCP edge → Actions.** The edge resolves the external bearer to a live Connection grant and
  the Identity UID bound to that Connection. It sends the Connection and grant IDs on the
  permitted Action submission, receipt, cancellation, catalog and policy methods. Actions
  trusts the edge to check the Connection grant and applies its own caller and approval rules.
  [MCP caller proof](../mcp_edge/README.md#authority) · [Granted Action methods](https://github.com/agentydragon/ducktape/blob/221d2ea5c20ccfa881b7a6b9ed9126abd926a2a1/agentplane/action_service/cmd/main.go#L363-L412)
- **Central sampler → inference, History and Actions.** Dispatcher supplies the execution
  Identity at Session creation. The sampler retains it and supplies the Session ID. It can make attributed inference calls,
  push that Session's journal to History, and list Action groups, submit an Action and read or
  watch receipts. History checks the announced Session, Identity and journal kind. The sampler
  uses its own component authority for executor traffic.
  [Sampler caller proof](../sampler/SPEC.md#identity-and-admission) · [Inference attribution](../llm_ingress/README.md#trusted-central-session-attribution)
- **Actions → Dispatcher, Environments and History.** Caller-delegating executors use the
  Identity UID retained when Actions accepted the request, with its request and execution IDs.
  Grants cover specific Session command and receipt methods, Environment list/get/watch/resume
  and History reads. For `SubmitInput`, Dispatcher independently checks the Identity's right
  to the Session. An Action decision supplies no additional Session rights on this path.
  [Dispatcher methods](../../cluster/cdk8s/agentplane/control_plane_workload.py) · [Environment methods](../../cluster/cdk8s/agentplane/sandbox_controller.py) · [History methods](../../cluster/cdk8s/agentplane/history_service.py)

For example, an MCP caller can submit a Session Action. The edge vouches for the Connection
to Actions. Later, Actions vouches for the accepted request to Dispatcher, even if the MCP
client has disconnected. Each hop needs its own grant. A compromised delegator can assert
another live UID on its allowed methods, subject to the receiver's checks. A provenance ID
identifies a record. By itself it does not prove to the receiver that the named caller
authorized this request.

**Sampler delegation.** The implemented contract uses the sampler's service SVID and a typed
assertion of the Session's recorded Identity. The sampler holds no key for that Identity. A
future change to per-Identity client certificates would need a separate authority decision. That decision would need to cover issuance, renewal, scope and attribution when two Sessions
share an Identity.

Related powers matter when reviewing this list. Runtime and the sidecar can use the workload
certificate for their bound Identity. The Sandbox Controller and Actions request workload
credentials for Sandboxes and Action boxes respectively, and the Policy Controller's issuer
and cert-manager provision them. Privileged orchestration and automatic wake use explicit
service authority. Central egress can use a granted upstream secret or impersonate an allowed
Kubernetes ServiceAccount at the target API server. Its current first-party CONNECT path
carries the sandbox's proof to Agentplane. It has no configured grant to assert that Identity
to Dispatcher. Review new grants against the concrete operation they enable, the source of
the UID, and what the receiver can verify if the actor is wrong.
[Credential issuance](../docs/workload_authentication.md#workload-registrations) · [Orchestration broker](../action_service/orchestration_v1/README.md#the-contract) · [Wake authority](../controlplane/environments/lifecycle/SPEC.md) · [Egress decisions](../egress/SPEC.md#decision)

### How should the proxy read policy?

The proxy watches Identities, PolicySets, PolicyBindings and credential definitions through
PolicyService. It resolves values from their sources, including Kubernetes Secrets, without
access to the policy database. The credential watch is restricted to the proxy service identity.
[PolicyService RPCs](../policy/v1/policy_service.proto) · [Proxy informer](../egress/internal/informer/informer.go)

### Should Agentplane provision egress access the way it provisions access to Kubernetes?

**Open question.** Today the egress proxy enforces Agentplane policy in the request path. It
watches grants, matches the caller to the destination and credential, and rechecks open traffic
when a grant changes or expires. Kubernetes access combines two mechanisms. A controller
reconciles desired accounts and grants into ServiceAccounts and RoleBindings in the target
cluster. On the proxied path, egress also checks whether the caller may use that account;
the Kubernetes API server authorizes the requested operation as the impersonated account.
[Kubernetes account provisioning](#who-owns-requests-for-kubernetes-accounts-and-access) ·
[Account impersonation and live revocation](../egress/SPEC.md)

One alternative is to treat egress as another system into which Agentplane provisions access.
Agentplane would record the desired grant. A controller would reconcile it into an egress-owned
Identity reference and rules describing which APIs that Identity can reach and which credentials
it may use. The proxy could store those records in its own database and enforce them locally.
This could let an independently deployed proxy operate without watching the Agentplane catalog
and give Agentplane one provisioning pattern for several targets. It would also introduce two
states that can disagree. The target's write contract, including whether the controller calls a
proxy API or writes tables directly, is part of the question.

For example, revoke an Identity's access to a credential while an authorized connection is open
and the controller cannot reach the proxy. What can the operator see before the proxy applies
the change? How long may the connection stay open? Can the proxy enforce a known expiry
locally and reject a delayed grant for a replaced Identity UID? Compare those answers, and the
cost of another store and reconciliation loop, with the current watch. The implementation and
database allocation remain open. [Shared revocation policy](#how-should-capability-revocation-work-across-services)

### What does binding readiness tell an operator?

No stored `EgressReady` condition exists and the proxy cannot report one. PolicyService computes
missing sets, invalid sets and surviving rules on request from one catalog snapshot and
streams them to the UI. A Crossplane declaration still reports its own reconciliation status.
Neither view proves that every replica has applied the catalog or that a referenced credential
works; the propagation tests exercise the proxy itself.

### How should capability revocation work across services?

An operator should be able to revoke a binding once. Each consumer should evaluate the
remaining grants for the same Identity UID and apply the same policy for known expiry,
propagation lag and loss of contact with PolicyService. Put the timing policy in configuration
so the operator can set it once. How consumers receive and enforce it is open.

Egress, Actions and the relevant controller operations could use the same code to decide
whether a grant is still effective. Shipping that code in one binary lets the roles use the
same implementation while running with separate credentials. Running the checks in one
process could also give them one policy watch and one view of its freshness per replica.
On that replica, a single binding update would reach both the egress and Action matchers.
Other replicas still have to receive the change. Weigh that benefit against the credentials
available to code handling sandbox traffic if it shares a process with a policy writer.

For example, suppose a binding permits egress to a host and auto-approves an Action. Revoke
it while a stream is open. Once the change takes effect, the proxy closes the stream if no
other grant permits it. A new Action request loses that binding's automatic approval and
follows the remaining approval rules. For an Action already approved and queued, distinguish
the recorded approval from any capability its executor still needs when it runs. Which
permissions must remain live through execution is a question for each Action's contract.

Where the Policy Controller reconciles access in a target cluster, it can record revocation
before it can remove a RoleBinding. If the cluster is unreachable, report cleanup as pending
and retry until removal is confirmed. A shared policy should make clear what Agentplane can
enforce locally and what still depends on the target. [Kubernetes grants](#who-owns-requests-for-kubernetes-accounts-and-access)

### Proxy revocation requirement

Egress replicas now re-evaluate open traffic when they observe an Identity or grant change and
when a binding reaches its known expiry. An idle Kubernetes watch can close without another
request from the client. An equivalent surviving grant keeps authorized traffic open. The proxy
tests exercise two replicas with configurable bounds of five seconds after a policy change and
two seconds after a known expiry. Worst-case propagation time in a deployment remains unmeasured.
[Live revocation](../egress/SPEC.md#live-revocation)

A 30-second cutoff is one candidate for the shared freshness policy if we need to guarantee
revocation within 30 seconds of commit. The bound during a partition remains open across
consumers. A proxy that loses its watch might miss a revocation committed through a healthy
replica. If another authoritative read can confirm its grants are current, traffic can continue.
If it cannot verify freshness, keeping traffic open trades away the bound. Time since the last
policy _change_ says nothing about freshness: unchanged grants can remain valid for days.
[Policy freshness decision](task_dag.md#policy_watch_freshness--decide-how-long-services-may-use-policy-after-losing-their-watch)

## Where does workload registration end and provisioning begin?

PolicyService owns workload registrations in PostgreSQL; receivers ask it which Identity and
workload binding a peer certificate proves ([verifier contract](../docs/workload_authentication.md#policyservice-lookup)).

**Decision, December 4: key registrations by the Environment attachment.** A registration will
name an Environment UID and a credential ID and resolve to that Environment's current acting
Identity. The SPIFFE ID drops the Kubernetes namespace, name and owner reference, so a runtime
started as a local process can attach without a Kubernetes object. The operator accepted this
proposal ("Yes this sounds good"). It changes the URI contract and the Certificate admission
policy. Every receiver must accept the new URI before any issuer writes it. Decide if a
pinned rollback image suffices or Pod admission must enforce issuer compatibility. Standing workloads
have no Environment, so their key needs its own choice. What else the certificate carries is an
[open decision](#can-certificates-and-revocation-replace-the-per-request-lookup).
[Task](task_dag.md#environment_attachment_auth--authenticate-the-environment-attachment-not-a-kubernetes-owner)

### Staging readers

Egress can resolve credentials in `agentplane-staging`, `haku-sandbox` and
`haku-gitlab-ci`. Actions can resolve the first two. The other five receivers can resolve only
`agentplane-staging`. The Environment attachment key drops the namespace. Whether receiver scopes
need another grouping remains open.
[Scoped lookup](https://github.com/agentydragon/ducktape/pull/21846)

### Can certificates and revocation replace the per-request lookup?

**Open decision.** Every receiver asks PolicyService which Identity a workload credential proves,
on every request. The operator asked whether certificates and revocation could replace that
translation. Criteria: prefer standard technology where it exists, and avoid tying Agentplane
to certificates over bearer tokens.

**What the lookup does today.** cert-manager issues each workload a 24-hour certificate and
renews it 8 hours before expiry. Its URI names the registration and a credential ID. A receiver
verifies the chain, then calls `ResolveWorkloadCredential`, which returns the Identity, the
registration's owner and the accepted Pod or VMI. Replacing an incarnation or its binding mints a
new credential ID, so the old certificate stops resolving at once. The receiver checks the
Identity against its watched Identity view. The lookup costs a PolicyService call per request, and
a PolicyService outage refuses every workload. Revoking a credential does not close open streams:
egress live revocation watches Identities and grants, not registrations.
[Verifier steps](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer) · [Certificate lifetime](../identity/credentials/issuer/certificate.go) · [Egress live revocation](../egress/SPEC.md#live-revocation)

**Options.**

1. **Keep the per-request lookup.** This is token introspection
   ([RFC 7662](https://www.rfc-editor.org/rfc/rfc7662)) over mTLS: the verifier asks the
   authority about each credential. A revoked registration fails on the next request. Open
   streams stay open.
2. **Carry the facts in the SPIFFE ID and push revocations.** The URI names the Environment UID,
   the credential ID and the Identity UID, so a receiver can authorize without a call. An
   X.509-SVID carries exactly one URI, so these go in its path. PolicyService streams revoked
   credential IDs to receivers, which keep each entry until that certificate expires, at most
   24 hours. A receiver closes open streams when their credential is revoked. When an
   Environment's acting Identity changes, PolicyService revokes the credential and the issuer
   issues a new one. The Identity check stays on the existing Identity watch. The OpenID Shared
   Signals Framework and its CAEP profile standardize this push pattern between organizations.
3. **Issue with SPIRE.** SPIRE is the reference SPIFFE implementation. It attests workloads and
   issues short-lived SVIDs, one hour by default. It has no per-SVID revocation and relies on
   expiry. The [earlier issuer review](../docs/workload_authentication.md#why-one-issuer) rejected
   it because it attests only Pods and adds a second CA and a node agent. Runtimes started as local
   processes reopen that question, since SPIRE agents also attest hosts outside Kubernetes.
4. **Accept JWT-SVIDs alongside X.509.** A JWT-SVID carries the same SPIFFE ID as a bearer token,
   so a caller without mTLS can authenticate. Anyone holding the token can replay it until it
   expires, so it needs a short lifetime and an audience. Binding a token to the client
   certificate ([RFC 8705](https://www.rfc-editor.org/rfc/rfc8705)) prevents replay but needs
   mTLS again.

CRL and OCSP were considered and are not recommended. The cluster has neither. Adding one means
fetching a list or calling a responder, which is today's lookup in another protocol.

**Trade-offs.**

- **Partition.** Today a receiver that cannot reach PolicyService refuses new requests at once.
  Under option 2 it keeps admitting from its last revocation list. How long it may do so is the
  [policy freshness question](#proxy-revocation-requirement); one answer should cover both.
- **Lock-in.** If revocation is keyed by credential ID and the SPIFFE ID is the receiver
  contract, the credential can be an X.509 certificate or a JWT-SVID, and the issuer can be
  cert-manager or SPIRE, without changing receivers.
- **What stays Agentplane's.** Which Identity an Environment acts as, and whether that binding is
  current, is Agentplane state that no standard issuer knows. Option 2 moves that check from every
  request to issuance and the revocation watch.

**Recommendation, not decided.** Option 2, adopted together with the
[attachment key](#where-does-workload-registration-end-and-provisioning-begin), since both change
the URI contract and the Certificate admission policy. Keep the issuer behind the registration API
so SPIRE could replace cert-manager without changing receivers. Decide the partition behavior
together with policy watch freshness.
[Decision task](task_dag.md#workload_credential_verification_design--decide-whether-certificates-and-revocation-replace-the-per-request-credential-lookup)
