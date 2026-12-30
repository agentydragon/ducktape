"""Validation for the deploy-time Agent identity catalog."""

from __future__ import annotations

import pytest
import pytest_bazel
from pydantic import ValidationError

from haku.console.identity.config import ConsoleConfigFile


def test_profile_catalog_rejects_duplicates() -> None:
    with pytest.raises(ValidationError):
        ConsoleConfigFile.model_validate({"access_profiles": [{"id": "manual"}, {"id": "manual"}]})


if __name__ == "__main__":
    pytest_bazel.main()
