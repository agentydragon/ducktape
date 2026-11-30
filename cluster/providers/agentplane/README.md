# Agentplane Crossplane provider

Manages Agentplane records through PolicyService's ordinary RPCs, the ones every writer uses. Today it has one kind,
`Identity.agentplane.m.allegedly.works` (`GetIdentity`, `CreateIdentity`, `DeleteIdentity`), which does not collide with the
Kubernetes-stored `identities.agentplane.allegedly.works`. Build, codegen and image follow
[the BuildBuddy provider](../buildbuddy/README.md); the types are adapted from the
[Crossplane provider template](https://github.com/crossplane/provider-template), licensed under
[Apache 2.0](LICENSE-APACHE-2.0).

The directory follows the sibling convention (`cluster/providers/buildbuddy`: the system's name, without
`crossplane-provider-`); the image, Flux Kustomization, `Provider` object and SPIFFE ID carry the full
`crossplane-provider-agentplane`.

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
- `forProvider.description` is immutable: PolicyService has no update, and a new description would need a new record
  with a new UID. The provider refuses a change with a `Synced=False` condition and changes nothing.
- Delete (the default policy) is `DeleteIdentity` with the recorded UID, so only that incarnation goes. PolicyService
  refuses with `FAILED_PRECONDITION` while claims, or PolicyBindings and WorkloadCredentials not owned by the
  Identity, name it; the object stays held by its finalizer and Crossplane retries with backoff.
- No ProviderConfig: the provider authenticates with its own service SVID
  (`spiffe://agentplane/crossplane-provider-agentplane`), mounted by
  `cluster/cdk8s/crossplane_provider_agentplane.py`; the Policy Controller lists it in `reader_services` and
  `writer_services` (the writer role also admits the Grant methods; no narrower role exists). `spec.providerConfigRef`
  is ignored.
- The settings file (`settings.py`, read by `internal/policyservice`) is the only configuration.

## Layout and adding a kind

- `apis/v1alpha1/`: one `<kind>_types.go` per kind, in the API group `agentplane.m.allegedly.works`.
- `internal/<kind>/`: one package per kind with its `ExternalClient` and `Setup`.
- `internal/policyservice/`: the shared settings file and PolicyService connection.

To add a kind: add `<kind>_types.go` and register it in `apis/v1alpha1/scheme.go`; add a CRD `genrule` and a
`cdk8s_import` for it (`apis/v1alpha1/BUILD.bazel`, `cluster/cdk8s/providers/crossplane/BUILD.bazel`); add
`internal/<kind>/` and call its `Setup` in `cmd/provider/main.go`; add the kind to
`cluster/validation/crd_layering.py`. If the kind needs PolicyService methods beyond `GetIdentity`, `CreateIdentity` and `DeleteIdentity`,
the Policy Controller's reader and writer method tables must admit them.

## TODO

- CLEANUP(added 2026-11-30): k3s system test (provider, database-mode PolicyService and a claim: apply
  creates the record and reports the UID; re-apply keeps it; delete under a claim stays held and releases when
  the claim goes). Gate: slice 4.4 (database-backed Identity records) merged. The unit tests here run the
  real Crossplane reconciler against a fake PolicyService.
