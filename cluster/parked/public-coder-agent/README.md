# public-coder-agent

Parked OpenClaw agent for public PRs from `agentydragon-agent`'s forks.
[Tooling and access checks](TOOLING.md) · [Resumption tests](TODO.md)

## Paused

Paused over model-limit ownership. Flux applies neither the
[app](../../cdk8s/public_coder/app.py) nor the
[backup](../../cdk8s/public_coder/backup.py). The Namespace, access Roles,
gateway grants, external routes and tenant grant were removed. No state,
diagnostics or recording PVC remained on 2026-12-18. The last state snapshot
(2026-10-09) is in Restic in the retained SeaweedFS bucket
`public-coder-agent-backups`. The IAM identity and key survived outside
Kubernetes. Keep `backup/repository.sops.yaml` for recovery.

The KubeVirt devbox, SSH route, Iron proxy and Haku Kubernetes API proxy
are retired. Resuming the app grants no Kubernetes access. The remaining
`public-coder-agent-{node,cluster-metadata}-reader` ClusterRoles serve
Agentplane's `public-inventory` independently.

## Resuming

Keep replicas at zero until state, image, model budget, grants and routes
are ready.

1. Move the app under an active [manifest root](../../AGENTS.md#parked-applications).
   Add a Flux Kustomization for `app/` in `generate_manifests.py` (it renders the Namespace),
   and drop the parked annotation, per `cluster/AGENTS.md`.
2. Restore the gateway-side attachment from the commit that removed it (git history of
   `cluster/cdk8s/public_coder/egress.py`, `add_gateway_resources`): the standing Identity,
   PolicySet, PolicyBindings, credential copies and network policies, plus the Identity's
   Action PolicyBinding in `actions_staging_policies.py`. For ClickHouse access, restore the
   `public_coder_analytics` reader, its Secret and the app's two env vars from git history too. Add `public-coder-agent` to
   staging's `{external,standing}_workload_namespaces` and declare its standing registration,
   whose Secret holds the relay's SVID.
3. Add `public-coder-agent` back to the `public-coder-agent` LiteLLM key's reflection list
   (`litellm/crossplane_keys.py`).
4. Add `public-coder-agent` back to `seaweedfs/cluster.py` `TENANTS`, and restore the
   backup's `s3.PrivateBucket` (`adopt_existing=True`) from the git history of
   `public_coder/backup.py`; it adopts the retained bucket and its key.
5. Restore state from Restic, [check ownership and integrity](TODO.md)
   before migration, then re-enable backups.
6. Restore the Authentik proxy route: the HTTPRoute in `authentik/proxy_routes.py` (600s
   timeout), and the `public-coder-agent-sso.yaml` blueprint (application and proxy provider)
   from git history, with its embedded-outpost entry.
7. Add a Matrix bot: a `Bot` in the provisioner's `BOTS`
   (`cluster/provisioners/matrix_user_provisioner/`) and its password Secret on the Job.
   `@public-coder-agent:allegedly.works` was deactivated and erased on 2026-12-18, and Synapse
   does not reuse deactivated user IDs, so pick a new localpart.

Before switching the app on, port the [archived workflow](../../../openclaw/parked_image_ci/openclaw-image.yml)
to the [Nix image roster](../../docs/container-images.md#adding-a-new-container-image)
as `openclaw-image`. Use the GitLab repository in the [image pins](app/image-pins/kustomization.yaml)
and restore [pull-secret reflection](../../docs/container-images.md#gitlab-hosted-images)
for this namespace. The old workflow calls the removed `nix-image.yml`.

The [roster runner](../../../devinfra/ci/nix_images.py) runs `smoke` on the
host with the built archive at `result`. Port the workflow's Docker wrapper
so it extracts `openclaw.json5` from the [rendered config](https://github.com/agentydragon/ducktape/blob/rendered/cluster/parked/public-coder-agent/app/app.k8s.yaml)
and mounts it alongside the [in-container script](../../../openclaw/parked_image_ci/smoke-openclaw-image.sh).
Publish and pin the fresh image. Ensure it contains the gRPC-capable
`agentplane` CLI and verify `agentplane egress rules` through the sidecar.
Verify model budgets and credentials first. Memory search is disabled. The
previous route used Qwen3 Embedding 4B on Wyrm2. Before enabling search,
configure an available embedding service. Rebuild the durable index if the
embedding identity changes.

After the [resumption checks](TODO.md), scale up and verify the
[tooling and access boundaries](TOOLING.md).

## Egress model

- The [NetworkPolicies](../../cdk8s/public_coder/app.py) allow kube-dns,
  the staging Agentplane gateway and LiteLLM. Only LiteLLM and loopback
  bypass the proxy. The [relay](../../cdk8s/public_coder/egress.py) alone
  mounts `svid-public-coder-agent`. ServiceAccount token automount is off.
  Restore the standing Identity's rules for credential substitution.
  [Route checks](TOOLING.md#egress-rules)
- Keep the plain Deployment. The operator allowed unrestricted TCP 443,
  which additive policies cannot subtract. The trusted-proxy gateway binds
  to LAN, so admit only the Authentik outpost to prevent forged
  `x-authentik-username`. The SSO provider shared a blueprint owner with
  embedded outpost membership ([#987](https://github.com/agentydragon/ducktape/issues/987)).
- With `sandbox.mode: "off"`, agent code can read the harness environment.
  Keep upstream credentials at the gateway wherever possible. Review
  [OpenShell's limits](../../../docs/personal_agents/findings/openshell.md)
  before changing isolation.

## Matrix

Bundle the plugin as a trusted extension for state-store access. In 2026.9.5,
`plugins install` skipped the E2EE native binary via `--ignore-scripts`.
Keep [Matrix](../../cdk8s/public_coder/config.py) DM-only for
`@agentydragon:allegedly.works` until rooms have explicit policy.
Set `channels.matrix.proxy` for the plugin's own dispatcher.

The former provisioner set the bot password only at creation, preserving
cached sessions. The gateway substituted it only in the Synapse login body.
The response could still expose a session token. Prefer a scoped access
token once rotation can preserve Haku Console's independent session.

## Other revival constraints

- `local-path-ovh-hdd` did not enforce claim size. Choose quota-enforcing
  storage before relying on workspace bounds. Consider OpenEBS LVM on OVH.
- Profile the image before expanding it. The gateway, Matrix plugin and
  formatter hooks share the closure. Manual live acceptance needs an
  explicitly authorized host and identity.
