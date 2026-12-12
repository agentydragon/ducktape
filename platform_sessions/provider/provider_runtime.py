"""Process lifetime and exclusive ownership for provider instances."""

from __future__ import annotations

import asyncio
import logging
from collections.abc import AsyncIterator, Callable, Coroutine, Iterable
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from os import PathLike
from pathlib import Path
from typing import Any, Protocol

from platform_sessions.provider.instance_ownership import InstanceOwnership
from platform_sessions.provider.server import SessionProviderControlService

logger = logging.getLogger(__name__)


class _Instance(Protocol):
    id: str
    state_dir: str | PathLike[str]


class _ControlService(Protocol):
    async def drain(self) -> bool: ...

    async def close(self) -> None: ...


class _ControlListener(Protocol):
    async def start(self) -> None: ...

    async def stop(self) -> None: ...


def create_instance_ownership(instances: Iterable[_Instance]) -> dict[str, InstanceOwnership]:
    """Open one exclusive process ownership below each instance state directory."""
    ownership: dict[str, InstanceOwnership] = {}
    try:
        for instance in instances:
            ownership[instance.id] = InstanceOwnership(Path(instance.state_dir) / "imports")
    except BaseException:
        for owner in ownership.values():
            try:
                owner.close()
            except Exception:
                logger.exception("could not close provider import ownership after startup failure")
        raise
    return ownership


def create_provider_control_service(backend, instances: Iterable[_Instance]):
    """Create the service and ownership together, releasing locks on constructor failure."""
    ownership = create_instance_ownership(instances)
    try:
        return SessionProviderControlService(backend, ownership)
    except BaseException:
        for owner in ownership.values():
            try:
                owner.close()
            except Exception:
                logger.exception("could not close provider import ownership after service startup failure")
        raise


async def _finish_shielded(awaitable: Coroutine[Any, Any, None]) -> None:
    """Propagate caller cancellation only after cleanup has finished."""
    task: asyncio.Task[None] = asyncio.create_task(awaitable)
    cancelled = False
    while not task.done():
        try:
            await asyncio.shield(task)
        except asyncio.CancelledError:
            cancelled = True
    task.result()
    if cancelled:
        raise asyncio.CancelledError


class _TrackedOwnerLifespan:
    """Report successful owner exit even when the body itself raised."""

    def __init__(self, owner: AbstractAsyncContextManager[None]):
        self.owner = owner
        self.stopped = True

    async def __aenter__(self) -> None:
        # Even a failed startup can leave provider work running.
        self.stopped = False
        return await self.owner.__aenter__()

    async def __aexit__(self, exc_type, exc, traceback) -> bool | None:
        suppress = await self.owner.__aexit__(exc_type, exc, traceback)
        self.stopped = True
        return suppress


@asynccontextmanager
async def provider_control_lifespan(
    provider_lifespan: AbstractAsyncContextManager[None],
    create_service: Callable[[], _ControlService],
    control: _ControlListener,
    set_service: Callable[[_ControlService], None],
) -> AsyncIterator[None]:
    """Acquire ownership before starting the owner, then drain before stopping it."""
    service = create_service()
    owner = _TrackedOwnerLifespan(provider_lifespan)
    drained = False
    control_stopped = True

    async def drain() -> None:
        nonlocal drained
        while not await service.drain():
            logger.warning("Waiting for provider operations to finish before shutdown")
        drained = True

    async def drain_and_stop() -> None:
        nonlocal control_stopped
        try:
            await drain()
        finally:
            await control.stop()
        # Only the cleanup task knows whether both steps succeeded. The caller
        # may receive CancelledError even after a successful shielded shutdown.
        control_stopped = True

    try:
        set_service(service)
        async with owner:
            control_stopped = False
            try:
                await control.start()
                yield
            finally:
                await _finish_shielded(drain_and_stop())
    except BaseException:
        if not drained:
            await _finish_shielded(drain())
        raise
    finally:
        # On incomplete shutdown app.state retains the service and its locks until process exit.
        if drained and control_stopped and owner.stopped:
            await _finish_shielded(service.close())
