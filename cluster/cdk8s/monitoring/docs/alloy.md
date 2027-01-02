# Alloy log and metrics collection

Every node runs one node-local Alloy DaemonSet, chosen by NFD's
`feature.node.kubernetes.io/system-os_release.ID` label (`node_scheduling.{TALOS,NIXOS}_NODE_SELECTOR`).
Both collect pod stdout/stderr, kubelet/cAdvisor metrics and the ServiceMonitor/PodMonitor
targets backed by pods on their node ([`node.alloy`](../node.alloy), [`pod-logs.alloy`](../pod-logs.alloy)).
Both run in `hostNetwork`.

| DaemonSet     | Also collects                                                                                                                                                                                                |
| ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `alloy-talos` | Talos service and kernel logs ([`talos.alloy`](../talos.alloy)); containerd's cgroup (`talos-runtime`); containerd's garbage collection on OVH hard-disk workers ([`containerd.alloy`](../containerd.alloy)) |
| `alloy-nixos` | the systemd journal ([`journal.alloy`](../journal.alloy))                                                                                                                                                    |

The node-local DaemonSets are written in `alloy.py`; the central Alloy (cluster-wide scrapes,
Kubernetes events, OTLP) and the syslog Alloy (home switch and gateway) are Helm releases of the
pinned chart (`_CHART`). All run one image (`_IMAGE_DIGEST`); keep the `alloy_config` pin in
`devinfra/bazel/oci.MODULE.bazel` on the same digest so `test_alloy_config` and
`test_talos_logs` exercise the deployed image.

New nodes need no collector opt-in. Offline nodes start Alloy when they return;
their logs can only be recovered while the source files/journal still retain them.
`alloy-nixos` tolerates the roaming laptops' taint but not `out-of-service`, so an offline
laptop leaves its desired count (`cluster/controllers/roaming_node_controller/README.md`).

## The host network

Talos streams its logs to host loopback, and the host network reaches the node's host-network
exporters (Cilium, node-exporter) without host-firewall exceptions, so both collectors run in
`hostNetwork`. Workload NetworkPolicies need no scrape rule for them.
**Gotchas:**

- Cilium admits traffic from the local host to the node's own pods despite their
  NetworkPolicies (`allow-localhost` default; checked 2026-12-17 against NetworkPolicy and
  CiliumNetworkPolicy targets on OVH workers, control-plane nodes and `optiplex`, and
  2026-12-18 from wyrm2's host). Pods on other nodes stay blocked; `node.alloy` scrapes only
  its own node. Setting `allow-localhost` to `policy` would silently stop every node-local scrape.
- Talos's host firewall (`host-ingress-canary`) admits `world`, so nothing may listen on
  `0.0.0.0`. Alloy's HTTP server binds the node's Nebula address (`$(HOST_IP)`), the
  receiver and the `talos-runtime` exporter bind `127.0.0.1`. There is no config-reloader
  sidecar; Reloader rolls the DaemonSets on config changes.
- Loki admits `host`/`remote-node` for these pushes; Mimir has no NetworkPolicy.

## Talos host logs

[`talos.alloy`](../talos.alloy) uses `otelcol.receiver.tcplog` (needs `--stability.level=experimental`,
still experimental in Alloy 1.23): Talos sends newline-delimited JSON, not syslog, and
`loki.source.syslog` closes idle connections after 120 s (`0` selects that default instead of
disabling it; Alloy 1.21.1 and 1.22.0), while Talos 1.12.3 and 1.14.0 notice a closed connection
only after a failed write, so the next event is lost. Each raw line reaches Loki as
`{job="talos-node", node}` at receipt time; no JSON field becomes a label, so filter with `| json`,
and Talos's own time stays in `talos-time`. Kernel messages arrive the same way, as
`talos-service="kernel"`: on 2026-12-18 one hour of `talosctl dmesg` on ovh-ns103656 and Loki
both held 336 lines, so Talos's `KmsgLogConfig` would only duplicate them. The maximum line size is the `tcplog` default of 1 MiB.

Delivery is best effort. Talos resends what it buffered once the receiver is back: an 8 s
receiver restart on 2026-12-17 lost no audit record. Its buffer holds about 5000 lines per
service (about 10 s of `auditd` on a busy node), so a longer outage loses lines. The Loki
writer's queue is in memory (indefinite retries, including HTTP 429; no WAL or volume).

## containerd garbage collection

containerd logs its garbage collection only at trace level, so Loki never shows it. Its metrics do:
`containerd_gc_gc_seconds_{sum,count,bucket}` times each collection, and
`containerd_gc_collections_total` counts them by `status`. Creating a pod waits for a running
collection. The largest finite bucket is 10 s, so read long collections from the sum:
`increase(containerd_gc_gc_seconds_sum{job="containerd"}[5m])`. A collection is counted only when it
finishes, so a stall shows up at its end.

## Kubernetes audit logs

On Talos control planes, [`kube-audit.alloy`](../kube-audit.alloy) tails
`/var/log/audit/kube/kube-apiserver.log`. UID 65534 owns the directory (0700) and file
(0600). The Talos Alloy container has `DAC_READ_SEARCH` so it can read them after dropping
all other capabilities. This applies to every file visible to that container on every Talos
node. The audit directory is mounted read-only. A new reader starts at EOF.

After a rollout, query Loki for
`sum by (node) (count_over_time({job="kube-apiserver-audit"}[5m]))`.
Expect recent events from each control plane. If one is missing, check
`loki_source_file_files_active_total{component_id="loki.source.file.kube_audit"}` on its
Alloy pod. An unreadable directory can leave this at zero while the pod stays Ready.
Workers have no audit file.

## State and verification

Preserve `/var/lib/alloy-node`: both OS collectors keep their predecessor's path. It holds
the pod-log positions, journal cursor and metrics remote-write WAL. Keep component names
`loki.source.file.pods`, `loki.source.journal.journal` and `prometheus.remote_write.mimir`
stable so restarts reuse that state. Two collectors must never share it: `alloy-talos` and
`alloy-nixos` select disjoint OSes.

After a rollout, check one Ready `alloy-talos` per online Talos node and one Ready
`alloy-nixos` per online NixOS node. Query recent Loki logs by `node_name` for pod
stdout/stderr, by `job="systemd-journal", node` for journals and by `job="talos-node", node`
for Talos, where `| json` shows the service fields. Verify static-pod logs too. Check fresh
kubelet/cAdvisor samples in Mimir, remote-write failures and queue lag, collector memory, and
etcd disk latency. Repeat delivery checks after a collector restart, an offline node's return
or, for Talos, a quiet interval. Readiness alone does not prove delivery.

Keep the collectors' page-cache memory headroom: the
[etcd I/O incident](../../../docs/lessons_learned/2026_06_19_etcd_hdd_io_contention.md)
documents why low tailer limits can starve etcd.

## ServiceMonitor file access

The central Alloy rejects ServiceMonitors that reference local files, including
`bearerTokenFile` and TLS `*File` fields. The VolSync source post-renders a
Secret-backed `authorization.credentials` reference; verify the final monitor
contains no file references and that Alloy scrapes it. If the chart still emits
`bearerTokenFile`, remove it with a post-render patch or an upstream values
setting. `allow_arbitrary_file_access` is another option, with a broader read
scope inside the Alloy container.

The controller-manager and scheduler endpoints remain loopback-only on Talos.
Their ServiceMonitors and scrape-health alerts are disabled until
[issue #8567](https://github.com/agentydragon/ducktape/issues/8567) selects a
valid topology. Enabling local file access alone cannot restore those scrapes.

The file-access setting would let Alloy read referenced paths from its own
container. As checked 2026-12-19, only `monitoring-operator`,
`kubevirt-operator`, and `seaweedfs-operator-manager-role` can write
ServiceMonitors; central Alloy mounts its ConfigMap and service-account token,
not application Secrets. Re-evaluate the access boundary if those RBAC grants
or mounts change. The controller-manager and scheduler monitors need their own
endpoint solution even while file access stays disabled.
