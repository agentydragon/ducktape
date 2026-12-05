"""Cluster pod policy: `harden` and `place`, each called once on a finished workload of any
dialect -- a cdk8s-plus workload, a raw `k8s.Kube*` object, or a CRD that embeds a pod
template. Both patch in only what the workload leaves unset, so a value stated at construction
wins. They reach the pod spec through `POD_SPEC_PATHS`, keyed by API group and kind, which the
fleet rules also read.
"""

from __future__ import annotations

from typing import Any

from cdk8s import ApiObject, JsonPatch
from cdk8s_plus_34 import k8s
from constructs import Construct

from cluster.cdk8s.node_scheduling import CONTROL_PLANE_TOLERATION, Placement

POD_SPEC_PATHS: dict[tuple[str, str], str] = {
    ("apps", "Deployment"): "/spec/template/spec",
    ("apps", "StatefulSet"): "/spec/template/spec",
    ("apps", "DaemonSet"): "/spec/template/spec",
    ("apps", "ReplicaSet"): "/spec/template/spec",
    ("batch", "Job"): "/spec/template/spec",
    ("batch", "CronJob"): "/spec/jobTemplate/spec/template/spec",
    ("extensions.agents.x-k8s.io", "SandboxTemplate"): "/spec/podTemplate/spec",
    ("agentplane.m.allegedly.works", "EnvironmentTemplate"): "/spec/forProvider/pod/spec",
    ("", "PodTemplate"): "/template/spec",
    ("keda.sh", "ScaledJob"): "/spec/jobTargetRef/template/spec",
}
_RUNTIME_DEFAULT = k8s.SeccompProfile(type="RuntimeDefault")
_DROP_ALL = k8s.Capabilities(drop=["ALL"])


def workload_kind(manifest: dict[str, Any]) -> tuple[str, str]:
    """A rendered object's API group (empty for the core group) and kind."""
    return manifest["apiVersion"].rpartition("/")[0], manifest["kind"]


def embeds_pod(manifest: dict[str, Any]) -> bool:
    """Whether a rendered object carries a pod spec at its `POD_SPEC_PATHS` path. An Environments
    template holds a Pod, a Firecracker launcher Pod, or a KubeVirt VM whose launcher KubeVirt builds."""
    kind = workload_kind(manifest)
    return kind in POD_SPEC_PATHS and not (
        kind == ("agentplane.m.allegedly.works", "EnvironmentTemplate") and "vm" in manifest["spec"]["forProvider"]
    )


def pod_spec(manifest: dict[str, Any]) -> dict[str, Any]:
    """The pod spec inside a rendered workload; `KeyError` for a kind `POD_SPEC_PATHS` lacks."""
    spec = manifest
    for key in _pod_spec_path(manifest).split("/")[1:]:
        spec = spec[key]
    return spec


def _pod_spec_path(manifest: dict[str, Any]) -> str:
    if (
        workload_kind(manifest) == ("agentplane.m.allegedly.works", "EnvironmentTemplate")
        and "firecracker" in manifest["spec"]["forProvider"]
    ):
        return "/spec/forProvider/firecracker/pod/spec"
    return POD_SPEC_PATHS[workload_kind(manifest)]


def _workload(workload: Construct) -> tuple[ApiObject, str, dict[str, Any]]:
    obj = ApiObject.of(workload)
    manifest = obj.to_json()
    return obj, _pod_spec_path(manifest), pod_spec(manifest)


def harden(workload: Construct) -> None:
    """RuntimeDefault seccomp on the Pod, and no privilege escalation and every capability
    dropped on each init and main container, where unset. Call it once every container exists."""
    obj, path, pod = _workload(workload)
    if "securityContext" not in pod:
        obj.add_json_patch(
            JsonPatch.add(f"{path}/securityContext", k8s.PodSecurityContext(seccomp_profile=_RUNTIME_DEFAULT))
        )
    elif "seccompProfile" not in pod["securityContext"]:
        obj.add_json_patch(JsonPatch.add(f"{path}/securityContext/seccompProfile", _RUNTIME_DEFAULT))
    for field in ("initContainers", "containers"):
        for index, container in enumerate(pod.get(field, [])):
            at = f"{path}/{field}/{index}/securityContext"
            if "securityContext" not in container:
                obj.add_json_patch(
                    JsonPatch.add(at, k8s.SecurityContext(allow_privilege_escalation=False, capabilities=_DROP_ALL))
                )
                continue
            if "capabilities" not in container["securityContext"]:
                obj.add_json_patch(JsonPatch.add(f"{at}/capabilities", _DROP_ALL))
            if "allowPrivilegeEscalation" not in container["securityContext"]:
                obj.add_json_patch(JsonPatch.add(f"{at}/allowPrivilegeEscalation", False))


def place(workload: Construct, placement: Placement, *, tolerate_control_plane: bool = False) -> None:
    """Requires the nodes `placement` selects, as the pod's `nodeSelector`; with
    `tolerate_control_plane`, control-plane nodes among them qualify too. Raises on a pod spec
    that already states a node affinity or selector."""
    obj, path, pod = _workload(workload)
    if "nodeSelector" in pod or "affinity" in pod:
        raise ValueError(f"{obj.kind}/{obj.name}: already placed")
    obj.add_json_patch(JsonPatch.add(f"{path}/nodeSelector", dict(placement.node_selector)))
    if tolerate_control_plane:
        obj.add_json_patch(
            JsonPatch.add(f"{path}/tolerations/-", CONTROL_PLANE_TOLERATION)
            if "tolerations" in pod
            else JsonPatch.add(f"{path}/tolerations", [CONTROL_PLANE_TOLERATION])
        )
