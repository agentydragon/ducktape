"""Staging's chart synthesized in memory, for tests of the constructs' invariants."""

from __future__ import annotations

from collections.abc import Callable
from typing import Any

import pytest
from cdk8s import App

from cluster.cdk8s.agentplane import staging


@pytest.fixture(scope="session")
def staging_delivery_manifests(scratch_app_factory: Callable[[], App]) -> list[dict[str, Any]]:
    return staging.delivery_chart(scratch_app_factory()).to_json()


@pytest.fixture(scope="session")
def staging_manifests(
    scratch_app_factory: Callable[[], App], staging_delivery_manifests: list[dict[str, Any]]
) -> list[dict[str, Any]]:
    return staging.chart(scratch_app_factory()).to_json() + staging_delivery_manifests
