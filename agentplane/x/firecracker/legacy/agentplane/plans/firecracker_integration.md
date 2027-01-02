# Firecracker cluster integration

[Decision and rollout](https://github.com/agentydragon/ducktape/blob/fe778fd2f97cf9067bdb0e48b360b0f43dfd44e3/agentplane/plans/task_dag.md#firecracker_integration_design--choose-firecracker-integration-and-privilege-boundary) · [Launcher and staging admission](../controlplane/environments/docs/firecracker_sandboxes.md)

## Who needs privilege?

Compare who can launch a privileged Pod, change guest networking, read a sibling's
storage or credentials, and fence a failed guest. Include KVM scheduling, resource
accounting, node changes, maintenance, rollout and cleanup in each estimate.

- **Dedicated infrastructure namespace.** Compare ownership by the existing controller
  with a separate controller's narrower authority. The launcher's namespace governs
  admission. Pods cannot mount cross-namespace PVCs or Secrets, and namespaced owner
  references cannot cross namespaces. Resolve storage, identity, network policy and cleanup.
- **Exception in place.** Bound the API-server exemption and replacement policy. Start
  with the [unmerged proposal](https://github.com/agentydragon/ducktape/pull/18428).
- **Node helper or runtime integration.** Follow KubeVirt's division of privilege.
  Determine which device access the launcher needs and who creates, fences and removes
  TAP devices and firewall rules.
- **Existing systems.** Check maintenance and implemented behavior before recommending
  adoption, reuse of a component or borrowing a design. Include [Fast Sandbox](https://github.com/opensandbox-group/fast-sandbox),
  [Kata](https://github.com/kata-containers/kata-containers), [Cocoon](https://github.com/cocoonstack/cocoon-operator),
  [Setec](https://github.com/zeroroot-ai/setec), [SPACE](https://github.com/perplexityai/SPACE)
  and the archive status of [firecracker-containerd](https://github.com/firecracker-microvm/firecracker-containerd).

## What survives restore?

Compare each option with [same-Pod suspension](../controlplane/environments/docs/firecracker_sandboxes.md#control-and-ram-suspension).
Trace a running process and its RAM, disk consistency, checkpoint placement, Pod or node loss,
interrupted operations, clock repair and credential renewal before network admission. Identify
contract changes and their migration.

If the choice turns on Fast Sandbox, try its [Firecracker pool](https://github.com/opensandbox-group/fast-sandbox/blob/main/config/samples/pool-firecracker.yaml)
on disposable KVM before changing staging admission. Compare the privileged multi-guest
Fastlet and node agent with a dedicated namespace for our launcher. Can it boot our guest,
preserve separate state, Runtime and workspace volumes through its [rootfs, VM state and RAM checkpoint](https://github.com/opensandbox-group/OpenSandbox/blob/main/docs/architecture/fast-sandbox/checkpoints.md),
and restore guest identity and relay-only egress without exposing another guest's data?
