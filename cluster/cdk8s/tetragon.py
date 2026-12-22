"""Tetragon (https://tetragon.io), the eBPF agent that records every process exec and exit on each
node, host processes included. The agent writes JSON events to a memory-backed emptyDir, and the chart's
`hubble-export-stdout` sidecar prints them, so the node-local Alloy's pod-log collection ships them
to Loki with no extra scrape or hostPath wiring.

Scope: every in-service node (control plane and roaming nodes included), exec and exit events only,
no `TracingPolicy`, no metrics scrape. Alloy removes node_labels before sending events to Loki."""

from __future__ import annotations

from cdk8s import App, Chart
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecPostRenderers,
    HelmReleaseSpecPostRenderersKustomize,
    HelmReleaseSpecPostRenderersKustomizePatches,
)

from cluster.cdk8s import namespaces
from cluster.cdk8s.helm import RETRY_FAILED_INSTALL, helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import PRIVILEGED_POD_SECURITY, Vpa

NAME = "tetragon"
NAMESPACE = "tetragon"
OUTPUT_DIR = f"{GENERATED_ROOT}/tetragon"


# Chart 1.8.0 hardcodes a hostPath for the agent and stdout sidecar. Patch the shared
# volume by name. Allow for the current 10 MiB file, five backups and rotation overlap.
_EXPORT_LOGS_PATCH = """\
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: tetragon
  namespace: tetragon
spec:
  template:
    spec:
      volumes:
        - name: export-logs
          hostPath: null
          emptyDir:
            medium: Memory
            sizeLimit: 80Mi
"""


def _values() -> dict[str, object]:
    return {
        # Every NoSchedule taint (control plane, roaming laptops), but not every NoExecute taint:
        # the chart's default `- operator: Exists` also tolerates the out-of-service taint on an
        # offline laptop. The DaemonSet controller adds the not-ready and unreachable NoExecute
        # tolerations itself. Same rule as Cilium's (cluster/terraform/main/cilium-values.yaml).
        "tolerations": [{"operator": "Exists", "effect": "NoSchedule"}],
        "extraVolumes": [{"name": "host-cgroup2", "hostPath": {"path": "/sys/fs/cgroup", "type": "Directory"}}],
        "tetragon": {
            # On start the agent mounts cgroup2 at /run/tetragon/cgroup2 with no options. Being
            # privileged in the host's cgroup namespace, that resets the whole node's hierarchy
            # and clears `nsdelegate` and `memory_recursiveprot` (set by systemd at boot).
            # Mounting the host's cgroup2 at that path makes the agent find one and mount
            # nothing. Reported against 1.7.1: https://github.com/cilium/tetragon/issues/6034
            # CLEANUP(added 2026-12-18): drop `extraVolumes` and this mount once the pinned chart
            # version contains a fix for that issue (open on 2026-12-18; a draft PR exists).
            "extraVolumeMounts": [{"name": "host-cgroup2", "mountPath": "/run/tetragon/cgroup2", "readOnly": True}],
            # Exec and exit only: with no TracingPolicy installed nothing else is emitted, and
            # naming the set keeps a later policy's events out of Loki until someone opts in.
            "exportAllowList": '{"event_set":["PROCESS_EXEC","PROCESS_EXIT"]}',
            # The chart's default deny list drops host processes (namespace "") and kube-system,
            # which is the whole point here: "which programs does this machine run" is the host
            # namespace. Only Kubernetes probe execs are noise.
            "exportDenyList": '{"health_check":true}',
            # Command lines can carry tokens and passwords; a program inventory needs only the
            # binary. Dropping `arguments` also cuts event size.
            # Field filters cannot remove top-level node_labels. Alloy strips them in
            # monitoring/pod-logs.alloy after the sidecar reads the raw events.
            # Once https://github.com/cilium/tetragon/pull/6232 ships, exclude node_labels here.
            "fieldFilters": '{"fields":"process.arguments,parent.arguments","action":"EXCLUDE"}',
            # The writer pays for tmpfs pages. The 3-day peak before tmpfs was 505 MiB.
            "resources": {"requests": {"cpu": "50m", "memory": "448Mi"}, "limits": {"memory": "640Mi"}},
        },
        "export": {
            "mode": "stdout",
            "resources": {"requests": {"cpu": "10m", "memory": "32Mi"}, "limits": {"memory": "128Mi"}},
        },
        "tetragonOperator": {
            "resources": {"requests": {"cpu": "10m", "memory": "64Mi"}, "limits": {"memory": "128Mi"}}
        },
    }


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    # The agent runs privileged with hostPID, loads eBPF programs and mounts the host's cgroup2.
    # RECOMMEND only records VPA recommendations; it never resizes the agent.
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND, labels=PRIVILEGED_POD_SECURITY)
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=https_helm_repository(chart, "cilium", "flux-system", url="https://helm.cilium.io"),
        chart=NAME,
        version="1.8.0",
        interval="30m",
        install=RETRY_FAILED_INSTALL,
        post_renderers=[
            HelmReleaseSpecPostRenderers(
                kustomize=HelmReleaseSpecPostRenderersKustomize(
                    patches=[HelmReleaseSpecPostRenderersKustomizePatches(patch=_EXPORT_LOGS_PATCH)]
                )
            )
        ],
        values=_values(),
    )
    return chart
