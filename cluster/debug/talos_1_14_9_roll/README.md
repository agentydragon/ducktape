# Talos v1.14.9 roll

Working notes for the v1.14.0 → v1.14.9 roll, started 2026-12-28. Procedure:
[upgrade runbook](../../docs/runbooks/talos_cluster_upgrades.md). Goal: patch upgrade, and Nebula
1.12.0 with its larger `nebula1` queue ([#25665](https://github.com/agentydragon/ducktape/issues/25665)).
Times are UTC.

## Status

| Node            | State | Notes                                                                                |
| --------------- | ----- | ------------------------------------------------------------------------------------ |
| `ovh-ns103656`  | done  | Cordoned 16:06, upgraded 16:18–16:25, uncordoned 16:26                               |
| `ovh-ns103711`  | done  | Cordoned 17:21, upgraded 17:22–17:32, uncordoned 17:34, backup service back by 17:56 |
| `ovh-ns1001419` | done  | Cordoned 18:08, upgraded 18:13–18:15, uncordoned 18:17, recovered by 18:19           |
| `ovh-ns104963`  | done  | Cordoned 19:14, upgraded 19:15–19:17, uncordoned 19:19, recovered by 19:20           |
| `ovh-ns104952`  | done  | Cordoned 19:36, upgraded 19:41–19:43, uncordoned 19:45, recovered by 19:47           |
| `ovh-ns102453`  | done  | Cordoned 18:45, upgraded 18:47–18:54, uncordoned 18:57                               |
| `optiplex`      | done  | Cordoned 18:27, upgraded 18:28–18:29, uncordoned 18:31, recovered by 18:33           |

## Follow-up

- [x] Limit automatic DRBD copies during the roll. Needed before `ovh-ns102453`: `oci-cache/zot-cache`
      (100 GiB) and `llm-archive/langfuse-archive` (400 GiB) both have a copy there. Set to 60 minutes
      at 18:02 on 2026-12-28, on the live `piraeus-hdd-2` resource group
      `sc-b7d4d3d9-5345-5ff1-86ff-e8f17b32f612`. During the `ovh-ns102453` drain, `zot-cache` moved to a node that already had a copy, so the wait itself was not tested.
- [x] Set that group to 10 minutes after the last node (done 19:48). The operator wants 60 only during rolls and
      5–10 minutes otherwise. It was 1 before.
- [x] Set the same 10 minutes for `piraeus-hdd-2` in `cluster/cdk8s/piraeus.py`:
      [#28760](https://github.com/agentydragon/ducktape/pull/28760). StorageClass parameters are immutable,
      so the live StorageClass was deleted and Flux recreated it at 22:18 on 2026-12-28.
- [x] Repair the volumes marked out of sync between `ovh-ns104952` and `ovh-ns104963` although
      `UpToDate`: `grocy-{sf,vallejo}/grocy-config-piraeus-backup` and `haku-sandbox/wal-haku-ui-1`
      (1.1–1.8 GB each). Establish which copy is good first.
- [x] Run two replicas of GitLab's web service and registry, on separate nodes and allowed on control planes:
      [#28781](https://github.com/agentydragon/ducktape/pull/28781).
- [x] Resume SeaweedFS `replication-repair`: [#28744](https://github.com/agentydragon/ducktape/pull/28744).
- [x] Review the surplus SeaweedFS copies. 35 volumes had a third copy, and several copies were missing files. All
      1,577 volumes had exactly two copies by 00:59 on 2026-12-29. `volume.fix.replication` with `-doCheck` trimmed 25. It refused 10: four were deleted directly after `volume.fsck -findMissingChunksInFiler -v` showed both
      kept copies had every file in use, and six were first rebuilt from their one complete copy.

## Findings

### SeaweedFS repair copied a whole node (`ovh-ns103656`)

The hourly repair started at 16:17 while the node was down and listed all 830 of its volumes. It was
aborted after 26. `ovh-ns102453` sent up to about 490 Mbit/s against a 500 Mbit/s allowance and lost
UDP and DNS probes. The job was suspended for the rest of the roll
and resumed afterwards. The 20:17 and 21:17 runs completed.

### DRBD auto-diskful copied a 100 GiB volume (`ovh-ns103711`)

`piraeus-hdd-2` set `DrbdOptions/auto-diskful: "1"` at the time (now `"10"`). The drain moved `session-backup` to
`ovh-ns103656`, which had no local copy. A full resync from `ovh-ns102453` started at 17:22:49 and used
about 500 Mbit/s until 17:53.

When `ovh-ns103711` returned, it and the new copy refused to connect (`Unrelated data, aborting!`,
`StandAlone`). The HA controller on `ovh-ns103656` then treated the resource on `ovh-ns103711` as failed
and evicted it about once a minute, so the Pod could not mount its volume.

Deleting the incomplete copy fixed it:
`linstor resource delete ovh-ns103656 pvc-3aadb5a6-4d11-4bf6-9459-b830cd6473a8`. LINSTOR kept the node as
a diskless tiebreaker. The command exited 10 because one `drbdadm adjust` ran too early (`Can not drop
the bitmap when both sides have a disk`). All links were connected seconds later. Evictions stopped, the
Pod started, and probe loss from `ovh-ns102453` fell to zero.

### Slow containerd start on HDD workers

containerd took 3m11s on `ovh-ns103656` and about 5 minutes on `ovh-ns103711` to become healthy. On
`ovh-ns103656`, 180 seconds passed after `waiting for response from boltdb open`. bbolt walks every
reachable page of `meta.db` (117 MB there) with readahead disabled. Upstream:
[containerd#14887](https://github.com/containerd/containerd/issues/14887). `ovh-ns102453` has a 168 MB
file on HDD. The OVH control planes use NVMe.

### containerd crash left the kubelet stopped (`ovh-ns103711`)

At 17:29:36 containerd exited with status 2 and restarted. The kubelet was being created and went to
`Failed` without retrying. `talosctl service kubelet start` recovered it at 17:32. The surviving trace
shows thousands of goroutines in the CRI startup image check. The panic message had already rotated out
of the log, so the cause is unknown.

### CNPG maintenance mode was reverted

Maintenance mode for `session-archive-db-hdd` was set at 17:20:55. At 17:21:37 Flux applied the Cluster
and the PDB was recreated in the same second. The drain still succeeded.

### Flux undid a `kubectl` pause (`optiplex`)

`home-assistant-db` has one instance on node-local storage, so it went down with the node, with operator
approval. Flux's `home-assistant` Kustomization was paused with `kubectl patch` at 18:26. Its parent
`flux-system/flux-system` applied it again at 18:30:44, which removed the pause. The maintenance setting went too, and
the PDB was back at 18:30:45. The drain had finished at 18:27:40, so it was not blocked. A slower drain would
have been. The same mechanism explains the setting disappearing on `session-archive-db-hdd`.

### Mismatched copies on `ovh-ns104952` and `ovh-ns104963`

`drbd_peerdevice_outofsync_bytes` was non-zero for three volumes while LINSTOR reported both copies `UpToDate`.
Cause not known. Rebooting either node could overwrite its copy from the other one, whichever is good.

| Volume                                      | Out of sync | Since             |
| ------------------------------------------- | ----------- | ----------------- |
| `haku-sandbox/wal-haku-ui-1`                | 1.08 GB     | Dec 19            |
| `grocy-sf/grocy-config-piraeus-backup`      | 1.78 GB     | Dec 20            |
| `grocy-vallejo/grocy-config-piraeus-backup` | 1.78 GB     | Dec 14 or earlier |

`wal-haku-ui-1` was empty and was replaced at 18:34 with operator approval. The new volume has 0 bytes out of
sync. Its reclaim policy is `Retain`, so the old volume `pvc-1dee3003-bbad-43e7-b10e-2e82142e2df6` still exists,
unused, and still reports the mismatch. The two Grocy volumes are VolSync destinations refreshed every six
hours. Both were replaced from 18:40 to 18:42 with operator
approval, and a full sync from the live data succeeded for each. The new volumes have 0 bytes out of sync. The old
ones, `pvc-b09b8d2b-7ca2-4844-ab89-de3b2a389e28` and `pvc-c140e84e-c194-499d-b95d-68a57122eca3`, are kept unused.

### First control plane (`ovh-ns1001419`)

The upgrade took 86 seconds on NVMe. `cdviz/db`, `nix-cache/attic-db` and `study-casino/study-casino-db`
primaries moved to `ovh-ns104963`, and etcd leadership to `ovh-ns104952`. They were not moved back.

After the roll, `ovh-ns1001419` held 15 primaries. Eight were moved one at a time at 21:12–21:16, which left 7 on
`ovh-ns1001419`, 7 on `ovh-ns104963` and 5 on `ovh-ns104952`.

A BuildBuddy KVM worker accepted a CI job just as the drain began, so its drain took about 5 minutes. Its
shutdown grace is about 24 hours. Check for running work before draining, and let it finish.

A KubeVirt label contains the measured TSC frequency, so its name changed (`tsc-frequency-3407999000` →
`-3408001000`). A strict label comparison fails on it.

### GitLab and image pulls

Draining the node with the only GitLab webservice Pod made new pulls from
`registry-gitlab.allegedly.works` fail until it was ready elsewhere, about 8 minutes on the first roll.

It happened again on `ovh-ns102453`. The Pod was replaced at 18:45:38 and ready at 18:53:04. At least eight Pods hit
`ImagePullBackOff`, including Agentplane `threads` and `mcp-edge`, Haku Console, LiteLLM and Study Casino. None were
still failing to pull at 18:57.

### Drain cut short by local DNS (`ovh-ns104952`)

DNS lookups on the operator's machine failed intermittently from about 19:37, so `kubectl drain` exited with one
Kyverno Pod left. The API and etcd were healthy when checked. A second drain finished. Scripts must treat a failed
`kubectl` call as unknown, not as an empty node.

### Metrics catch-up saturates the distributor's node

After each reboot of a node with a Mimir ingester (`ovh-ns104963`, `ovh-ns104952`), agents sent their buffered samples
at once. The distributor on `ovh-ns103711` sent up to 362 Mbit/s and the node reached its 500 Mbit/s allowance. It
lost probes on both the Nebula and public paths. `nebula1` dropped nothing.

### Network results so far

`nebula1` transmit drops, against the 7 days before the roll:

| Node            | Before, per million packets | Packets since return | Expected at old rate | Seen |
| --------------- | --------------------------- | -------------------- | -------------------- | ---- |
| `ovh-ns103656`  | 166                         | 87.3 M               | 14,500               | 0    |
| `ovh-ns103711`  | 107                         | 46.5 M               | 5,000                | 0    |
| `ovh-ns1001419` | 117                         | 24.2 M               | 2,800                | 0    |
| `ovh-ns102453`  | 76                          | 12.6 M               | 950                  | 0    |
| `ovh-ns104952`  | 469                         | too few yet          | -                    | 0    |

`ovh-ns104963` and `optiplex` dropped too little before to compare. Measured at 19:48. Compare again after a full day,
at the same hours, for these drops, `ovh_path_probe_lost` on both paths and DNS failures. Loss on both paths while
egress is near a node's allowance is the provider limit, which this upgrade does not change.
