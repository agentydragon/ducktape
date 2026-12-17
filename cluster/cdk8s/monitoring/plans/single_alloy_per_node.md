# One Alloy per node

Goal: every node runs exactly one node-local Alloy pod. NixOS nodes get a config that also reads
the journal. Burn this down as the steps land; delete it when the last one does.

## Today (2026-12-17)

| Nodes                                                                     | Alloy pods per node                  | Releases                              |
| ------------------------------------------------------------------------- | ------------------------------------ | ------------------------------------- |
| Talos: `optiplex`, 6 `ovh-*`                                              | 1 (+ `vector-talos-logs`, not Alloy) | `alloy-node`                          |
| NixOS, always on: `wyrm2`                                                 | 2                                    | `alloy-node`, `alloy-journal`         |
| NixOS, roaming: `rugged`, `iguana` (`iguana` `NotReady` since 2026-07-18) | 2                                    | `alloy-node-roaming`, `alloy-journal` |

- `alloy-node` / `alloy-node-roaming`: pod logs (`pod-logs.alloy`) and kubelet metrics (`node.alloy`).
- `alloy-journal`: `/var/log/journal` (`journal.alloy`), NixOS nodes only (NFD `system-os_release.ID=nixos`).
- Helm waits on a DaemonSet until every node's pod is updated and ready, so an offline laptop
  stalls the release. `alloy-node` failed this way on `1.16.1` and `1.17.0`; the roaming split in
  this PR fixes that for it. `alloy-journal` has the same exposure and has not failed yet.

## Why two pods exist

A DaemonSet has one pod template. The journal collector needs `/var/log/journal`,
`/etc/machine-id` and its own positions directory mounted, as root; Talos has no journal.
Splitting by feature (journal or not) was the easy way to keep those mounts off Talos. Splitting by
OS gives the same isolation with one pod per node.

## Target

One release per (OS, roaming) group, each selecting disjoint nodes:

| Release              | Nodes              | Config                          | Helm wait           |
| -------------------- | ------------------ | ------------------------------- | ------------------- |
| `alloy-node`         | Talos              | `node.alloy` + `pod-logs.alloy` | on                  |
| `alloy-node-nixos`   | NixOS, not roaming | the above + `journal.alloy`     | on                  |
| `alloy-node-roaming` | NixOS, roaming     | the above + `journal.alloy`     | off (`disableWait`) |

Roaming nodes are all NixOS today. A roaming Talos node would need a fourth release; the
disjointness test catches a node that matches none or two.

## Steps

Roll-safe order (expand, migrate, contract); each step is its own PR.

- [x] Split `alloy-node` into always-on and roaming releases (this PR).
- [ ] Combined config. Concatenate `journal.alloy` after `node.alloy` + `pod-logs.alloy` for the
      NixOS releases (`make_config_map` already concatenates files). Extend `test_alloy_config.py`
      to `alloy validate` the combined file. Check for duplicate component labels and for two
      `loki.write` blocks.
- [ ] Positions. The journal's positions live in `/var/lib/alloy-journal`; the chart takes one
      `storagePath`. Keep `/var/lib/alloy-node` as `storagePath` and mount
      `/var/lib/alloy-journal` as an extra volume with the config's path unchanged, so no
      position is lost.
- [ ] Cut over. Add `alloy-node-nixos` and switch `alloy-node-roaming` to NixOS-only with the
      journal; delete `alloy-journal` in the same change. While old and new both read the journal,
      lines can duplicate. Keep the Loki labels identical; check whether Loki drops identical
      `(timestamp, line)` entries per stream before relying on it.
- [ ] Clean up. Remove `alloy-journal` references from alerts, dashboards, `alloy.md` and
      `endpoints`; widen the two node alerts' name regex (`NODE_NAMES_REGEX`) to the new release.
      Delete `/var/lib/alloy-journal` on the nodes after a release with no reader.

## Open decisions

- Three releases, or two (Talos, NixOS) with `wyrm2` in the NixOS release that Helm does not wait
  on? Recommendation: three. `wyrm2` is always on, and an always-on node should block on a bad
  rollout.
- Resources. Today: requests 70m/512Mi (node) + 50m/256Mi (journal), limits 2Gi / 512Mi. Merged
  limits and requests need measuring, not adding.
- Privileges. The journal pod runs with `rbac.create: false` and no service-account token; the
  node pod needs both. A merged pod has the token and the journal mounts together.
- `vector-talos-logs` is a second per-node pod on Talos nodes and not Alloy. Folding it in is out of
  scope here.

## Acceptance

- `count by (node) (kube_pod_info{namespace="monitoring",created_by_name=~"alloy-node.*"})` is 1
  for every node, and no `alloy-journal` pod exists.
- `job="systemd-journal"` lines arrive per NixOS node with no gap beyond the rollout window.
- The `alloy` Kustomization stays `Ready` while a roaming node is offline.
- `AlloyNodeUnavailable` and `AlloyNodeRolloutStalled` cover every node-local release.
- A test shows each node matches exactly one release.

## Rejected

One DaemonSet on all nodes with the journal mounts made optional (`hostPath` type that does not
fail, journal component tolerating a missing path). Not tried: it puts the root journal mounts on
Talos nodes, which have no journal, to save an OS split.
