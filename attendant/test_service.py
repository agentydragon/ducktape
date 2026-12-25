from pathlib import Path

import pytest
import pytest_bazel

from attendant.service import create_app


@pytest.mark.parametrize("names", [[], ["a", "a"], ["../main"], [""], ["/tmp"], ["a/b"], ["primary", ".."]])
def test_reject_invalid_profile_names(tmp_path: Path, names: list[str]) -> None:
    with pytest.raises(ValueError, match="profile names"):
        create_app(names, tmp_path, "t" * 32, sandbox=True)


@pytest.mark.parametrize("token", ["", "short", "a" * 32 + "\n", " " * 32])
def test_reject_invalid_token(tmp_path: Path, token: str) -> None:
    with pytest.raises(ValueError, match="owner token"):
        create_app(["main"], tmp_path, token, sandbox=True)


if __name__ == "__main__":
    pytest_bazel.main()
