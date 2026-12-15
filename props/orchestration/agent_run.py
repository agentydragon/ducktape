"""Handle, image, pod and error types shared between AgentRegistry and its callers."""

from __future__ import annotations

import asyncio
import contextlib
from dataclasses import dataclass
from uuid import UUID

from props.core.agent_types import TypeConfig
from props.core.ids import SnapshotSlug
from props.db.models import AgentRunStatus
from props.orchestration.executor import PodPhase


class BudgetExceededError(Exception):
    """Raised when a child agent's requested budget exceeds parent's remaining budget."""


class ImageResolutionError(Exception):
    """Raised when an image reference cannot be resolved or pulled."""


class AgentRunHandle:
    """Await for final status; use as an async context manager to kill/delete on exit.

    The registry owns the collector that logs output and updates DB status.
    `kill_and_delete()` stops early; `detach()` stops only this process's collector,
    preserving the runtime object and run row for a later registry to adopt.
    """

    def __init__(
        self, task: asyncio.Task[AgentRunStatus], name: str, agent_run_id: UUID, detached: asyncio.Event
    ) -> None:
        self._task = task
        self.name = name
        self.agent_run_id = agent_run_id
        self._detached = detached

    def __await__(self):
        return self._task.__await__()

    async def __aenter__(self) -> AgentRunHandle:
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.kill_and_delete()

    async def kill_and_delete(self) -> None:
        """Cancel collection, mark the run CANCELLED, and remove its runtime object."""
        self._task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._task

    async def detach(self) -> None:
        """Stop this process's collector while leaving the runtime object and run row intact.

        This is for process shutdown: a later registry adopts the still-running
        grader and resumes collecting its existing IN_PROGRESS run.
        """
        self._detached.set()
        self._task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._task


@dataclass(frozen=True)
class ResolvedImage:
    """Pre-resolved OCI image reference. Use resolve_image() to create."""

    digest: str
    oci_ref: str


@dataclass(frozen=True)
class PreparedAgentRun:
    """Run metadata shared by DB creation and container startup."""

    agent_run_id: UUID
    image: ResolvedImage
    model: str
    type_config: TypeConfig
    budget_usd: float
    container_name: str
    parent_run_id: UUID | None = None
    verify_snapshot: SnapshotSlug | None = None


@dataclass(frozen=True)
class GraderPodInfo:
    """A grader pod as observed from the runtime (via labels), for reconciliation."""

    name: str
    agent_run_id: UUID
    snapshot_slug: SnapshotSlug
    image_ref: str
    phase: PodPhase
