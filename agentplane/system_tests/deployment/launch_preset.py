"""The launch preset `test_launch_presets` exercises. The k3s fixture configures it in place of the
deployment's own presets, so the scenario never depends on a preset an operator uses."""

from __future__ import annotations

# gazelle:include_dep @pypi//protobuf
from agentplane.app import public_config_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import session_pb2

ENVIRONMENT_PRESET = "test-scripted-environment-preset"
SESSION_PRESET = "test-scripted-session-preset"
# The file the Session preset's setup script writes, and what it writes there.
READY_MARKER = "scripted-preset-ready"
READY_TEXT = "test scripted preset workspace initialized"


def session_preset(*, model: str) -> public_config_pb2.SessionPreset:
    return public_config_pb2.SessionPreset(
        title="Test scripted session preset",
        harness=session_pb2.HARNESS_CODEX,
        model=model,
        cwd="/state/workspaces/{session_id}",
        reasoning_effort="medium",
        instructions="Test scripted session preset instructions.",
        setup_script=f"printf '%s\\n' '{READY_TEXT}' > {READY_MARKER}\n",
    )


def environment_preset(*, policy_sets: list[str]) -> public_config_pb2.EnvironmentPreset:
    return public_config_pb2.EnvironmentPreset(
        name=ENVIRONMENT_PRESET,
        kubernetes_pod=environment_service_pb2.KubernetesPod(
            resources=environment_service_pb2.KubernetesResourceRequirements(
                requests=environment_service_pb2.KubernetesResources(cpu="250m", memory="128Mi"),
                limits=environment_service_pb2.KubernetesResources(cpu="2", memory="1Gi"),
            )
        ),
        new_identity=public_config_pb2.EnvironmentPreset.IdentityToCreate(policy_sets=policy_sets),
        session_preset=SESSION_PRESET,
    )
