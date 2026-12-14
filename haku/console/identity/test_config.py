"""Validation for the deploy-time Agent identity catalog."""

from __future__ import annotations

import pytest
import pytest_bazel
from pydantic import ValidationError

from haku.console.identity.config import ConsoleConfigFile

_CONFIG = {"access_profiles": [{"id": "manual"}], "default_access_profile_id": "manual"}


def test_profile_catalog_rejects_duplicates_and_missing_default() -> None:
    with pytest.raises(ValidationError):
        ConsoleConfigFile.model_validate({**_CONFIG, "access_profiles": [{"id": "manual"}, {"id": "manual"}]})
    with pytest.raises(ValidationError):
        ConsoleConfigFile.model_validate({**_CONFIG, "default_access_profile_id": "missing"})


if __name__ == "__main__":
    pytest_bazel.main()
