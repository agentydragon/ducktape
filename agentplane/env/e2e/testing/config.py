"""Values used to launch the real runner executable in integration tests."""

from dataclasses import dataclass
from pathlib import Path
from typing import Literal

from agentplane.controlplane.environments.testing.environmentcluster.identity import EnvironmentIdentity


@dataclass(frozen=True)
class EnvironmentLaunch:
    """Launch values used by runner integration tests."""

    environment_identity: EnvironmentIdentity
    platform_instructions: str


@dataclass(frozen=True)
class NativeLaunch:
    binary: Path
    base_url: str
    token: str


@dataclass(frozen=True)
class RunnerTestConfig:
    state_dir: Path
    launch: EnvironmentLaunch
    harness_environment: dict[str, str]
    claude: NativeLaunch | None = None
    codex: NativeLaunch | None = None
    debug_checkpoint: tuple[str, str] | None = None
    executor_url: str | None = None
    executor_socket: Path | None = None
    executor_implementation: Literal["native", "codex"] = "native"
