# LiteLLM

Generators for the LiteLLM proxy in the `litellm` namespace: the proxy config and its
route roster, the Deployment, database, secrets and key provisioning.

- [Provider replay probes](../../../agentplane/sampler/x/context_compatibility/README.md) — tested paths, cache controls and recall after compaction.
- [Langfuse tracing](docs/langfuse_tracing.md): how requests are traced into Langfuse, and what that costs in storage.
- [TODO](TODO.md): open LiteLLM provisioning and rotation work.

## Compatibility

- **Runs:** one instance, namespace `litellm` in the ducktape cluster.
- **Cut:** `on rollout`.
- **Outside:** clients that hold a virtual key ([roster](crossplane_keys.py)). Before removing a route or alias, check that none
  still uses it. Clients configured through Nix follow the
  [machines' section](../../../nix/README.md#compatibility).

## Rotating client-supplied keys

Keys with `keyWoSecretRef`, including `atlas-inference-wyrm2`, take their value from a
SOPS-backed Kubernetes Secret. Changing that Secret alone does not change the existing
LiteLLM key. In a disposable-key probe on December 5, 2026, a subsequent reconciliation
still reported Ready and Synced, while requests using the new Secret received HTTP 401.
The provider requires `keyWoVersion` on creation; changing it requires replacement and
does not make Upjet rotate the key. The open automation work is tracked in [TODO.md](TODO.md).

The following are manual GitOps procedures, not yet rehearsed end to end. Choose either
when rotation is needed. Keep each key's referenced client and metadata Secrets until
Crossplane has finished deleting that Key: the provider reads Secret references during
reconciliation, including deletion. The current generator creates each metadata Secret
alongside its Key, so retain it explicitly when removing the Key from the generator.
Regenerate the committed manifests and adjust any key-specific tests in each stage.

**Delete and recreate, with an outage:**

1. Remove the Key from the generator, retaining its client and metadata Secrets. Merge
   and wait for Flux to prune the Key and for its Crossplane finalizer to finish. Verify
   the old LiteLLM credential is revoked. Clients using it now fail authentication.
2. Change the SOPS value and restore the Key with the same policy in a second PR. Merge,
   wait for the new Key to become Ready and Synced, and test the new credential and its
   model access. Apply the updated Nix configuration on wyrm2 and verify OpenCode; other
   clients need their own credential rollout. The outage ends as each client switches.

**Overlap, to avoid a planned outage:**

1. Add a second SOPS Secret and Key with distinct resource and alias names and the same
   model policy, leaving the old key and Secrets intact. Merge and verify the new key is
   Ready, authenticates, and has the intended model access. Point wyrm2's Nix config at
   the new SOPS file and apply it only after the new key works; verify OpenCode. Migrate
   any other consumers before retiring their old credential.
2. In a later PR remove the old Key while retaining its referenced Secrets. Wait for
   Crossplane deletion and verify the old credential no longer authenticates. Remove the
   old Secrets from GitOps only afterward, in a cleanup PR.

The overlap path uses two independent virtual keys; confirm the new key works before
revoking the old one. SOPS changes need the normal cluster and host recipients, and a
merged SOPS change reaches wyrm2 only when its Nix configuration is applied.
LiteLLM v1.103.0 also has a `key/regenerate` endpoint with a caller-selected new key,
but virtual-key regeneration requires Enterprise licensing; it is not the procedure
used by this Crossplane provider.
