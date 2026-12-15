"""pytest fixtures and global test tweaks."""

from __future__ import annotations

import pathlib

import pytest


def pytest_configure(config: pytest.Config) -> None:
    """Configure pytest-asyncio auto mode."""
    config.option.asyncio_mode = "auto"


@pytest.fixture
def hass_config_dir() -> str:
    """Point Home Assistant at the local custom component."""
    return str(pathlib.Path(__file__).resolve().parents[2])
