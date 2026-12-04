from pathlib import Path

import pytest
import pytest_bazel

from tgarchive.tg_backup import _is_downloaded


@pytest.mark.parametrize(
    ("content", "expected_size", "downloaded"),
    [
        pytest.param(b"12345", 5, True, id="complete"),
        pytest.param(b"123", 5, False, id="truncated"),
        pytest.param(b"12345", None, False, id="unknown-size"),
        pytest.param(None, 5, False, id="missing"),
    ],
)
def test_is_downloaded(tmp_path: Path, content: bytes | None, expected_size: int | None, downloaded: bool) -> None:
    dest = tmp_path / "1_file.bin"
    if content is not None:
        dest.write_bytes(content)
    assert _is_downloaded(dest, expected_size) is downloaded


if __name__ == "__main__":
    pytest_bazel.main()
