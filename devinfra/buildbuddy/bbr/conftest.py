from pathlib import Path

import pytest


@pytest.fixture(autouse=True)
def _no_incident_lookup(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """Keep tests off the network and out of the user's cache; the incident tests opt back in."""
    monkeypatch.setenv("BBR_SKIP_INCIDENT_CHECK", "1")
    monkeypatch.setenv("XDG_CACHE_HOME", str(tmp_path / "cache"))
