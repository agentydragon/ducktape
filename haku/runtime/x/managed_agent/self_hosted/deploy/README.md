# Runtime B deployment archive

This directory preserves the self-hosted Managed Agent's Kubernetes manifests beside
the Haku component that owns them. Runtime B is unwired: there is no Flux
Kustomization, artifact registration, or source checkout for this deployment.
The environment key remains SOPS-encrypted in `environment-key.sops.yaml`.

## Reactivation conditions

Reactivation requires an
explicit decision to run Runtime B again, plus all of the following in the same reviewed
plan:

1. Choose the worker image lifecycle. Either restore a CI build/publish workflow and
   Flux image tracking, or deliberately build, publish, and pin an image by hand. The
   `.#haku-managed-agent-image` output and recipe remain available for manual builds.
   The Haku NixOS system is excluded from routine Attic targets; flake-specific image
   outputs are not part of that target set.
2. Create a fresh Anthropic vault with the required MCP credentials and supply its ID
   as `HAKU_MANAGED_AGENT_VAULT_ID`; the old shared vault and its credentials were
   deleted. Confirm the environment key, clone credentials, and image-pull
   credentials are also valid. `deployment.yaml` still clones haku-state from Forgejo
   with one `.netrc` host. Point `HAKU_STATE_REPO_URL` at GitLab with
   `haku-gitlab` (`username`/`token`) and give the entrypoint a second `.netrc` entry.
3. Restore the Flux Kustomization, artifact registration, and source sparse-checkout
   path. Verify the decryption key, dependencies, and selected image before allowing
   reconciliation.
4. Run a deployment smoke test and confirm the worker can execute and report a tool
   result before treating Runtime B as active.

The environment key was generated in the Anthropic Console, not by the API. To rotate
it after an explicit reactivation, update the `environment_key` field in
`environment-key.sops.yaml` with `sops` and coordinate the value with the environment.
The path is covered by the repository's SOPS rule for cluster deployment secrets.

The worker clones the ducktape mirror at `git.allegedly.works/agentydragon/ducktape`,
not GitHub, because the haku-sandbox egress proxy blocks GitHub. That mirror is bumped
manually; confirm it contains the intended recent ducktape history because Haku reads
it as a source. The operating manual and run procedure come from the separate
`haku-state` clone; the old `haku/base` and `haku/run.md` manual paths are retired.

The `haku` Forgejo user's read grants on `agentydragon/ducktape` and
`agentydragon/gaffer-private` are Terraform-managed alongside those adopted Forgejo
repos in `tf/gitops/forgejo-agentydragon-repos`.
