# Agentplane CRDs

`Sandbox`, `SandboxTemplate`, `EgressCredential`, `KubernetesRoleSet`, `ServiceAccountGrant`,
`ManagedServiceAccount` and `WorkloadCredential` schemas come from Go API types and kubebuilder markers.
Bazel runs the pinned `controller-gen` with a declared Go SDK and GoPath. `generate.py` keeps
`PersistentVolumeClaimSpec` opaque while retaining its generated `volumeMode` property for the workspace CEL rule.

After changing a schema, run `bb run //agentplane/crds:generate_bin` and commit the generated manifests.
`//agentplane/crds:test_generate` checks the committed outputs. Admission tests exercise the live Sandbox,
Kubernetes account and WorkloadCredential kinds through a real API server. Bound every list a CEL rule
iterates or sits under with `MaxItems`.

Identity, PolicySet and PolicyBinding are PolicyService records backed by PostgreSQL. Their Crossplane
managed resources are in the separate `agentplane.m.allegedly.works` API group.

`Sandbox.spec.resumePolicy.allowOwnServiceAccount` is optional and defaults to false. It opts the
Identity the Sandbox acts as into automatic wake of idle suspension, together with `wakeOnSend`; it
grants no explicit resume ([lifecycle contract](../environments/lifecycle/SPEC.md#authority)).
