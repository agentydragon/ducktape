# Agent Framework deployment decisions

[Prototype](README.md) · [Runtime comparison](../../../plans/runtime_options.md) ·
[Security invariants](../../../docs/security.md#invariants--preserve-these-when-changing-anything)

## Resolve authority before wiring a Pod

- Replace the retired Console MCP catalog. Select sources, grant only the
  required operations and test allowed and denied calls under the actual
  [egress policies](../../../TODO.md#permissions). Check both containers.
  Keep credentials outside images and out of shared checkouts.
- Choose an identity for `pods/exec` in `haku-sandbox`. Compare the
  `haku-k8s` JWT via `kubeapi` with an in-cluster ServiceAccount.
  [`haku-sandbox-admin`](../../../../cluster/cdk8s/haku/rbac.py) allows
  namespace-wide exec and Secret access. Check [bindings](https://github.com/agentydragon/ducktape/blob/rendered/cluster/generated/haku/rbac/rbac.k8s.yaml)
  and effective access for the selected principal. Targeting the local Pod
  in code alone cannot limit a broader grant.
- Review GitLab access to `haku-state`. Separate private writes from
  Ducktape reads. Check which credentials the shell can read, where
  `pygit2` sends them and how shell Git authenticates from its own home.
  Keep the [web login](../../claude_web_env/README.md) and worker grants distinct.
- Choose `HAKU_MODEL`, summary model, virtual-key budget and trace destination.
  Check access to inputs, logs and retained history for both models.

## Build and test the proposed split

One non-root Pod in `haku-sandbox`, shared `/workspace` on `emptyDir`.
Keep the deployment and perimeter operator-owned.

1. Package `:serve` with the [Python OCI rules](../../../../devinfra/oci/py_image.bzl).
   Include `pygit2` for startup clones. Keep the toolchain in a separate
   `tools` container.
2. Use the shared [apt extension](../../../../devinfra/bazel/oci.MODULE.bazel)
   (`apt.install` with `dependency_set`, `use_repo`, [`:flat` layer](../../../../devinfra/x/firecracker/vm_pod/BUILD.bazel)).
   [Package proposal](https://github.com/agentydragon/ducktape/blob/c1b8ec009b8b7612b0adbdf6ef4cb71c8faf6f2b/haku/runtime/x/agent_framework/trixie_haku_agent.yaml)
   for `amd64`, `trixie` and `trixie-security` — `ca-certificates`, `curl`,
   `git`, `postgresql-client`. Supply `kubectl`, `fastmcp` and the
   [Haku CLI](../../../plans/haku_tooling_delivery.md) separately.
   Confirm any remaining need for a forge CLI.
3. Replace the local [shell](agent.py) with `sh -lc` via `pods/exec` into
   `tools`. Resolve Pod name via downward API. Set namespace, container,
   kubeconfig and working directory explicitly. Run blocking Kubernetes
   streams off the event loop. Preserve combined output and tail limit.
4. Smoke-test both images and runfiles in CI. Verify non-root checkout
   access and Git push scope before wiring publication and Flux.

## Prove recovery and wake handling

- Authenticate `POST /wake` before exposing it. Decide between a GitLab
  webhook, timer or both. Test concurrent and duplicate wakes, queued work,
  interruptions and uncertain external effects across restarts. Check who
  can read the reply and the logged excerpt.
- Refresh both checkouts between wakes without losing local edits or
  unpushed commits. [Startup refresh](bootstrap.py) hard-resets existing
  clones. Test recovery from `haku-state` after losing `emptyDir`.
  Check Ducktape history reads across the longest wake gap. Compare the
  [default depth](config.py) of 1 with [Runtime B’s 500](../managed_agent/self_hosted/entrypoint.sh).
- Choose in-memory history or Valkey. For Valkey decide reuse, PVC size
  and AOF policy (`everysec` candidate). Check retention, compaction,
  reconnect and resume by session ID. Reconcile pending work even after
  complete cache loss.
