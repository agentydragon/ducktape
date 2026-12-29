"""A backend and working directory for a scenario that runs on Pods and VMs."""

from dataclasses import dataclass

from agentplane.system_tests.driver.environment import Backend


@dataclass(frozen=True)
class Executor:
    backend: Backend
    cwd: str
