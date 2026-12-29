"""Function-scoped fixtures for direct backend system-test callers."""

from __future__ import annotations

from collections.abc import AsyncIterator

import pytest

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import NativePlatformClients, native_platform_clients


@pytest.fixture
async def native_platform(cluster: Cluster) -> AsyncIterator[NativePlatformClients]:
    async with native_platform_clients(cluster) as clients:
        yield clients


@pytest.fixture
async def native_environment(cluster: Cluster, native_platform: NativePlatformClients) -> AsyncIterator[Environments]:
    async with native_environment_scope(cluster, native_platform) as create:
        yield create
