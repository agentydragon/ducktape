import base64
import hashlib
import io
import json
import os
from email.message import Message
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError, URLError

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.install_clis import install_clis


@pytest.fixture
def pins(tmp_path: Path) -> Path:
    entries = {}
    for name in ("bb", "bbapi"):
        asset = tmp_path / name
        asset.write_bytes(name.encode())
        entries[name] = {
            "url": asset.as_uri(),
            "sha256": base64.b64encode(hashlib.sha256(asset.read_bytes()).digest()).decode(),
        }
    pin_file = tmp_path / "artifact-pins.json"
    pin_file.write_text(json.dumps({"pins": entries}))
    return pin_file


def test_install_verified_executables(pins: Path, tmp_path: Path) -> None:
    bin_dir = tmp_path / "bin"

    install_clis(pins, bin_dir)

    assert {path.name: path.read_bytes() for path in bin_dir.iterdir()} == {"bb": b"bb", "bbapi": b"bbapi"}
    assert all(os.access(path, os.X_OK) for path in bin_dir.iterdir())


def test_reject_corrupt_second_download_before_replacing_any_cli(pins: Path, tmp_path: Path) -> None:
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    (bin_dir / "bb").write_bytes(b"previous bb")
    (tmp_path / "bbapi").write_bytes(b"corrupt download")

    with pytest.raises(ValueError, match="bbapi download does not match the pinned SHA-256"):
        install_clis(pins, bin_dir)

    assert {path.name: path.read_bytes() for path in bin_dir.iterdir()} == {"bb": b"previous bb"}


@pytest.mark.parametrize("error", [URLError(TimeoutError()), HTTPError("url", 504, "Gateway Timeout", Message(), None)])
def test_retry_transient_download(pins: Path, tmp_path: Path, error: URLError) -> None:
    with patch(
        "devinfra.buildbuddy.ci.install_clis.urlopen", side_effect=[io.BytesIO(b"bb"), error, io.BytesIO(b"bbapi")]
    ):
        install_clis(pins, tmp_path / "bin")
    assert (tmp_path / "bin/bbapi").read_bytes() == b"bbapi"


def test_retry_discards_partial_bytes(pins: Path, tmp_path: Path) -> None:
    class Interrupted(io.BytesIO):
        def read(self, size: int | None = -1) -> bytes:
            if self.tell():
                raise TimeoutError
            return super().read(size)

    responses = [Interrupted(b"partial"), io.BytesIO(b"bb"), io.BytesIO(b"bbapi")]
    with patch("devinfra.buildbuddy.ci.install_clis.urlopen", side_effect=responses):
        install_clis(pins, tmp_path / "bin")
    assert (tmp_path / "bin/bb").read_bytes() == b"bb"


@pytest.mark.parametrize(("code", "attempts"), [(403, 1), (503, 2)])
def test_failed_download_is_bounded(pins: Path, tmp_path: Path, code: int, attempts: int) -> None:
    error = HTTPError("url", code, "unavailable", Message(), None)
    with patch("devinfra.buildbuddy.ci.install_clis.urlopen", side_effect=error) as fetch, pytest.raises(HTTPError):
        install_clis(pins, tmp_path / "bin")
    assert fetch.call_count == attempts
    assert not list((tmp_path / "bin").iterdir())


if __name__ == "__main__":
    pytest_bazel.main()
