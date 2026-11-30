# Agentplane Crossplane provider

Declares Agentplane records through PolicyService. Today it has one kind, `Identity.agentplane.m.allegedly.works`
(declared with `DeclareIdentity` / `WithdrawDeclaredIdentity`), which does not collide with the
Kubernetes-stored `identities.agentplane.allegedly.works`. Build, codegen and image follow
[the BuildBuddy provider](../buildbuddy/README.md); the types are adapted from the
[Crossplane provider template](https://github.com/crossplane/provider-template), licensed under
[Apache 2.0](LICENSE-APACHE-2.0).

The directory follows the sibling convention (`cluster/providers/buildbuddy`: the system's name, without
`crossplane-provider-`); the image, Flux Kustomization, `Provider` object and SPIFFE ID carry the full
`crossplane-provider-agentplane`.

## Identity

- The record's name is the external name (default `metadata.name`; immutable). The declaration key is
  `<namespace>/<name>`, so deleting an object (Orphan) and applying the manifest again adopts the record and
  keeps its UID.
- `status.atProvider.uid` is the record's own UID, not `metadata.uid`.
- PolicyService offers the provider no read. `DeclareIdentity` is idempotent on (name, declaration), so
  Observe re-declares the last recorded description to learn the UID; a record lost behind the provider's
  back is recreated and the new UID reported. Crossplane keeps Create's annotations but reverts its status
  writes, so the UID is learned by the Observe after Create. A read RPC for the provider would remove this.
- Delete (the default policy) calls `WithdrawDeclaredIdentity`. While claims name the Identity PolicyService
  answers `FAILED_PRECONDITION`; the object stays held by its finalizer and Crossplane retries with backoff.
- No ProviderConfig: the provider authenticates with its own service SVID
  (`spiffe://agentplane/crossplane-provider-agentplane`), mounted by
  `cluster/cdk8s/crossplane_provider_agentplane.py`; the Policy Controller admits it to the declared-Identity
  RPCs only (`declaration_services`). `spec.providerConfigRef` is ignored.
- The settings file (`settings.py`, read by `internal/policyservice`) is the only configuration.

## Layout and adding a kind

- `apis/v1alpha1/`: one `<kind>_types.go` per kind, in the API group `agentplane.m.allegedly.works`.
- `internal/<kind>/`: one package per kind with its `ExternalClient` and `Setup`.
- `internal/policyservice/`: the shared settings file and PolicyService connection.

To add a kind: add `<kind>_types.go` and register it in `apis/v1alpha1/scheme.go`; add a CRD `genrule` and a
`cdk8s_import` for it (`apis/v1alpha1/BUILD.bazel`, `cluster/cdk8s/providers/crossplane/BUILD.bazel`); add
`internal/<kind>/` and call its `Setup` in `cmd/provider/main.go`; add the kind to
`cluster/validation/crd_layering.py`. If the kind needs PolicyService methods beyond the declared-Identity RPCs,
the Policy Controller's method table for `declaration_services` must admit them first.

## TODO

- CLEANUP(added 2026-11-30): k3s system test (provider, database-mode PolicyService and a claim: apply
  creates the record and reports the UID; re-apply keeps it; delete under a claim stays held and releases when
  the claim goes). Gate: slice 4.4 (database-backed Identity records) merged. The unit tests here run the
  real Crossplane reconciler against a fake PolicyService.
