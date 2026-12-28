# Serial Talos OS upgrades

OVH bare metal and OptiPlex. Separate procedures for [Kubernetes minors](talos_kubernetes_upgrades.md)
and [evacuation or reimaging](piraeus_node_roll.md). A machine configuration apply changes
the installer setting. [`talosctl upgrade`](https://docs.siderolabs.com/talos/v1.14/configure-your-talos-cluster/lifecycle-management/upgrading-talos)
changes the running OS.

## Safety rules

- **One node at a time, workers first.** Finish recovery before the next node.
  Require three healthy etcd members before and after each control-plane roll.
- Never force an eviction or upgrade, bypass a PDB, or delete a PVC or PV.
  [Strict-local Piraeus](../piraeus.md#storage-classes) Pods may wait for their node.
  Draining discards `emptyDir` data. Stop for operator review if safe eviction fails
  or a critical singleton lacks approved downtime.
- Preserve explicit hostname, addresses and podCIDR.
  [Prior incident](../lessons_learned/2026_03_07_talosctl_upgrade_hostname_loss.md) — identity drift
  and an unsafe apply led to server replacement and lost quorum.

## 1. Establish the baseline

Work in `cluster/` with [direnv](../../.envrc) and operator-authorized access.
Set `node` and `ip` to the selected node's name and Nebula IP. Record the baseline.

- Role, Talos and Kubernetes versions, hostname, InternalIP, podCIDR, labels and taints.
- Node utilization, workload placement, PDBs, claims and PV node affinity.
  For each affected CNPG cluster, map instances to nodes and identify the primary.
  Require all members healthy and a ready off-node replica for each replicated cluster.
- Flux, active alerts, warnings and known unrelated failures (including roaming nodes).
  Stop on unexplained control-plane, storage or application incidents.

### SeaweedFS volume servers

For **each** `seaweedfs-volume-*` Pod on the target, inspect repair Jobs and logs.
Match master DataNode addresses to Pods and nodes. Count only healthy servers on Ready
nodes. Set `target_data_node` to the exact master address, e.g.
`seaweedfs-volume-hdd-2.seaweedfs-volume-hdd-peer.seaweedfs:8444`.

```bash
kubectl get --raw '/api/v1/namespaces/seaweedfs/services/http:seaweedfs-master:9333/proxy/vol/status' |
  jq --arg target "${target_data_node:?set exact DataNode address}" '
    [
      .Volumes.DataCenters
      | to_entries[] | .key as $dc
      | .value | to_entries[] | .key as $rack
      | .value | to_entries[] | .key as $node
      | .value[]
      | {
          id: .Id,
          collection: .Collection,
          disk: (if .DiskType == "" then "hdd" else .DiskType end),
          rule: .ReplicaPlacement,
          dc: $dc,
          rack: $rack,
          node: $node
        }
    ]
    | group_by([.disk, .id, .collection])
    | map(select(any(.[]; .node == $target)))
    | map(
        . as $copies
        | ($copies | map(select(.node != $target))) as $survivors
        | {
            id: $copies[0].id,
            collection: $copies[0].collection,
            disk: $copies[0].disk,
            rule: $copies[0].rule,
            current_copies: ($copies | map(.node) | unique | length),
            copies_outside_target: ($survivors | map(.node) | unique | length),
            required_copies: (1 + ($copies[0].rule.node // 0) + ($copies[0].rule.rack // 0) + ($copies[0].rule.dc // 0)),
            target_is_only_copy: (($copies | map(.node) | unique | length) == 1)
          }
      ) as $volumes
    | {
        target_volume_count: ($volumes | length),
        already_below_required: [$volumes[] | select(.current_copies < .required_copies)],
        only_copy_on_target: [$volumes[] | select(.target_is_only_copy)],
        safe_to_temporarily_reduce_redundancy_count: ([$volumes[] | select(.current_copies >= .required_copies and (.target_is_only_copy | not))] | length)
      }
  '
```

Set `volume_service` to the corresponding Service (e.g. `seaweedfs-volume-hdd-2`).
Cross-check registrations and disk status. Neither endpoint tests disk integrity.

```bash
kubectl get pods -n seaweedfs -l app.kubernetes.io/component=volume -o wide
kubectl get --raw "/api/v1/namespaces/seaweedfs/services/http:${volume_service:?set volume Service}:8444/proxy/status" |
  jq '{Version, DiskStatuses, volume_count: (.Volumes | length)}'
```

**Stop** on a missing or mismatched inventory, including an unexplained zero count.
The master query counts distinct registered DataNodes. Discount unhealthy copies before
deciding. Each target volume must currently meet its `ReplicaPlacement` count **and**
have a healthy copy elsewhere. Wait for repairs of deficient volumes and recheck.

The drain may temporarily reduce redundancy below the desired count. Surplus copies
or a cluster-wide misplacement report alone need no cleanup. Do not create excess
copies or run a delete repair for a roll. Repeat the check after each server returns.

### Pause recurring SeaweedFS repair

**Before cordoning any node with a volume server**, pause the hourly
`replication-repair` AdminScript. While the server is away, a run treats every volume
on it as under-replicated and copies them to other nodes. It keeps working through that
list after the server returns. The copies are surplus and can fill a node's
[OVH bandwidth allowance](../lessons_learned/2026_07_05_nebula_overlay_packet_loss_investigation.md),
which drops unrelated traffic, including DNS.

1. Set `suspend=True` for `replication-repair` in
   [`cluster.py`](../../cdk8s/seaweedfs/cluster.py), regenerate and merge. Flux reverts a
   live patch. `_maintenance_script` is shared: keep `filer-log-purge` running.
2. Require `SUSPEND` true on the CronJob and no active repair Job. Suspending does not
   stop a running Job. Wait for it to finish, then repeat the per-volume check.

   ```bash
   kubectl -n seaweedfs get cronjob replication-repair
   kubectl -n seaweedfs get jobs | grep replication-repair
   ```

3. Keep it paused between nodes in the same maintenance window. Resume it in Git once
   every volume server is Ready and the per-volume check passes.

Do not rely on fitting a roll between runs. The first v1.14.9 roll took 25 minutes from
cordon to recovery and crossed the `:17` start.

## 2. Prepare only the target's Terraform machine configuration

**Use the DRBD installer.** [`drbd.tf`](../../terraform/main/drbd.tf) builds
`local.drbd_installer_image` from the DRBD schematic and `local.drbd_talos_version`.
[OVH](../../terraform/main/ovh-nodes.tf) applies that image after the base patch
containing `talos_installer_version_overrides`. [OptiPlex](../../terraform/main/home-nodes.tf)
uses the DRBD image directly. The version is shared. Changing it affects desired
configuration across the fleet. Review that scope before rolling individual nodes.
Never use the rescue/dd schematic or a generic image for an in-place roll.

Keep [`talos_version` and `talos_machine_secrets_version`](../../terraform/main/variables.tf)
fixed. The first controls config generation, including possible Nebula drift.
The second pins the durable secrets contract. Neither selects the running OS.

### Saved plan for one node

Work in `cluster/`. Set `scratch` to an absolute, private task directory.
Select the exact `target` for `node`.

- OVH worker or control plane — `target="talos_machine_configuration_apply.kimsufi[\"$node\"]"`
- OptiPlex — `target='talos_machine_configuration_apply.home_worker["optiplex"]'`

```bash
plan="${scratch:?set private task directory}/talos-${node:?set target node}.tfplan"
bb run @multitool//tools/tofu:tofu -- \
  -chdir="$PWD/terraform/main" plan -target="${target:?set node resource address}" -out="$plan" &&
bb run @multitool//tools/tofu:tofu -- \
  -chdir="$PWD/terraform/main" show -no-color "$plan"
```

### OS image review

- Require one in-place machine configuration update changing only `machine.install.image`
  to the expected image. Inspect the complete payload. Reject other drift, additions,
  deletion, replacement, OVH boot or server actions, schema or disk changes and other nodes.
  Never run a full bootstrap or broad apply.
- If stale, discard the plan and repeat review. If the desired image is already
  configured, verify it in state and check the running OS separately.
- With other drift, leave the plan unapplied. A version-only OS upgrade still requires
  explicit approval, a record of unapplied drift for separate review and all evacuation
  and recovery checks. Report configuration reconciliation separately.

After review, apply only the exact saved image-only plan. Never regenerate it between review and apply.

```bash
bb run @multitool//tools/tofu:tofu -- \
  -chdir="$PWD/terraform/main" apply "${plan:?set reviewed plan path}"
```

Before cordoning, confirm `image` against the reviewed schematic and target release
(`factory.talos.dev/metal-installer/<drbd-schematic-id>:<talos-version>`).

```bash
docker manifest inspect "${image:?set reviewed installer image}"
```

Terraform state does not establish registry availability. The schematic resource
doesn't refresh the remote schematic on read. If lookup fails, verify or restore
the existing schematic and retry. A persistent 404 after registration blocks
downtime. Escalate to [Image Factory](https://github.com/siderolabs/image-factory/blob/main/docs/api.md).
Repeated applies do not build the image.

## 3. Evacuate the target without force

### CNPG primary on the target

Before cordoning, switch primaries one cluster at a time. Check
`kubectl cnpg -n "$ns" status "$db"`. Select a healthy off-node replica.
Stop if none qualify. A zero primary disruption budget may require a switchover.

```bash
kubectl cnpg -n "${ns:?set namespace}" promote "${db:?set cluster}" "${replica:?set ready off-node instance}"
```

Recheck `cnpg status`. Require the selected off-node primary, a healthy former
primary now serving as replica, and all instances healthy. Verify both PDB selectors
and allowed disruptions. The replica budget must allow eviction. Wait for CNPG
reconciliation if blocked. Never delete the primary Pod or its PVC to change roles.
An evicted local replica may stay Pending until its node returns.

### Explicitly approved single-instance CNPG

**Disposable test clusters with approved downtime, and the standing approvals below.**
Stop for operator review on other singletons. Preserve the existing PVC.

- **Standing approval:** `session-backup/session-archive-db-hdd` may be down temporarily
  during any node roll. It is a disposable view derived from Restic, with no replica or
  database backup.

**Deviation:** pause Flux at both levels first. The root `flux-system/flux-system` applies the owning
Kustomization, which applies the Cluster. With only the owner paused, the root can undo that within
10 minutes. Flux then removes the maintenance setting and CNPG recreates the PDB. The owner is
`ai-session-archive` for `session-archive-db-hdd` and `home-assistant` for `home-assistant-db`.

```bash
flux suspend kustomization flux-system -n flux-system &&
flux suspend kustomization "${owner:?set owning Kustomization}" -n ducktape-flux
```

Pausing the root holds back new and changed Kustomizations cluster-wide. The others keep
reconciling. Keep the pause short. Use `flux suspend`, not `kubectl patch`: Flux drops fields set by
`kubectl`. Pausing both levels has not been tried yet, so check both pauses and the maintenance
setting immediately before the drain. After the node returns, run `maintenance unset`, then resume
the owner and the root.

```bash
kubectl cnpg -n "${ns:?set namespace}" maintenance set "${db:?set approved singleton}" --reusePVC -y
```

**Gotcha:** plugin v1.30.2 prompts `Do you want to proceed? [y/n]` despite `-y`. A script
hangs there with nothing changed. Pipe the answer: `echo y | kubectl cnpg …`. Expect the
same from `maintenance unset`.

Require `spec.nodeMaintenanceWindow.inProgress: true`, `reusePVC: true` and
operator removal of the blocking PDB.

### Replicated Piraeus volumes

`piraeus-hdd-2` and `piraeus-ssd-2-autodiskful` start a full local copy once a Pod has
used its volume for a minute on a node without one. On HDD volumes this can saturate the
source node's network for a long time. Before draining, list the target's Pods that use
these classes and where each volume's copies are.

For large HDD volumes, raise the wait on the live `piraeus-hdd-2` resource group to 60
minutes, only for the roll. Find the group with `linstor resource-group list-properties`.
Move the Pods back to a node with a copy within that hour. Restore the normal value after
the last node.

```bash
linstor resource-group set-property "${group:?set HDD resource group}" DrbdOptions/auto-diskful 60
```

If a new copy ends up `StandAlone` with `Unrelated data` in the kernel log, the HA
controller can keep evicting the volume from a healthy node. With operator approval, and
only after confirming two other `UpToDate` copies connected to each other, delete the
incomplete copy with `linstor resource delete`. See the
[v1.14.9 roll notes](../../debug/talos_1_14_9_roll/README.md).

### GitLab web service and registry

`gitlab-webservice-default` and `gitlab-registry` each run one replica (`minReplicas` and
`maxReplicas` are 1 in [`gitlab/app.py`](../../cdk8s/gitlab/app.py)). The web service issues the
registry's pull tokens. While either is down, new pulls from `registry-gitlab.allegedly.works` fail,
including for Pods the same drain just displaced. The web service took 7–8 minutes to become ready.

Check whether either Pod is on the target. If so, warn the operator before draining: Pods whose
image is not already on their new node stay in `ImagePullBackOff` until GitLab is ready, then
recover without intervention.

```bash
kubectl -n gitlab get pods -l 'app in (webservice,registry)' -o wide
```

### Drain

```bash
kubectl cordon "${node:?set target node}" &&
kubectl drain "$node" --ignore-daemonsets --delete-emptydir-data --timeout=15m
```

Never add `--force`, `--disable-eviction` or `--delete-local-data`. Resolve blocked
Pods and PDBs with the owning operator. Stop on any unexplained remaining workload.

## 4. Upgrade exactly one Talos node

Verify the drained node's Nebula IP. Use it for both endpoint and target.
`--drain=false` assumes the explicit drain succeeded.

```bash
talosctl --endpoints "${ip:?set target Nebula IP}" --nodes "$ip" \
  upgrade --image "${image:?set reviewed installer image}" --drain=false --wait
```

Never pass `--force`. If reboot interrupts the stream, inspect the node's Talos
version, boot and machined health and Kubernetes state before considering a retry.

**Gotchas:**

- HDD workers can take about 5 minutes to start containerd after a reboot
  ([containerd#14887](https://github.com/containerd/containerd/issues/14887)).
- If containerd restarts during boot, the kubelet can stay `Failed` while `upgrade --wait`
  keeps waiting. Check `talosctl services`. Once `cri` is healthy, run
  `talosctl service kubelet start`.

## 5. Verify and return the node to service

### Before uncordoning

- Node Ready with original name, InternalIP, podCIDR, role, labels and taints.
  Cilium and required DaemonSets Ready. No lost or recreated PVC/PV.
- Direct `talosctl version` reports the target, Talos services healthy. On a control
  plane check `talosctl etcd members` and `talosctl etcd status` for all three healthy
  members and quorum.

### After uncordoning

Run `kubectl uncordon "$node"` only after the checks above.

- Wait for local Pods to return on their original claims. Verify CNPG primaries,
  healthy replica counts and catch-up. Only once an approved singleton is Running
  and Ready on its preserved PVC, confirm `cnpg status`, run
  `kubectl cnpg -n "$ns" maintenance unset "$db" -y` for that cluster and verify recovery.
- Require SeaweedFS volume servers Ready. Repeat the [per-volume check](#seaweedfs-volume-servers)
  and require a clean replication dry run under the same per-volume criteria.
- Compare Flux, workloads, alerts and warnings with baseline.
- After the last node, resume [`replication-repair`](#pause-recurring-seaweedfs-repair).

Stop on identity drift, rollback, unhealthy etcd, missing storage or incomplete recovery.
Preserve evidence and diagnose before another node. Never attempt a broad apply to recover.

## 6. Fleet completion

Verify all active Talos nodes Ready on target, three healthy etcd members, healthy CNPG
and SeaweedFS replication, all local workloads restored and no new unexplained failures.
Record each node's reviewed and applied plans, OS result, health checks and approved exceptions.
