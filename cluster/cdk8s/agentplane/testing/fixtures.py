"""Staging's chart synthesized in memory, for tests of the constructs' invariants."""

from __future__ import annotations

from collections.abc import Callable
from typing import Any, cast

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


@pytest.fixture(scope="session")
def without_legacy_manifests(
    scratch_app_factory: Callable[[], App], staging_delivery_manifests: list[dict[str, Any]]
) -> list[dict[str, Any]]:
    """Preview retiring only the mixed PolicySets, keeping all Identity references stable."""
    return staging.chart(scratch_app_factory(), include_legacy_policy_sets=False).to_json() + staging_delivery_manifests


@pytest.fixture(scope="session", params=[False, True], ids=["staging", "without-legacy"])
def catalog_manifests(request: pytest.FixtureRequest) -> list[dict[str, Any]]:
    """Staging under each policy catalog rendering, for invariants both must hold."""
    return cast(
        list[dict[str, Any]],
        request.getfixturevalue("without_legacy_manifests" if request.param else "staging_manifests"),
    )
