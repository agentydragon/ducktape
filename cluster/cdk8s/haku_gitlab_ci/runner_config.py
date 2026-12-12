"""The fields of GitLab Runner's `[[runners]]` config that haku-gitlab-ci sets; the Helm chart adds
the URL and token, and every other field keeps the runner's default. Upstream reference:
https://docs.gitlab.com/runner/configuration/advanced-configuration/ and its Kubernetes executor page.
"""

from __future__ import annotations

import tomli_w
from pydantic import BaseModel, Field


class Capabilities(BaseModel):
    drop: list[str]


class ContainerSecurityContext(BaseModel):
    allow_privilege_escalation: bool
    capabilities: Capabilities


class PodSecurityContext(BaseModel):
    run_as_non_root: bool
    run_as_user: int
    run_as_group: int
    fs_group: int


class ConfigMapVolume(BaseModel):
    name: str = Field(description="The ConfigMap's name, which is also the Pod volume's name.")
    mount_path: str
    read_only: bool


class SecretVolume(BaseModel):
    name: str = Field(description="The Secret's name, which is also the Pod volume's name.")
    mount_path: str
    read_only: bool


class EmptyDirVolume(BaseModel):
    name: str
    mount_path: str


class Volumes(BaseModel):
    config_map: list[ConfigMapVolume]
    secret: list[SecretVolume]
    empty_dir: list[EmptyDirVolume]


class NodeSelectorRequirement(BaseModel):
    key: str
    operator: str
    values: list[str]


class NodeSelectorTerm(BaseModel):
    match_expressions: list[NodeSelectorRequirement]


class PreferredSchedulingTerm(BaseModel):
    weight: int
    preference: NodeSelectorTerm


class NodeAffinity(BaseModel):
    preferred_during_scheduling_ignored_during_execution: list[PreferredSchedulingTerm]


class Affinity(BaseModel):
    node_affinity: NodeAffinity


class Kubernetes(BaseModel):
    namespace: str
    image: str = Field(description="The job image when `.gitlab-ci.yml` names none.")
    privileged: bool
    service_account: str
    automount_service_account_token: bool
    poll_timeout: int = Field(description="Seconds a job Pod may take to start, image pull included.")
    cpu_request: str
    cpu_limit: str
    memory_request: str
    memory_limit: str
    helper_cpu_request: str
    helper_memory_request: str
    helper_memory_limit: str
    service_cpu_request: str
    service_memory_request: str
    service_memory_limit: str
    pod_labels: dict[str, str]
    node_tolerations: dict[str, str] = Field(description='`"key=value" = "Effect"` pairs.')
    affinity: Affinity
    pod_security_context: PodSecurityContext
    build_container_security_context: ContainerSecurityContext
    helper_container_security_context: ContainerSecurityContext
    service_container_security_context: ContainerSecurityContext
    volumes: Volumes


class Runner(BaseModel):
    executor: str
    clone_url: str
    request_concurrency: int = Field(
        description="Concurrent job requests to GitLab. At 1, one long poll blocks pickup of further queued jobs."
    )
    environment: list[str] = Field(description="`NAME=value` entries set in every job.")
    output_limit: int = Field(description="Job log cap in KiB.")
    kubernetes: Kubernetes


class Config(BaseModel):
    runners: list[Runner]

    def to_toml(self) -> str:
        return tomli_w.dumps(self.model_dump())
