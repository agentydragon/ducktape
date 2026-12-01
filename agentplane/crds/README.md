# Agentplane CRDs

`Sandbox`, `SandboxTemplate`, `EgressCredential`, and `WorkloadCredential` are installed from
this directory. Bazel uses the pinned `controller-gen` to derive their schemas from Go API
types and kubebuilder markers. `generate.py` keeps `PersistentVolumeClaimSpec` opaque while
retaining its generated `volumeMode` property, which the workspace CEL rule must inspect.

After changing those types or markers, run `bb run //agentplane/crds:generate_bin` and commit the
generated manifests. `//agentplane/crds:test_generate` checks committed outputs and publishes the
expected manifests as test artifacts when they drift. The sandbox and workload credential
admission tests exercise the schemas through a real API server. CEL rules must fit the API server's
cost budget: bound every list a rule iterates or sits under with `MaxItems`.

`Sandbox.spec.resumePolicy.allowOwnServiceAccount` is optional and defaults to false. It opts the
Identity the Sandbox acts as into automatic wake of idle suspension, together with `wakeOnSend`; it
grants no explicit resume ([lifecycle contract](../environments/lifecycle/SPEC.md#authority)).

Identity, PolicySet, PolicyBinding, ManagedServiceAccount, ServiceAccountGrant, and KubernetesRoleSet
are declared using the
[Agentplane Crossplane provider](../../cluster/providers/agentplane/README.md).

Isolated Go tests for the old policy backend use fixture CRDs from
[`testing/kubeapiserver`](../testing/kubeapiserver/BUILD.bazel). Flux does not install them.
