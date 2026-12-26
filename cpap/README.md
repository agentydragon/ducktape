# CPAP sync

Nightly AirSense 11 archive in private GitLab `datasets/cpap-data`.
[Analysis and read access](skill/SKILL.md) · [Direct Bluetooth on wyrm2](bluetooth.md)

## Gateway and scheduled sync

[Cluster resources](../cluster/cdk8s/cpap_sync.py) on `optiplex` pair the
CronJob with a KubeVirt gateway. Only the VM needs the MT7921U USB adapter
and card WiFi. Job egress covers DNS, the internal `cpap-card` HTTP bridge
and GitLab via the cluster gateway. Cilium checks the translated bridge port.

Check Loki for gateway state transitions.

```logql
{namespace="cpap-sync", container="guest-console-log"} |= "cpap-gateway-health"
```

[Health timer](gateway/health.py) runs every minute. Only `connected` serves
the bridge. Otherwise the sync sees connection refused.

- `card-visible` retries association. `card-away` sees other networks only,
  expected during travel.
- `no-wifi-device` or `radio-deaf` (empty scan) alternates `mt7921u` reload
  and USB reauthorization every five failed checks.
- `card-reset` requires the known BSSID advertising factory SSID `ez Share`.
  [Recovery](gateway/restore.py) checks HTTP identity, restores configured
  SSID and WiFi/admin passwords, preserves channel and reconnects. Retry every
  five checks. MAC matching prevents accidental selection but permits spoofing.

The card reset unexpectedly on 2026-10-28. Cause unresolved. Manual Q7 lists
deletion of root `ezshare.cfg` as a reset mechanism. Zero bytes and timestamp
1231858834 are normal for this file on this card.

## Credentials

- The guest reads the [cluster Secret](../cluster/k8s/cpap-sync/cpap-ezshare.sops.yaml)
  at boot into an in-memory NetworkManager profile. Restart the VM after
  rotation. The [wyrm2 profile](../nix/nixos/hosts/wyrm2/default.nix) uses
  a [separate SOPS file](../secrets/shared/cpap-ezshare.yaml).
- [GitLab project and token rotation](../tf/gitops/gitlab/main.tf) supply
  `cpap-data-gitlab-writer` for the CronJob and `cpap-data-gitlab-reader`
  for analysis in `cpap-sync`. The latter also reaches `claude-sandbox`.

## Manual sync or reseed

On a laptop with archive write access and routes to both endpoints, join
`Rai CPAP ez Share` for direct access (default `http://192.168.4.1`) or pass
`--base-url` for a bridge. Set `GIT_USERNAME`, `GIT_PASSWORD` and `GIT_REPO_URL`
from the writer's `username`, `password` and `repo_url` via authorized access.

```sh
bb run //cpap:sync_bin -- --git-url "$GIT_REPO_URL"
```

The same command seeds an empty archive (allow 17+ minutes over card WiFi).

## Transfer and retry

- [Card client](card.py) walks `GETFILELIST` on firmware `LZ1801EDPG:1.0.0`
  via `/client?command=…` and `/download?file=` with 8.3 names.
  `STR.EDF` holds daily summaries, `DATALOG/<date>/*.edf` ~2.5 MB/night.
- [Git store](gitstore.py) partially clones HEAD and loads the tree into
  the index. Lazy blob fetch avoids retransferring ~1 GB/year of history.
- [Sync](sync.py) compares card size and `create_time` with `sync_meta.json`.
  Recording actual stored bytes catches short downloads on the next run.
  Only changes trigger commit and push. [Image](BUILD.bazel) `//cpap:image`
  follows [push-images](../.github/workflows/push-images.yml) into GitLab.
- If full walks become costly, verify whether directory `FileEntry.create_time`
  tracks later writes before skipping old DATALOG directories.
