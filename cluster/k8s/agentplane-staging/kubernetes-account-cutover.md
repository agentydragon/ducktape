# Kubernetes account cutover (historical)

The [current model](../../docs/agent_rbac.md#kubernetes-accounts) uses static RBAC and expiring
Identity bindings. The inventory and instructions below describe the previous migration only.
ServiceAccountGrant, KubernetesRoleSet and ManagedServiceAccount are retired.

## Previous cutover

PolicyService is the authority for managed account, role set and ServiceAccount grant intent.
Crossplane sends requests to PolicyService using its service SVID. Kubernetes continues to
own and enforce ServiceAccounts, Roles, ClusterRoles and their bindings. WorkloadCredential
and EgressCredential storage do not move.

## Inventory before scheduling the change

- Flux declares role sets and six standing grants: shared-diagnostics, public-coder,
  finance-agent, haku, claude-ai and haku-agent. The chart owns their native ServiceAccounts,
  EgressCredentials and account-use PolicySets separately. There are no managed account intent
  declarations in staging Git. Do not infer anything about live ad hoc accounts from that.
- The old Policy Controller reads all three native kinds in the policy namespace, patches
  account/grant status and deletes accounts/grants at expiry. Flux is the standing spec
  writer. Any ad hoc writes bypass PolicyService and follow Kubernetes RBAC. Inspect live
  Role/ClusterRole grants and audit data for wildcard or out-of-tree writers, including all
  namespaces where the CRDs are installed; stop if another installation still needs them.
- Before deleting anything, export the legacy instances and their owner references, UIDs,
  deletion timestamps and finalizers, the derived ServiceAccounts and credentials, and
  relevant PolicyService use sets and bindings. Include the subject UIDs, roleRefs, scopes,
  owner references and finalizers of controller-labeled native RoleBindings and
  ClusterRoleBindings. A status object is not evidence of the access that is actually present.
  Look for dependents of each legacy UID, including cross-namespace objects tracked by
  labels instead of owner references. Confirm any finalizer's owner and how it releases it.
- Expect legacy grant bindings to carry `service-account-grant`, `service-account-grant-uid`
  and `subject-uid` under `policy.agentplane.allegedly.works/`, with no Kubernetes owner
  reference. Legacy managed ServiceAccounts use a cross-namespace UID label; credentials
  have a controller ownerReference. A legacy account-use PolicySet can have a legacy UID
  reference in PostgreSQL. Baseline live findings: 327 RoleBindings and 8
  ClusterRoleBindings across the six standing grants, without owner references or
  finalizers. Take a fresh snapshot immediately before proceeding.
- No import of legacy records, UIDs or ad hoc intent. Retain all Git-owned static accounts
  and use objects. If an unexpected legacy owner reference reaches something in the retained
  inventory, stop before Flux pruning. Have its surviving owner claim the native object and
  verify the owner reference is removed or replaced on that exact UID before deleting the
  old owner. Native objects being replaced must have their replacement checked before the
  old object is removed. Never remove an unknown finalizer to force deletion.
- Use a recoverable PostgreSQL backup and keep the previous pins, Flux source revision,
  and native effect inventory available. Run the PolicyService integration, controller
  PostgreSQL/Kubernetes integration, provider CRD/reconciler, chart validation and Pod
  platform suites. Record the reviewed source and both candidate image digests.

## Quiesce old writers, then let Flux apply the new authority

1. Schedule a maintenance window with the operator. Before merging, establish a reviewed
   hold on the staging Flux Kustomization and make sure its parent cannot clear that
   hold. Freeze the Policy Controller and provider image pins through the cutover; check
   that automation or another Flux Kustomization cannot roll the Deployment or apply the
   new declarations under an old pin. Finish any in-flight staging reconciliation and
   verify the hold from observed state. Keep existing effects in place. Ask external
   writers to stop submitting legacy intent.
2. Merge the authority-changing PR after review. While staging is held, wait for CI to
   publish both candidate images. Stage the reviewed pin revision that contains the new
   Policy Controller and provider images; use immutable digests for verification. Reconcile
   the provider Kustomization and confirm the three managed CRDs are Established and
   served, with the candidate provider runtime healthy. Verify the Agentplane CRD
   Kustomization uses a revision that no longer installs the native definitions. It uses
   `prune: false`, so this step must leave the legacy definitions installed.
3. After the candidate images and Flux dependencies are ready, stop the old Deployment
   under the reviewed hold. Confirm all old replicas and terminating Pods are gone, no old
   EndpointSlice members can serve, and no HPA or other owner can recreate a replica. Do
   not use Lease transfer alone as the fence. This is the start of the PolicyService
   outage: gRPC reads, watches and writes (including Identity and policy APIs) pause; callers
   dependent on live or fresh policy can fail closed and fresh workload credential issuance
   pauses. Kubernetes continues enforcing existing RBAC; expiring grants and deletes can
   remain effective until reconciliation removes the bindings. Do not schedule an expiry
   or revocation that must take effect during this window; explicitly handle any urgent
   revocation with the operator. Existing connections and caches have their own lifetimes.
4. Release the staging hold to the **reviewed source and pin revision only**. Confirm no
   old ReplicaSet is restarted, the running digests match the candidates, the embedded
   PostgreSQL migration succeeded, the PolicyService endpoints are Ready, and the new
   leader is running. Flux can now prune old Git-owned intent instances: there is no old
   worker to withdraw their realized bindings. Do not delete any of the native CRDs or
   legacy effects as part of this step. The temporary overlap of native bindings retains
   access while the new records converge; no intent is written or read in both stores.

## Verify replacement effects, then retire the remaining legacy objects

1. Verify Flux applied the pin and source revisions. For every rendered account intent
   declaration, check the Crossplane record UID, `Synced` and `Ready`, and compare the
   live record via PolicyService or a reviewed read-only PostgreSQL query. Match kind,
   name, spec, generation/status, the UID in `status.atProvider.uid`, and absence of a
   deletion request. Check that none of the three PostgreSQL kinds contains imported
   ad hoc intent. Also confirm the static accounts and their account-use credentials and
   PolicySets still exist.
2. Expand the **new** six grant records through their role sets. Compare the resulting
   (grant UID, ServiceAccount subject, roleRef, namespace or cluster scope) tuples to
   RoleBindings and ClusterRoleBindings with this policy namespace, Policy Controller
   ownership label, the new grant UID annotation and
   `policy.agentplane.allegedly.works/intent-source=postgres` annotation. Verify
   `subject-uid` against the current native ServiceAccount UID and require matching
   subjects/roleRefs with no extras or terminating objects. Do not use a successful
   access check as evidence of replacement while the old bindings also grant access.
3. **Stop here if anything fails.** Leave legacy native bindings and surviving objects in
   place. Keep stale writers fenced; fix the image, admission, RBAC or declarations and
   rerun parity. To reactivate the old authority before cleanup, use an approved rollback:
   pause the new Crossplane declarations without deleting them, hold Flux, quiesce **all**
   new Policy Controller replicas, restore old pins, CRD install list, controller RBAC,
   admission and legacy Git declarations through Flux, then verify old effective access.
   Preserve the PostgreSQL database and its create receipts. Before restoring old service,
   review new PostgreSQL effects (especially any temporary grants) so old authority doesn't
   silently leave them granting access. After cleanup, rollback requires recreating the
   old declared effects and a new parity check; it does not restore discarded ad hoc grants.
4. After parity and explicit cleanup approval, delete only the inventoried legacy
   outputs: old grant bindings without the PostgreSQL marker, and ad hoc legacy managed
   accounts' credentials, use sets if still present, and labeled ServiceAccounts/bindings,
   with no surviving intent. Protect names with observed UID and resourceVersion
   preconditions and re-inventory on conflict. Never delete the six static ServiceAccounts.
   Check that the old UID dependencies are gone or transferred, and that no unexpected
   owner or finalizer will trigger more deletion. Verify Kubernetes access for the six
   accounts again after old bindings are absent, including representative allowed and
   denied requests. Check that removal of ad hoc access actually took effect.
5. With parity and owner checks recorded, delete each remaining inventoried legacy
   ManagedServiceAccount, ServiceAccountGrant and KubernetesRoleSet instance, including
   ad hoc intent. Recheck each UID, dependent and finalizer; use UID and resourceVersion
   preconditions. A new object or changed inventory stops this step for review. Wait for
   finalization and verify lists are empty in every namespace.
6. Check desired state no longer installs the three native kinds and no other consumers
   need them. Delete the three native CRDs only under the reviewed deletion approval.
   Confirm uncached API discovery
   omits their native resources and still serves the Crossplane counterparts and
   WorkloadCredential/EgressCredential. Verify Flux remains Ready and that a subsequent
   reconciliation does not recreate the native definitions or objects.

Record the cluster, applied Flux revisions, image digests, parity result, effective-access
checks, expiry/revocation test results, and the legacy absence and discovery observations.
A merged PR or healthy Deployment does not complete the cutover.
