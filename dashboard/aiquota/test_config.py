from pathlib import Path

import pytest
import pytest_bazel

from dashboard.aiquota.config import load

if __name__ == "__main__":
    pytest_bazel.main()


def test_missing_configuration_is_rejected(tmp_path: Path) -> None:
    with pytest.raises(FileNotFoundError, match=r"config\.toml"):
        load(tmp_path / "config.toml")


def test_loads_provider_and_polling_configuration(tmp_path: Path) -> None:
    config_path = tmp_path / "config.toml"
    config_path.write_text("[polling]\nrefresh_on_read = false\n[codex]\nenabled = false\n")
    config = load(config_path)
    assert not config.polling.refresh_on_read
    assert not config.codex.enabled
