"""Ducktape's Namespace labels and Goldilocks resource-policy defaults."""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from enum import StrEnum
from typing import Self

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import Namespace, k8s
from constructs import Construct

from cluster.cdk8s.namespace_access import NAMESPACE_DIAGNOSTICS, AgentReadable
from cluster.cdk8s.vpa_policy import (
    REQUESTS_ONLY,
    VPA_RESOURCE_POLICY_ANNOTATION,
    ContainerPolicy,
    ControlledValues,
    resource_policy_annotation,
)

_GOLDILOCKS_ENABLED_LABEL = "goldilocks.fairwinds.com/enabled"
VPA_UPDATE_MODE_LABEL = "goldilocks.fairwinds.com/vpa-update-mode"
_VPA_MIN_REPLICAS_ANNOTATION = "goldilocks.fairwinds.com/vpa-min-replicas"
# The `privileged` Pod Security level in all three modes; each call site says why it needs it.
PRIVILEGED_POD_SECURITY: Mapping[str, str] = {
    "pod-security.kubernetes.io/enforce": "privileged",
    "pod-security.kubernetes.io/audit": "privileged",
    "pod-security.kubernetes.io/warn": "privileged",
}


class Vpa(StrEnum):
    """The VPA Goldilocks keeps for the namespace's workloads. Every member but DISABLED is that
    VPA's update mode (RECOMMEND only records recommendations), labeled alone: Goldilocks runs
    on by default (`goldilocks.py`), so only DISABLED labels the namespace `enabled: "false"`."""

    DISABLED = "disabled"
    RECOMMEND = "off"
    INITIAL = "initial"
    AUTO = "auto"


@dataclass(frozen=True)
class VpaProfile:
    """Explicit namespace policy, with the optional updater minimum shared by all of its VPAs."""

    mode: Vpa
    container_policies: tuple[ContainerPolicy, ...] = ()
    min_replicas: int | None = None

    @classmethod
    def requests_only(cls, mode: Vpa, *, min_replicas: int | None = None) -> Self:
        return cls(mode, (REQUESTS_ONLY,), min_replicas=min_replicas)

    def annotations(self) -> dict[str, str]:
        annotations = {}
        if self.container_policies:
            annotations[VPA_RESOURCE_POLICY_ANNOTATION] = resource_policy_annotation(*self.container_policies)
        if self.min_replicas is not None:
            annotations[_VPA_MIN_REPLICAS_ANNOTATION] = str(self.min_replicas)
        return annotations


_POLICY_LABELS = {_GOLDILOCKS_ENABLED_LABEL, VPA_UPDATE_MODE_LABEL, *AgentReadable}


def initial_request_annotations(*container_policies: ContainerPolicy) -> dict[str, str]:
    """Opt a workload into admission-time sizing for the listed containers."""
    return {
        VPA_UPDATE_MODE_LABEL: Vpa.INITIAL,
        VPA_RESOURCE_POLICY_ANNOTATION: resource_policy_annotation(
            *container_policies, ContainerPolicy(controlled_values=ControlledValues.REQUESTS_ONLY, mode="Off")
        ),
    }


def _labels(name: str, vpa: Vpa, labels: Mapping[str, str] | None) -> dict[str, str]:
    policy: dict[str, str] = (
        {_GOLDILOCKS_ENABLED_LABEL: "false"} if vpa is Vpa.DISABLED else {VPA_UPDATE_MODE_LABEL: vpa}
    )
    if (agent_readable := NAMESPACE_DIAGNOSTICS.get(name)) is not None:
        policy[agent_readable] = "true"
    extra = labels or {}
    if overlap := extra.keys() & _POLICY_LABELS:
        raise ValueError(f"{name=}: {sorted(overlap)} are set by vpa and namespace_access, not labels")
    return {**extra, **policy}


def _vpa_annotations(
    name: str, vpa: Vpa | VpaProfile, annotations: Mapping[str, str] | None
) -> tuple[Vpa, dict[str, str] | None]:
    profile = vpa if isinstance(vpa, VpaProfile) else VpaProfile(vpa)
    explicit = profile.annotations()
    merged = dict(annotations or {})
    if overlap := merged.keys() & explicit.keys():
        raise ValueError(f"{name=}: {sorted(overlap)} are set by the VPA profile")
    merged.update(explicit)
    if profile.mode is Vpa.AUTO and VPA_RESOURCE_POLICY_ANNOTATION not in merged:
        # Proportional CPU limits caused the 2026-08-09 LiteLLM crashloop; see cluster/TODO.md.
        merged[VPA_RESOURCE_POLICY_ANNOTATION] = resource_policy_annotation(REQUESTS_ONLY)
    return profile.mode, merged or None


def namespace(
    scope: Construct,
    id: str,
    *,
    name: str,
    vpa: Vpa | VpaProfile,
    labels: Mapping[str, str] | None = None,
    annotations: Mapping[str, str] | None = None,
) -> Namespace:
    """A Namespace labeled for `vpa` and the shared diagnostics policy."""
    vpa, metadata_annotations = _vpa_annotations(name, vpa, annotations)
    return Namespace(
        scope,
        id,
        metadata=ApiObjectMetadata(name=name, labels=_labels(name, vpa, labels), annotations=metadata_annotations),
    )


def auto_namespace(
    scope: Construct, *, name: str, vpa: Vpa | VpaProfile = Vpa.AUTO, labels: Mapping[str, str] | None = None
) -> Namespace:
    """The standard `namespace` construct, with the app's own VPA mode."""
    return namespace(scope, "namespace", name=name, vpa=vpa, labels=labels)


def namespace_patch(
    scope: Construct,
    id: str,
    *,
    name: str,
    vpa: Vpa | VpaProfile,
    labels: Mapping[str, str] | None = None,
    annotations: Mapping[str, str] | None = None,
) -> k8s.KubeNamespace:
    """A strategic-merge patch labeling an upstream release's Namespace `name` as `namespace`
    would. Tier 2, since `Namespace` renders `spec: {}`, which the patch would add to the object."""
    vpa, metadata_annotations = _vpa_annotations(name, vpa, annotations)
    return k8s.KubeNamespace(
        scope,
        id,
        metadata=k8s.ObjectMeta(name=name, labels=_labels(name, vpa, labels), annotations=metadata_annotations),
    )
