# Roaming nodes and per-node workloads

Goal: a roaming node being offline is normal and must not turn a Helm release, a Kustomization
or an alert red. Per-node workloads are split by host kind, one pod per node per purpose.
Burn this down as the steps land; delete it when the last one does.

## Host kinds (2026-12-17)

| Kind             | Nodes                                                                      | Online |
| ---------------- | -------------------------------------------------------------------------- | ------ |
| Talos, always on | `optiplex`, 6 `ovh-*`                                                      | yes    |
| NixOS, always on | `wyrm2`                                                                    | yes    |
| NixOS, roaming   | `rugged` (Ready ~18-46% of 3 days), `iguana` (`NotReady` since 2026-07-18) | no     |

Labels and taints that identify them: `node.kubernetes.io/role=roaming` and the
`node-role.kubernetes.io/roaming` taint (NixOS `nodeLabels`/`nodeTaints`), `node-vendor=talos`
(Terraform Talos patch, `cluster/terraform/main/logging.tf`; also `nixos` on `rugged` only).

## Failure mode

Helm, and Flux `wait: true`, treat a DaemonSet as rolled out only when every node's pod is
updated and ready. A pod on an offline laptop never is, so a chart bump times out and the
release stalls (`RetriesExceeded`), and every Kustomization that health-checks it stays red until
someone intervenes. `alloy-node` upgrades to `1.16.1` (Dec 10) and `1.17.0` (Dec 14) failed this
way.

Rule: a workload that runs on roaming nodes is a separate release with `disableWait`, so the
DaemonSet controller rolls each pod out when its laptop returns; the always-on release keeps
the wait, so a bad rollout still blocks. Releases select disjoint nodes. `seaweedfs_csi.py`
already disables the wait for a similar DaemonSet reason.

## Alloy: one pod per node

Today:

| Nodes            | Alloy pods per node                  | Releases                              |
| ---------------- | ------------------------------------ | ------------------------------------- |
| Talos            | 1 (+ `vector-talos-logs`, not Alloy) | `alloy-node`                          |
| NixOS, always on | 2                                    | `alloy-node`, `alloy-journal`         |
| NixOS, roaming   | 2                                    | `alloy-node-roaming`, `alloy-journal` |

`alloy-node`/`alloy-node-roaming`: pod logs (`pod-logs.alloy`) and kubelet metrics (`node.alloy`).
`alloy-journal`: `/var/log/journal` (`journal.alloy`), NixOS only. They are separate because a
DaemonSet has one pod template, the journal needs three host mounts as root, and Talos has no
journal. Splitting by OS keeps those mounts off Talos with one pod per node.

Target, one release per (OS, roaming):

| Release              | Nodes              | Config                          | Helm wait |
| -------------------- | ------------------ | ------------------------------- | --------- |
| `alloy-node`         | Talos              | `node.alloy` + `pod-logs.alloy` | on        |
| `alloy-node-nixos`   | NixOS, not roaming | the above + `journal.alloy`     | on        |
| `alloy-node-roaming` | NixOS, roaming     | the above + `journal.alloy`     | off       |

Roaming nodes are all NixOS today; a roaming Talos node would need a fourth release.

Steps (roll-safe: expand, migrate, contract; each its own PR):

- [x] Split `alloy-node` into always-on and roaming releases (the PR that adds this file).
- [ ] Combined config: concatenate `journal.alloy` after `node.alloy` + `pod-logs.alloy` for the
      NixOS releases (`make_config_map` already concatenates). Extend `test_alloy_config.py` to
      `alloy validate` it; check duplicate component labels and two `loki.write` blocks.
- [ ] Positions: the journal's live in `/var/lib/alloy-journal`; the chart takes one
      `storagePath`. Keep `/var/lib/alloy-node` as `storagePath` and mount
      `/var/lib/alloy-journal` as an extra volume, config path unchanged.
- [ ] Cut over: add `alloy-node-nixos`, make `alloy-node-roaming` NixOS-only with the journal, and
      delete `alloy-journal` in one change. Old and new may both read the journal for a moment
      and duplicate lines; keep the Loki labels identical and check whether Loki drops identical
      `(timestamp, line)` entries per stream before relying on it.
- [ ] Clean up: remove `alloy-journal` from alerts, dashboards, `alloy.md` and `endpoints`; widen
      `NODE_NAMES_REGEX` to the new release; delete `/var/lib/alloy-journal` on the nodes.

Until the cut over, `alloy-journal` has the same exposure as `alloy-node` and has not failed
yet; `disableWait` on it is the stopgap.

Open decisions: three releases, or two (Talos, NixOS) with `wyrm2` in the one that is not waited
on? Recommendation: three, since `wyrm2` is always on and should block on a bad rollout, though
that makes `alloy-node-nixos` a one-node release. Merged requests and limits need measuring
(today 70m/512Mi + 50m/256Mi, limits 2Gi / 512Mi). A merged pod holds the service-account token
and the journal mounts together; the journal pod has neither token nor RBAC today.

## Retire Node Feature Discovery

NFD puts about 100 labels on every node. Only two are consumed:

| Label                                             | Consumer                                                     | Replacement                                                                                 |
| ------------------------------------------------- | ------------------------------------------------------------ | ------------------------------------------------------------------------------------------- |
| `feature.node.kubernetes.io/system-os_release.ID` | `NIXOS_NODE_SELECTOR` (`alloy-journal`)                      | `node-vendor`; `wyrm2` and `iguana` lack it                                                 |
| `feature.node.kubernetes.io/pci-10de.present`     | `ollama/app.py`; the NVIDIA device plugin's default affinity | a static label on `wyrm2`; the plugin's affinity also accepts `nvidia.com/gpu.present=true` |

Splitting NFD like Alloy was rejected: it fixes a failure that has not happened (the release has
one `deployed` `0.20.1` in its history), and a second release of a chart that assumes one
installation needs `postDeleteCleanup: false` so that deleting it cannot prune the first
release's labels. Retiring it removes the DaemonSet, master and gc.

Steps:

- [ ] Add the static labels in node config: `node-vendor=nixos` on NixOS hosts and a GPU label on
      `wyrm2`. NixOS needs a `nixos-rebuild switch` per host; ask first.
- [ ] Switch the selectors (`NIXOS_NODE_SELECTOR`, `ollama`, the plugin's `affinity`).
- [ ] Delete the release. Keep the chart's post-delete prune on for this one deletion: it is what
      removes the stale NFD labels from the nodes.

Unchecked: consumers in `gaffer-private`; whether any workload wants the CPU-feature labels.

## Other workloads exposed to offline roaming nodes

From the 2026-12-17 DaemonSet inventory; none has been seen failing except `alloy-node`.

| Owner                                     | Roaming pod                                                                           | Wait                                       | Plan                                                                                                      |
| ----------------------------------------- | ------------------------------------------------------------------------------------- | ------------------------------------------ | --------------------------------------------------------------------------------------------------------- |
| `kube-prometheus-stack` (`node-exporter`) | `rugged`                                                                              | Helm wait, 3 upgrade retries               | split like Alloy, or `disableWait`                                                                        |
| `piraeus-cluster` Kustomization           | `piraeus-lvm-metrics-rugged` (pinned to `rugged`), `piraeus-drbd-metrics` (all nodes) | `wait: true`, 15m, checked every reconcile | cannot be healthy while `rugged` is off; check how it behaved, then move the roaming pods out of its wait |
| `piraeus-lvm-metrics`                     | ten one-pod DaemonSets, one per node (`wyrm2` has two)                                | via `piraeus-cluster`                      | find out why it is not one DaemonSet before touching it                                                   |
| `cilium`, `cilium-envoy`                  | `rugged`; `iguana` (`Pending`)                                                        | Helm-managed, no Flux owner found          | decommission `iguana` (below)                                                                             |
| `vector-talos-logs`                       | none (Talos only)                                                                     | `wait: true`                               | second per-node log pod on Talos; fold into Alloy later                                                   |
| `seaweedfs-csi-driver`                    | none                                                                                  | `disableWait` already                      | none                                                                                                      |

`iguana`: `NotReady` for five months, it keeps DaemonSets at "9 of 10" and every node-count alert
carrying an "ignore offline nodes" clause. Delete the Node object, or mark it retired; the owner
decides.

## Prevention

- [ ] A fleet check next to `cluster/validation/health_checks.py`: a HelmRelease or Kustomization
      that waits on a DaemonSet tolerating the roaming taint must opt out explicitly. It would
      have caught `alloy-node` and catches the rows above.

## Acceptance

- Taking `rugged` offline for a day turns no Helm release, Kustomization or alert red.
- `count by (node) (kube_pod_info{namespace="monitoring",created_by_name=~"alloy-node.*"})` is 1
  for every node, and no `alloy-journal` pod exists.
- `job="systemd-journal"` lines arrive per NixOS node with no gap beyond the rollout window.
- `AlloyNodeUnavailable` and `AlloyNodeRolloutStalled` cover every node-local release.
- Each node matches exactly one release, shown by a test.
- No NFD DaemonSet, and the NixOS and GPU selectors still match the intended nodes.

## Rejected

- One Alloy DaemonSet on all nodes with the journal mounts optional (a `hostPath` type that does
  not fail; the component tolerating a missing path): not tried; it puts root journal mounts on
  Talos nodes, which have no journal.
- Retry forever (`remediation.retries: -1`) on one release: it leaves the release red whenever
  the laptop is off and reruns the full wait each time.
