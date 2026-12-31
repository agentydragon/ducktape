# Roaming node controller

Marks a roaming laptop node (one tainted `node-role.kubernetes.io/roaming=true:NoSchedule`)
as out of service while its kubelet is silent, so the cluster treats an offline laptop as
gone instead of failing, while keeping its Node object and everything bound to it.

Isolated laptops can still be in use. The evaluated Medik8s Self Node Remediation
strategy reboots nodes on loss of API contact. Running separate k3s clusters and
federating them would add a control plane to each laptop.

## Behavior

A roaming node whose kubelet Lease (`kube-node-lease/<node>`) has gone five
minutes without renewal and whose status is no longer `Ready` gets the taint
`node.kubernetes.io/out-of-service=nodeshutdown:NoExecute` and the label
`roaming.allegedly.works/offline=true`. The controller adds the label to
already-tainted laptops without changing the taint timestamp.

The first Lease renewal younger than the Lease's `leaseDurationSeconds` clears
both the taint and the label. The controller watches Leases, so this follows
the renewal within about a second. The kubelet renews every 10 seconds.

Nodes without the roaming taint are never touched. A single optimistic patch
updates the taint and label, preserving concurrent edits from the node lifecycle
controller. The five-minute delay outlasts a suspend/resume or a Nebula
re-handshake and limits how often a flapping link can evict pods.

[metrics-server](../../cdk8s/metrics_server.py) uses
`--node-selector=roaming.allegedly.works/offline!=true` to stop scraping the absent
kubelet every 15 seconds. Unlabeled nodes stay eligible. A laptop becomes eligible
again as soon as the label clears.

## What the taint does

Upstream Kubernetes (checked in the 1.35 source) reacts to the taint as follows:

- **DaemonSets** that do not tolerate it drop the node from `desiredNumberScheduled` and the
  other status counts, and delete their pod there. Helm's `--wait`, Flux's kstatus health
  check and `KubeDaemonSetRolloutStuck` all compare those counts, so they see a finished
  rollout.
- **Pod GC** force-deletes Terminating pods on a node that is NotReady and carries this
  taint key (only this key). Without that, a pod deleted on an offline node stays
  Terminating forever. The DaemonSet rolling update counts it as unavailable, which is the
  deadlock in
  [the promtail incident](../../docs/lessons_learned/2026_07_31_promtail_daemonset_roaming_deadlock.md).
- **Taint eviction** deletes every other pod there that does not tolerate the taint. The
  attach-detach controller force-detaches the node's volumes.

The Node object is retained. Its other labels, PVCs and PV node affinity are untouched.
A pod pinned to a laptop-local volume is recreated Pending and schedules back when the
laptop returns.

**Gotcha:** a DaemonSet that tolerates every taint (`- operator: Exists` with no key and no
effect, a common chart default) still counts an offline laptop and still blocks on it. The
cdk8s fleet rule `daemonsets_leave_offline_nodes` rejects it in generated manifests; Helm
charts need their values checked (Cilium's are overridden in
`cluster/terraform/main/cilium-values.yaml`).

**Gotcha:** upstream documents this taint for nodes that are actually shut down. A laptop
that is running but cut off from the API server for 5 minutes has its pods deleted. Its
kubelet kills them when it reconnects. That is safe for DaemonSets and node-local storage. A
writer to replicated storage placed on a laptop would need fencing first.

## Running

One replica on the OVH nodes, `Recreate` strategy, no leader election. Deployment:
`cluster/cdk8s/roaming_node_controller.py`. Tests: `bbr test //cluster/controllers/roaming_node_controller/...`.

## Compatibility

- **Runs:** one instance, namespace `roaming-node-controller` in the ducktape cluster.
- **Cut:** `on rollout`.
- **Outside:** the taint and label already on laptop Nodes.
