"""Configuration installed into the running K3s server. Changes invalidate retained servers."""

import os
import subprocess
from pathlib import Path

from agentplane.egress.kubernetes_audience import KUBERNETES_AUDIENCE
from agentplane.system_tests.k3s import iptables_rule

POD_CIDR = "10.42.0.0/16"
CONTAINERD_DEBUG_SOCKET = "/run/k3s/containerd/debug.sock"
API_AUDIENCES = f"https://kubernetes.default.svc.cluster.local,k3s,{KUBERNETES_AUDIENCE}"


def launch(
    *, binary: Path, work: Path, data_dir: Path, kubeconfig: Path, node_ip: str, log_path: Path, detached: bool
) -> subprocess.Popen[bytes]:
    # K3s's v3 template imports this directory. The root-owned Unix socket stays inside
    # this isolated test action and exposes Go's standard CPU/runtime profilers.
    diagnostics = data_dir / "agent/etc/containerd/config-v3.toml.d/diagnostics.toml"
    diagnostics.parent.mkdir(parents=True, exist_ok=True)
    diagnostics.write_text(f'[debug]\n  address = "{CONTAINERD_DEBUG_SOCKET}"\n')
    env = None
    if detached:
        # Containerd and its shims survive this Bazel action. Their exec
        # helpers need a directory that remains available to later actions.
        runtime_tmp = work / "tmp"
        runtime_tmp.mkdir(mode=0o700, exist_ok=True)
        env = os.environ | {"TMPDIR": str(runtime_tmp), "XDG_RUNTIME_DIR": str(runtime_tmp)}
    with log_path.open("wb") as log:
        return subprocess.Popen(
            [
                str(binary),
                "server",
                "--data-dir",
                str(data_dir),
                "--write-kubeconfig",
                str(kubeconfig),
                "--write-kubeconfig-mode",
                "644",
                "--node-name",
                "env",
                "--disable",
                "traefik,metrics-server,servicelb",
                "--flannel-backend=host-gw",
                "--disable-network-policy",
                "--node-ip",
                node_ip,
                # The runner Pod mounts the runner disk image as an image volume (beta, off by default in 1.34).
                "--kube-apiserver-arg",
                "feature-gates=ImageVolume=true",
                # K3s defaults to its issuer and the `k3s` audience. Production also accepts the
                # projected Kubernetes workload audience; include it here so this fixture exercises
                # the same token the egress proxy substitutes for an Environment.
                "--kube-apiserver-arg",
                f"api-audiences={API_AUDIENCES}",
                # K3s exits when its SQLite datastore takes over 5 s to compact (kine `MustCommit`), which happens
                # while a resumed VM is busy. The apiserver is what asks for compaction. A server here lives for
                # a day or two, so its history stays small without it.
                "--kube-apiserver-arg",
                "etcd-compaction-interval=0",
                "--kubelet-arg",
                "feature-gates=ImageVolume=true",
                # Kubelet refreshes mounted Secret volumes on its sync loop (1 min default). Renewal scenarios
                # wait for the new certificate to appear in the running Pod; a short period keeps that wait
                # on the real projection path without idling for most of a minute.
                "--kubelet-arg",
                "sync-frequency=5s",
            ],
            env=env,
            stdout=log,
            stderr=subprocess.STDOUT,
            start_new_session=detached,
        )


def ensure_pod_egress(data_dir: Path) -> None:
    # host-gw routes Pod traffic but does not translate it: without this, Pods cannot reach the internet.
    # A recycled runner already has the rule.
    iptables = data_dir / "data/current/bin/aux/iptables"  # the copy k3s ships; the host has none
    masquerade = ("POSTROUTING", "-s", POD_CIDR, "!", "-d", POD_CIDR, "-j", "MASQUERADE")
    iptables_rule.ensure_rule(iptables, table="nat", chain=masquerade[0], rule=masquerade[1:])
