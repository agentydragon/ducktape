"""The launch preset `test_launch_presets` exercises. The k3s fixture configures it in place of the
deployment's own presets, so the scenario never depends on a preset an operator uses."""

from __future__ import annotations

# gazelle:include_dep @pypi//protobuf
from agentplane.app import public_config_pb2
from agentplane.proto import session_pb2

SANDBOX_PRESET = "test-scripted-sandbox-preset"
THREAD_PRESET = "test-scripted-thread-preset"
# The file the preset's bootstrap writes, and what it writes there.
READY_MARKER = "/state/workspaces/testing/bootstrap/scripted-preset-ready"
READY_TEXT = "test scripted preset workspace initialized"


def thread_preset(*, model: str) -> public_config_pb2.ThreadPreset:
    return public_config_pb2.ThreadPreset(
        title="Test scripted thread preset",
        harness=session_pb2.HARNESS_CODEX,
        model=model,
        cwd="/state/workspaces/{session_id}",
        reasoning_effort="medium",
        instructions="Test scripted thread preset instructions.",
        setup_script="",
    )


def sandbox_preset(*, template: str, policy_sets: list[str]) -> public_config_pb2.SandboxPreset:
    return public_config_pb2.SandboxPreset(
        name=SANDBOX_PRESET,
        title="Test scripted sandbox preset",
        template=template,
        policy_sets=policy_sets,
        thread_preset=THREAD_PRESET,
        bootstrap=f"mkdir -p /state/workspaces/testing/bootstrap\nprintf '%s\\n' '{READY_TEXT}' > {READY_MARKER}\n",
    )
