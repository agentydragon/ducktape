# Reviving OpenShell for an experiment

The [2026-07-31 removal](https://github.com/agentydragon/ducktape/pull/3607)
retired the global `openshell-system` gateway and its only consumer, OpenClaw.
**Do not restore a global install or use OpenShell unattended.**

[Revisit the operator](../../plans/personal_agents/TODO.md#conditional-experiments)
only with custom startup and authenticated ingress. The Docker driver reached
startup locally; the Kubernetes operator blocked the whole harness (F11, F13).
See [the decision](verdicts.md#isolation-and-sandboxing) and
[measured failures](findings/openshell.md):

- F1: a second supervisor invocation permanently breaks the sandbox SSH relay.
  Never run `kubectl exec` into a sandbox pod. It reproduces the failure but
  did not cause the silent 2026-07-28 production wedge. The trigger remains
  unknown; ordinary `exec`, the `process` tool alone, six abandoned yielding
  background sessions and a `gh`/`git` probe were ruled out.
- F2: egress controls cover only processes under the supervisor. Keep a
  NetworkPolicy for pod isolation.

Start with `k3d` for plugin, policy and startup tests. Use production only
for questions requiring cluster identity or cluster-only services. Like
`agent-lab`, scope the gateway, namespace, policy and sandboxes to one
experiment Kustomization. Set an expiry in a `CLEANUP` tombstone and prepare
the revert PR before starting.

## What it was

| Piece      | Detail                                                                                                                                                                         |
| ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Chart      | `openshell-operator` **0.4.0** from `oci://ghcr.io/lensapp/charts` (Lens-authored, wrapping NVIDIA's OpenShell and delegating runtime pods to `kubernetes-sigs/agent-sandbox`) |
| Gateway    | bundles OpenShell gateway **0.0.90**, a **stateful** StatefulSet with a SQLite DB                                                                                              |
| CRDs       | `openshell{sandboxes,policies,providers,providerprofiles,workspaces}.openshell.lenshq.io`, installed `CreateReplace`                                                           |
| Namespaces | `openshell-system` (gateway + operator), `openshell-sandboxes` (runtime pods)                                                                                                  |

NVIDIA also publishes its own chart (`oci://ghcr.io/nvidia/openshell/helm-chart`)
independent of the Lens one. The cluster used Lens's.

Everything is recoverable from git: `git show 63aa2a1d7^:cluster/k8s/agents/openshell/<path>`.

## Deployment constraints

1. **The sandbox namespace needs privileged Pod Security.** OpenShell's
   supervisor requires an Unconfined AppArmor profile plus `SYS_ADMIN`,
   `NET_ADMIN`, `SYS_PTRACE` and `SYSLOG`. The cluster default is `baseline`,
   which rejects every generated sandbox pod _before scheduling_ — so the
   failure looks like nothing happening rather than an error.
2. **Own the sandbox policy explicitly.** The community image copies its own
   `/etc/openshell/policy.yaml` into the gateway when `openshell sandbox create`
   gets no `--policy`, and the mutable `openclaw:latest` tag has historically
   granted unrelated Claude, GitLab and NVIDIA egress that way. Package your own
   policy into a ConfigMap and pass its path; keep the security boundary
   independent of image contents.
3. **Do not chain it behind the shared mitmproxy.** `openshell-sandboxes` was
   deliberately excluded from the Kyverno mitmproxy injection and the
   force-proxy Cilium policy. OpenShell's supervisor proxy needs to see and
   authorize the original HTTPS requests; a second intercepting proxy in front
   of it breaks credential substitution.
4. **The chart does not expose `storageClassName`** for the gateway's
   StatefulSet claim, and this cluster has no default StorageClass. The old
   install needed a Flux `postRenderer` for the gateway plus a Kyverno
   `ClusterPolicy` defaulting the claim templates on OpenShell-managed
   `Sandbox` objects.
5. **The gateway is stateful and its schema migrates forward only.** 0.0.90
   applied a workspace migration that 0.0.86 cannot read. Do not downgrade a
   gateway that has already run.

If you pair it with OpenClaw again, you also need the CLI name-length shim
(`openshell-cli-compat`, mounted over the plugin's `command`), which tracks
`openclaw/openclaw#114177` — a draft at the time of the trial. Check for a migration for existing sandbox names.

## Teardown

Follow [Retire a CRD operator](../../cluster/docs/runbooks/crd_operator_retirement.md).
Pruning the controller and custom resources in one GitOps commit stranded all
five CRDs and left `openshell-system` in `Terminating`. An `OpenShellProvider`
still had its `openshell.lenshq.io/provider-cleanup` finalizer.

The historical patch was safe **only** because the controller was gone and the
gateway no longer existed, so deregistration had become a no-op:

```bash
kubectl -n openshell-system patch openshellprovider agentydragon-github \
  --type=merge -p '{"metadata":{"finalizers":[]}}'
```

Never clear the namespace’s own `spec.finalizers` via `/finalize`: that orphans
its contents in etcd. The [later OpenClaw cleanup](../../cluster/archive/2026_08_openclaw_namespace_retirement.md)
covered a stuck `OpenClawInstance`, its StatefulSet, 21 GiB of PVCs and three
`openclaw.rocks` CRDs.
