# Moving workload registration to PolicyService

Registration answers whether a workload credential may act as an Identity. Provisioning requests
and renews the certificate and delivers the key in a Kubernetes Secret. All seven staging admission
receivers resolve registrations through PolicyService. The staging Sandbox writer also uses
PolicyService, but its records are still backed by native `WorkloadCredential` CRs. PostgreSQL will
own registration after a separate authority cutover; Kubernetes and cert-manager will still provision
certificates. No private key or certificate body belongs in a registration row.

## Writer inventory

| Path                     | Current ownership and checks                                                                                                                                                                                                                                                                                                                                                   | Required replacement                                                                                                                                                                                                                                                                                                                                                                                              |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Sandbox Controller       | In staging, `environments` uses its Sandbox Controller SVID to request and revoke through PolicyService; PolicyService still writes the native CR. It requests before starting Pods or VMIs, then accepts the identified Pod or VMI, with the launcher Pod recorded separately. Suspension and subject changes revoke; Kubernetes garbage collection covers a deleted Sandbox. | Use a Sandbox Controller SVID scoped to configured namespaces. Check the live Sandbox UID and its Identity on create/bind; use stored owner and registration UID on revoke. Delayed work for an older Sandbox cannot overwrite or revoke a successor. Sweep orphaned registrations by exact owner UID and live Kubernetes state, and act on a confirmed missing/replaced owner only.                              |
| Action Service           | Ownerless box requests pin the authenticated caller's Identity UID via labels and spec. The box Pod is a child of the WorkloadCredential and proves its start ID via its label. Dispose revokes before removing the Pod. The staging PolicyService writer scope is granted, but its writer switch remains off ([#21983](https://github.com/agentydragon/ducktape/pull/21983)). | The scope is staged for the Actions SVID. Preserve the delegated subject and exact box incarnation through create, bind, and revoke. Verify the binding's Pod and start ID; delayed disposal must not touch a replacement. Before removing the CRD, replace or detach the Pod's Kubernetes owner reference and implement explicit cleanup.                                                                        |
| Git/standing workload    | Flux applies and prunes ownerless, unbound records. It follows the named Identity instead of pinning a UID. A subject change replaces the record and rotates its ID. Normal renewal keeps the URI and stable Secret name.                                                                                                                                                      | Move to a declarative PolicyService adapter with a separately scoped writer and an explicit owner/desired-resource identity; it may reconcile only standing records. Fence deletion to the record incarnation it observed. Retargeting must revoke/recreate rather than editing a live subject. Do not let Flux prune the old native objects while any live Certificate or Pod depends on their owner references. |
| Policy Controller issuer | Its leader updates status, chooses and stores the ID before requesting a Certificate, then updates readiness; only it may request workload URIs from the ClusterIssuer. The Certificate carries a WorkloadCredential owner reference. Its Secret is identified by matching UID/ID labels and cert-manager annotations.                                                         | Use an issuer-only write path that checks both registration UID and version. Keep the same Certificate, Secret, UID label and URI for live imports. Hand over resource ownership before removing CRDs. Sweep superseded or revoked artifacts by verified provenance with Kubernetes UID preconditions. Keep cert-manager admission in place.                                                                      |

The resolver matches the exact URI and accepted binding on each admission. Pinned subjects must
still match a live Identity UID. Standing registrations must still follow the current Identity of
their name. A name-only pin must never be inferred or added during import. Identity deletion and
registration creation also need a common transaction fence in database mode, so any reference guard
moves with the authority.

## Review and rollout order

1. **Complete in staging:** all seven admission receivers resolve registrations through PolicyService
   while Kubernetes remains authoritative. The Sandbox Controller's registration writer also uses
   PolicyService ([grant](https://github.com/agentydragon/ducktape/pull/21913),
   [switch](https://github.com/agentydragon/ducktape/pull/21922)). Keep native issuer/watch,
   Action writer, environment status, launcher admission and owner-cleanup dependencies in the
   inventory; these are separate from admission resolution.
2. Install the inactive schema and deploy authorized writer and issuer adapters while Kubernetes
   remains authoritative. Preserve cert-manager's ClusterIssuer, trust roots, keys and TLS
   endpoints. An installed schema does not copy registrations and is not a second authority.
3. In an isolated test stack, exercise writer/issuer transitions, owner cleanup, a paused migration,
   and rollback without resurrecting stale URIs. Reconnect with an existing certificate at the same
   address and TLS settings, authenticate and accept the existing Session's next turn. Check that a
   lost transport does not cause an unsafe replay. Confirm issuance/renewal still deliver Secrets.
4. To activate PostgreSQL, recheck that every staging admission receiver still uses PolicyService;
   this reader migration is deployed but does not move authority. Drain or deny native spec and
   status writers, including deletes, standing Git reconciliation and controller GC.
   Kubernetes admission/RBAC must enforce the fence cluster-wide; an old replica must not bypass
   it. Hold owner changes that would invalidate the snapshot, or replay the authoritative owner
   events before opening admission. Read one consistent Kubernetes list from all enrolled
   namespaces at a recorded resource version; include deleting rows so they import as revoked.
   Reconcile the count and exact set of accepted IDs, then import and advance authority in one
   transaction. The database epoch fences pre-cutover operations; it is not a substitute for the
   Kubernetes fence. Enable the new writer/provisioner together with this authority. Missing SQL
   rows, a stale epoch or a database outage must never fall back to the pre-cutover CRDs.
5. Retire the CRD only after live Certificates and box Pods no longer depend on its owner references,
   and after replacing every remaining native read, watch, status update, identity guard and GC
   dependency. Run the session, revocation and issuance tests again after retirement.

## Evidence required before activation

- Run a disposable deployment with the same serving binaries and one persistent Session. Admit and
  finish a turn before import. After importing the fenced snapshot, retain the Pod and Session IDs,
  the original credential ID and URI, and the history prefix. Admit and finish the next turn,
  and confirm that the previous command and its side effect were not replayed. Exercise a fresh
  connection with unchanged trust settings. A fixture command that only queues the input is not
  evidence that the turn completes.
- Independently trigger cert-manager renewal after the handoff. The Certificate and Secret UIDs,
  credential ID and URI must remain the same; the certificate revision and leaf must change.
  Confirm the running workload observes the new leaf and authenticates on a new connection.
  Renewal while its Certificate still has a native owner does not validate CRD retirement.
- In the disposable handoff deployment, the Policy Controller's leader runs the PostgreSQL
  provisioner on the configured sweep interval, shortened when the issuer requests a retry.
  Each pass checks the active registration epoch and fences each Kubernetes mutation. The
  Session fixture requests a fresh Sandbox after import to exercise issuance with no native
  record or manual reconcile. For a second new Sandbox, the fixture holds publication of the
  signed workload's TLS Secret until a different Ready Policy Controller Pod acquires the same
  Lease. It checks that issuance keeps the committed credential ID and Certificate, publishes
  one Secret, and accepts the exact new Pod. It then requests another Sandbox to confirm the
  successor can issue from scratch. The original Session completes another turn with its
  original credential and retained History, then exercises renewal after the ownership
  transfer. This covers a rollout between signing and Secret publication. It does not stop a
  worker inside a PostgreSQL transaction or test production replica and ownership settings.
- The disposable handoff starts on the normal Policy Controller image, whose native issuer
  does not consult the database fence. After it issues the original credential, the fixture
  rolls to the authority-aware image while Kubernetes remains authoritative. It waits for
  the new Ready Pod to hold the same Lease, for every legacy Pod including terminating Pods
  to disappear, and for the old ReplicaSets to have zero desired and observed replicas. Only
  then does it import. The fixture reconnects and completes a turn with the original leaf
  before and after import; new PostgreSQL issuance follows.
- Production still needs a durable gate against legacy issuers: a Lease transition alone does
  not revoke permission to write Certificates or Secrets, and a WorkloadCredential admission
  freeze does not cover those writes. Before activation, ensure GitOps or rollback cannot
  reintroduce a legacy issuer, and that a partitioned former replica cannot still write.
  The orderly fixture rollout does not verify either protection. Establish the production
  ownership transfer and sweep scope and verify leader failover, credential rotation, and
  orphan cleanup under that scope. Verify registration ownership before adopting or deleting
  a detached Certificate. Do not delete a Secret while its Certificate can still reissue it.
- Replace the KubeVirt launcher admission check that reads native registration spec and status.
  It needs an authoritative proof of the exact accepted VMI and its credential before the
  database cutover. The sealed native snapshot cannot authorize new VMIs. Do not maintain a
  mutable copy of registration in Kubernetes to satisfy this check.
- Move the standing declarations with an explicit transfer of the existing registration
  incarnation. Test that stale Flux and Kubernetes writers cannot rotate, prune or replace it.
  Hand off Action Pod ownership before CRD retirement and prove a late revoke cannot remove a
  replacement box.

## Staging Sandbox registration writer

**Switched in staging.** PR [#21913](https://github.com/agentydragon/ducktape/pull/21913) granted the
Policy Controller writer scope and native RBAC. PR
[#21922](https://github.com/agentydragon/ducktape/pull/21922) enabled
`policy_service_workload_writer` for `environments`. At rollout, both Ready Policy Controller
replicas had the scope, and both Environments replicas ran an image that supports the setting. The
records remained in Kubernetes; this changed the writer path, not registration authority.

The disposable handoff fixture switches the Sandbox writer between the native and PolicyService
paths. It checks exact Sandbox and Identity UIDs, Pod binding, revocation, the EnvironmentService
identity-record response, and another Session turn. Still verify a fresh Sandbox in staging: its
record must bind to that Sandbox's exact owner UID and Identity, and
`EnvironmentService.GetEnvironmentIdentityRecord` must return no Identity for that same Sandbox
after revocation. Retain direct registration RBAC through the rollback window; if the switch fails,
restore the direct writer setting while Kubernetes remains authoritative. Retire direct access only
after separately accounting for the remaining native readers and issuer. Actions has a separate
PolicyService writer grant, but its switch remains off; standing Git registrations still use their
native writer.

## Rollback

Before authority moves, restore Kubernetes writers only after confirming that Kubernetes remains
authoritative. After it moves, a schema or image downgrade must not make Kubernetes authoritative:
its old registrations may include credentials that PostgreSQL has since revoked or replaced.

Prefer rolling back service binaries that still speak to the same authority. To pause database
admission and writes, fence the epoch and export only current records. If reversal is abandoned,
resume the database with a fresh epoch; revoked rows remain revoked. Reversing to Kubernetes needs
a separately verified reverse migration that reconciles every registration including absent/revoked
ones and repairs any Kubernetes resource ownership that uses the registration UID. Do not point
readers or writers at stale Kubernetes records, and do not clear the Kubernetes fence without that
proof. The initial storage slice does not implement a reverse Kubernetes switch.

A normal proxy replica rollout may close CONNECT tunnels. Existing clients must be able to
reconnect with their original trust settings and live credentials, and the existing Session must
accept its next turn. A freeze that stops admissions, a changed or lost credential, or a rollback
that requires session recovery is a disruption: warn before deploying the stage and specify which
operation causes it and how to recover. None of the storage-only changes activates these steps.
