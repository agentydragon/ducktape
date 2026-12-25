# Runbook: Kubernetes minor upgrades on the Talos cluster

Upgrades the control plane and the Talos nodes' kubelets one Kubernetes minor at a
time, by changing `kubernetes_version` and applying each node's Talos machine
configuration. Not a Talos OS upgrade: that is
[talos_cluster_upgrades.md](talos_cluster_upgrades.md). NixOS workers (`rugged`, `wyrm2`,
`iguana`) take their kubelet from nixpkgs (`pkgs.kubernetes` in
<../../../nix/nixos/modules/k8s-worker.nix>); it must stay within the skew policy of
`kubernetes_version`.

## Do not run `talosctl upgrade-k8s` as-is

Observed 2026-12-18 (`talosctl` v1.14.7 against Talos v1.14.0, `--to 1.36.8 --dry-run`):

- Without `--upgrade-kubelet=false` it contacts every Kubernetes node on the Talos API
  (`:50000`) and fails at the NixOS workers, which have none.
- Its manifest phase adopts about 20 live objects into
  `talos-bootstrap-manifests-inventory` and overwrites local state: CoreDNS to 1.14.7
  without the live-only `topology.kubernetes.io/zone: hil-ovh` nodeSelector, and
  `talos-cloud-controller-manager` back from v1.14.0 to v1.13.0 although a Flux
  HelmRelease owns it. No flag skips that phase.

Use the dry run only as the pre-flight in step 2.

## Safety rules

- One minor at a time, to the newest patch. Never downgrade a minor; the rollback is an
  etcd restore (below).
- The API server moves first. A kubelet is never newer than the API server and at most
  three minors older.
- Order: control planes, then Talos workers; finish and verify one node before the next.
  A node's apply moves its kube-apiserver, kube-controller-manager and kube-scheduler
  together, so for a while a newer scheduler runs beside older API servers, against the
  skew rule. Keep that harmless: roll the node holding the `kube-scheduler` and
  `kube-controller-manager` leases last
  (`kubectl -n kube-system get lease kube-scheduler kube-controller-manager`). On the
  1.37.4 hop the new scheduler could not list `DeviceTaintRule` (`resource.k8s.io/v1`, new
  in 1.37) from the 1.36 API servers, stayed unready, and could have won the lease and
  stalled scheduling. etcd order is free: these applies do not restart etcd, so the etcd
  leader (`talosctl etcd status`) needs no special place.
- Soak at least a day on each minor before the next hop.
- Do not start during an unexplained control-plane, etcd or storage incident.

## 1. Baseline

- `kubectl get nodes -o wide`, Flux, active alerts, `kubectl get pdb -A`. Record known
  unrelated failures so they are not counted against the upgrade.
- Every in-cluster component's documented Kubernetes range includes the target. Bump
  those that fall short first, through the normal dependency flow. On 2026-12-18 these
  fell short of 1.36: Cilium 1.19, Kyverno 1.19, KubeVirt 1.8 (all rolled by 2026-12-19);
  and of 1.37: CNPG 1.30, cert-manager 1.21 (both rolled by 2026-12-19), and KEDA 2.21,
  Cilium 1.20, KubeVirt 1.9, which list no 1.37 and were left in place; the 1.37.4 hop
  left all three healthy. Recheck; versions move. Cilium 1.20 needs Gateway API CRDs at least v1.6.1; roll it per
  [network.md](../network.md) § Apply and roll agents.
- etcd snapshot from a follower. There is no automated etcd backup (the `talos-backup`
  item in [plan.md](../plan.md) is open):

  ```bash
  talosctl --nodes <follower-ip> --endpoints <follower-ip> etcd snapshot <path>
  ```

  The file holds every Secret in plaintext: encrypt it and keep it off the node.

- A saved, targeted plan for every Talos node at the current `kubernetes_version`
  shows no pending changes, or only drift you can explain
  ([talos_cluster_upgrades.md](talos_cluster_upgrades.md) § 2).

## 2. Pre-flight dry run

Read-only. Without `--with-docs=false --with-examples=false` it also plans changes to
machine configuration.

```bash
talosctl --nodes <cp-ip> --endpoints <cp-ip> upgrade-k8s --to <version> --dry-run \
  --upgrade-kubelet=false --with-docs=false --with-examples=false
```

Expect `Talos version … is compatible with Kubernetes version <version>` for each
control plane, then the removed-flag and removed-API checks without complaints. Stop on
any complaint. The manifest diff at the end is the hazard above; never apply it.

## 3. Bump and apply per node

1. Land the `kubernetes_version` change in `cluster/terraform/main/variables.tf`.
2. For each node, in order, create a saved plan for that node only:
   `talos_machine_configuration_apply.kimsufi["<node>"]`, or
   `talos_machine_configuration_apply.home_worker["optiplex"]`. Use the plan commands in
   [talos_cluster_upgrades.md](talos_cluster_upgrades.md) § 2.
3. The plan should change only Kubernetes component and kubelet image tags. Stop on any
   other changed path, replacement, or unrelated node. Observed for 1.35.1 to 1.36.8 on
   2026-12-19: control planes changed the five component image tags, workers the kubelet
   tag, plus this known drift, present before any version bump and safe: `auto: "off"` re-quoted as `'off'` on every OVH node, and on the
   three control planes the embedded `talos-cloud-controller-manager` manifest moving from
   v1.13.0 to v1.14.0, which matches the live Flux release.
   Talos 1.14 resolves `staged_if_needing_reboot` to `auto`, so an apply can reboot the
   node: apply one node at a time and expect it.
4. Apply the saved plan, not a new one.

## 4. Verify

After every node: the node reports the new kubelet version, the control-plane static
pods run the new image, `talosctl etcd status` shows three healthy members, workloads on
the node stay Running, Flux reconciles, and no new alert fires.

The first control plane's scheduler may stay `0/1` until a second control plane runs the
new minor, with `Failed to watch` errors for an API the older servers lack. Expected; it
must be Ready once two API servers are on the new minor. Services whose pods sit on a
node you just applied can fail briefly (on 2026-12-19 KEDA got Mimir 502s for about
four minutes while the node holding all Mimir query pods restarted).

After the **first** control-plane node, also confirm CoreDNS (image and nodeSelector) and
`talos-cloud-controller-manager` (image) are unchanged. Applying machine
configuration did not re-run Talos's bootstrap manifests on the 1.36.8 hop (2026-12-19:
CoreDNS v1.13.2 with its `hil-ovh` selector and the CCM v1.14.0 were unchanged after
every control plane). If either changes, stop.

## 5. Close out

When the control plane reaches the minor the NixOS kubelets run, remove
`KubeVersionMismatch` from the `null` route in <../../cdk8s/monitoring/stack.py>, where it
is muted for this skew. The alert staying quiet confirms the skew is gone; if it fires,
another component differs.

After every hop, once all three control planes run the new minor, set `apiServerMinor` in
<../../../nix/nixos/modules/k8s-worker.nix> to it. When it equals the NixOS kubelets'
minor, promote that file's skew `warnings` entry to an `assertions` entry.

## Rollback

A minor cannot be downgraded. Restore etcd from the snapshot using Talos's etcd disaster
recovery procedure; it has not been rehearsed here.
