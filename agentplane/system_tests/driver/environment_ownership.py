"""Exact-target ownership for Environments created by system tests."""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable, Sequence

# gazelle:include_dep @pypi//protobuf
from agentplane.proto.identity_pb2 import EnvironmentTarget
from agentplane.system_tests.driver.cleanup import finish_cleanup

type EnvironmentRelease = Callable[[EnvironmentTarget], Awaitable[None]]


def remember_environment(owned: list[EnvironmentTarget], target: EnvironmentTarget) -> None:
    """Snapshot the acknowledged Environment incarnation before any follow-on operation can fail."""
    if not target.name or not target.uid:
        raise ValueError("an Environment name and UID are required")
    owned.append(EnvironmentTarget(name=target.name, uid=target.uid))


async def release_owned_environments(owned: Sequence[EnvironmentTarget], release: EnvironmentRelease) -> None:
    """Release every exact Environment target despite cancellation, preserving all cleanup failures."""
    if not owned:
        return

    async def release_all() -> None:
        results = await asyncio.gather(*(release(target) for target in reversed(owned)), return_exceptions=True)
        failures = [result for result in results if isinstance(result, BaseException)]
        if len(failures) == 1:
            raise failures[0]
        if failures:
            raise BaseExceptionGroup("Environment cleanup failed", failures)

    (await finish_cleanup(release_all())).raise_outcome()
