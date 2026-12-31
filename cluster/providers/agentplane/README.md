# Agentplane Crossplane provider

Manages Agentplane Identity, policy and Kubernetes account intent records through PolicyService, and storage
pools through EnvironmentService. The managed kinds are in the `agentplane.m.allegedly.works` group. Build, codegen and image follow
[the BuildBuddy provider](../buildbuddy/README.md); the types are adapted from the
[Crossplane provider template](https://github.com/crossplane/provider-template), licensed under
[Apache 2.0](LICENSE-APACHE-2.0).

The directory follows the sibling convention (`cluster/providers/buildbuddy`: the system's name, without
`crossplane-provider-`); the image, Flux Kustomization, `Provider` object and SPIFFE ID carry the full
`crossplane-provider-agentplane`.

Before upgrading the provider, roll out PolicyService and EnvironmentService versions that accept UID-only
updates and deletes for PolicySet, PolicyBinding and EgressCredential. The provider uses
names for creation and discovery and sends the observed record UID for mutations of existing records.

## Identity

- The record's name is the external name (default `metadata.name`; immutable).
- `status.atProvider.uid` is the record's own UID, not `metadata.uid`; it is what tells this object's record from
  another caller's record of the same name.
- Create is `CreateIdentity` with idempotency key `crossplane-provider-agentplane/<metadata.uid>`, so a reconcile
  repeated after a crash before Crossplane recorded the result meets the same incarnation and never makes a second. Crossplane
  reverts status writes made in Create, so the UID is learned by the Observe after Create.
- Observe is `GetIdentity`. A record whose UID is not the recorded one (or any record, when none is recorded and this
  object's Create has not succeeded) is a conflict: reported as a `Synced=False` condition, never adopted, and never
  deleted, including when the object is deleted. A record deleted by another caller is reported the same way and not
  recreated (the key's Identity is gone); delete and re-apply the object to create a new one. Nothing protects a
  record from another caller's `DeleteIdentity`.
- Set `forProvider.oidcLogin: {issuer, subject}` to declare an Identity with that exact OIDC login.
  The provider passes it to Create and compares it on Observe. The login and description are immutable:
  a change sets `Synced=False` and leaves the record untouched.
- Delete (the default policy) is `DeleteIdentity` with the recorded UID, so only that incarnation goes. PolicyService
  refuses with `FAILED_PRECONDITION` while claims, or PolicyBindings and WorkloadCredentials not owned by the
  Identity, name it; the object stays held by its finalizer and Crossplane retries with backoff.
- No ProviderConfig: the provider authenticates with its own service SVID
  (`spiffe://agentplane/crossplane-provider-agentplane`), mounted by
  `cluster/cdk8s/crossplane_provider_agentplane.py`; the Policy Controller lists it in `reader_services` and
  `writer_services` (the writer role also admits the Grant methods; no narrower role exists). `spec.providerConfigRef`
  is ignored.
- The settings file (`internal/policyservice/config.proto`) is the only configuration.

## PolicySet and PolicyBinding

- `spec.forProvider` is the Crossplane declaration form, with the policy API's rule and subject validation plus
  Crossplane-only set names and UID pin maps. The record name is `metadata.name`.
- Crossplane creates the policy record through the same CRUD API as any authorized client. It uses the Kubernetes
  object's UID as part of a stable create idempotency key. After an interrupted create it can look up that request's
  record and recover the UID. Updates and deletes require the observed record UID.
- PolicyService admits reads from `reader_services` and policy mutations from `policy_manager_services`. Configure the
  provider's SVID in both lists to manage policy sets and bindings.
- `status.atProvider.uid` shows the PolicyService record UID. A name collision with a different owner surfaces as a reconcile
  error. A deleted declaration releases its finalizer without touching a foreign record.
- The provider resolves `subject.identity.name` and each `policySetRefs[].name` to service record UIDs before writing the
  binding. PolicySet grants with `credentialRef.name` are resolved to EgressCredential UIDs in the same way.
- Session and environment targets require explicit UIDs unless selecting self. Identity names, when given,
  must match the pin. Sandbox names are descriptive only. The provider compares UID-only selectors.
- `llmRoute: {names: [...]}` lists exact LLM route IDs (LiteLLM's model names) the subject may call through LLM ingress. Two providers serving one language model are two routes.
- `readStoragePoolInventory: {}` grant takes no selectors. It covers lookup and listing
  across all pools. To grant a set to every live Identity, including future ones, use
  `subject: {allIdentities: true}` alone and omit `spec.referencePolicies.identity`. This subject applies
  to **all** rules in the bound sets. Set references still resolve to UIDs.
- For PolicyBinding references with `resolve: Always`, names stay in the declaration. The provider writes only the
  resolved UIDs to PolicyService, including when reconciling an older named binding. If a lookup fails, reconciliation
  retries without changing the binding.
- To pin a binding directly, set `subject.identity.uid` and list the UIDs in `policySetRefs` (one `{uid: ...}` per
  entry). Omit name-based resolution policies for those sets. Named
  `IfNotPresent` references also become UID-only in PolicyService. Crossplane status associates names with
  observed UIDs so edits and reordered sets keep the original pins. If status is lost, recovery requires a
  live match with a stored UID. Supply explicit UIDs for ambiguous edits. List position does not establish a match.
- `spec.referencePolicies` accepts per-reference `resolve: IfNotPresent|Always`; omission means `IfNotPresent`. That default
  keeps the first successful UID pin across reconciles. A new name-only reference waits and retries while its target is
  missing. Use `uid` on an Identity or on each entry in `policySetRefs` or `roleSetRefs` to pin a target explicitly.
  Changing an explicit UID in the declaration
  can rebind the reference. `Always` follows the current record behind the name and updates the pin when the target is
  replaced. A stored all-zero UUID is a known-missing pin and is not adopted under `IfNotPresent`; use `Always` to adopt a
  later target. `Always` cannot be combined with an explicit UID.
- The provider resolves the declaration fields into ordered UID-pinned references. PolicyService stores and returns
  only those references. If a stored binding or grant lacks those references or a stored reference lacks a UID, the default
  policy refuses to look up a replacement by name. Supply an explicit UID or select `Always` to resolve it.
- The policy overrides are `spec.referencePolicies.identity`, `policySets.<name>` and `credentials.<name>`
  on PolicyBinding and PolicySet as applicable. Ducktape declarations that should
  follow Git-managed same-name targets set `Always`; external or intentionally pinned targets use the default.

### Check PolicySet schema compatibility before switching writers

Each entry in `spec.forProvider.grants` selects a single permission. When adding a new
variant, deploy the provider and service readers first. Before merging the generated
writer change, run this from the writer checkout against the target cluster. The manifest
is generator output and is not committed, so the first command writes it; Git ignores it.

```bash
bb run //cluster/cdk8s:generate_manifests
kubectl get crd policysets.agentplane.m.allegedly.works -o json |
  bash cluster/providers/agentplane/check-policysets.sh cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml
```

The check uses jq and kubeconform to catch missing fields, including fields Kubernetes
would prune. It needs only read access to the CRD. A failure blocks the writer switch:
wait for the provider and check again. Keep running admission tests for CEL rules;
schema validation alone does not evaluate them.

## StandingWorkloadRegistration

- `forProvider.identityName` selects the Identity and cannot change on an existing declaration. For a new registration,
  optional `forProvider.identityUid` explicitly pins a specific Identity record; when omitted, the provider resolves the name with
  `GetIdentity`. `referencePolicies.identity.resolve` defaults to `IfNotPresent` and can be set to `Always`. The provider
  sends the resolved UID to PolicyService, which requires and verifies it on every registration write.
- An existing registration without an Identity UID is refused by authentication and by reconciliation. The provider does
  not infer a pin from `identityName`; revoke and recreate the registration.
- The provider checks that PolicyService retained the requested UID before reporting a registration ready. An API server
  that ignores the pin fields stays unready and reports a reconcile error.
- Once a registration has an Identity UID, a later same-name Identity with another UID is never adopted. `Always` detects
  that replacement and reports that the declaration must be replaced. PolicyService rejects an existing registration
  without a UID pin; recreate it to establish a pin. `status.atProvider.uid` is the registration record UID used to fence
  updates and deletion.

## Kubernetes accounts

GitOps owns account RBAC. PolicyBindings grant use of an account through the egress proxy.

## StoragePool

Roll out the [pool-aware EnvironmentService](../../../agentplane/controlplane/environments/internal/service/SPEC.md#storage-pools)
first. After all replicas can read the new settings, add the provider SVID to
`environment_service.storage_pool_writers`. These exact service SPIFFE IDs
can create, get, update and delete pools. Listing pools and all Volume RPCs
still require a manager.
Install the generated StoragePool CRD and upgrade the provider before setting
`storage_pools: true` alongside its existing `environment_service` peer.

Example declaration:

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: StoragePool
metadata:
  name: builds
spec:
  forProvider:
    kubernetes:
      storageClass: piraeus-ssd-local-delete
    ceilingBytes: 107374182400
```

The service owns the pool UID. Check `status.atProvider.uid` against
`GetStoragePool` before using it. Placement is immutable. Omit `ceilingBytes`
for no ceiling. A conflicting name, ceiling below usage or deletion with active
Volumes leaves reconciliation blocked. Never delete claims to clear the finalizer.
For rollback disable reconciliation before reverting the provider, and leave
declarations and service records in place.

### Staging rollout and operator smoke check

Use separate Flux reconciliations. Staging depends on provider health, but an
older healthy revision does not prove the new controller or API is installed.

1. Before changing settings, verify that all `sessions` replicas run the
   pool-aware control plane and that a manager can call `ListStoragePools`.
   Check the installed, healthy provider revision against the pool-aware package
   image and verify `storagepools.agentplane.m.allegedly.works` is Established.
   The provider package includes the CRD. Wait for image automation if either
   image pin still predates support.
2. Apply the staging writer setting alone. Check that the new `sessions`
   Pods have loaded the provider's SVID in `storage_pool_writers` and that the
   provider is absent from `service_managers`. Then enable `storage_pools` in
   the provider settings and verify the provider rolled and started the controller.
3. Check for conflicting names before applying the two declarations in
   `agentplane-staging`. Wait for Ready and Synced. Compare each
   `status.atProvider.uid` with the manager's `ListStoragePools` result.
   Expect `hdd-local` and `ssd-local` to select `piraeus-hdd-local` and
   `piraeus-ssd-local` respectively, both without a ceiling.
4. For each pool, record `requestedBytes`. With a dedicated disposable
   workspace, request 1 GiB by pool UID and retry the same Volume UID and
   request. Verify the same PVC UID and class, a single 1 GiB increase and
   the bound PV's Retain policy. After operator-approved deletion, verify the
   charge falls only after PVC absence and Volume retirement. A retained PV
   can still occupy disk. Record it for operator cleanup.

If reconciliation fails, stop before the next step. Keep declarations, the
provider package and its CRD in place. Disable the controller before withdrawing
writer access or rolling back images. Verify the pool UIDs and existing PVCs
after recovery. Removing declarations can request pool deletion.

## Retained Volumes

A namespaced `Volume` declares an Environments Volume by its explicit UUID. Give
it a live Identity UID and a storage pool UID, and choose capacity in bytes,
purpose (`Workspace` or `HarnessStore`) and layout (`DirectoryTree`,
`RawDiskImage` or `BlockFilesystem`). All six fields are immutable.

The provider uses `GetVolume` and `CreateVolume`. A matching Volume is observed
without writing to it; a mismatch, including an owner changed through
Environments, is reported as drift. A pinned pending claim is ready to attach:
a storage class can defer binding until the first Pod uses the claim. A lost or
replaced claim is reported as unavailable and is not replaced.

Removing a declaration leaves both the record and its claim in place. Reapply
the same UID and parameters to observe it again. Deleting retained data is a
separate Environments operator action. Before adding declarations, wait for
the Volume-aware provider image and Established CRD, and grant the provider
only `CreateVolume` and `GetVolume` in addition to its existing permissions.
To roll back, remove the declarations before reverting the provider image.

## Layout and adding a kind

- `apis/v1alpha1/`: one `<kind>_types.go` per kind, in the API group `agentplane.m.allegedly.works`.
- `internal/identity/`, `internal/policy/` and `internal/storagepool/`: Crossplane reconciliation and controller
  registration. Policy kinds share `internal/records/`: unique names, service-assigned UIDs, keyed
  creates, UID-fenced updates and deletes.
- `internal/policyservice/`: the shared settings file and the PolicyService and EnvironmentService connections.

Add the API type and register it in `apis/v1alpha1/scheme.go`. Add a CRD `genrule` in `apis/v1alpha1/BUILD.bazel` and
a `cdk8s_import` in `cluster/cdk8s/providers/crossplane/BUILD.bazel`. Register the reconciler in `cmd/provider/main.go`
and the kind in `cluster/validation/crd_layering.py`. The service must admit the provider SVID on the kind's RPCs.

## Identity acceptance test

```sh
bbr test //agentplane/system_tests/deployment:test_identity_provider
```

The test installs the generated CRDs and runs the provider image against PostgreSQL-backed PolicyService
in disposable k3s. It compares the reported UID with the API record before and after reapplying the declaration.
A Session claim registered through the API blocks deletion and holds the Crossplane finalizer. After
release, the controller deletes the record and clears the finalizer.
