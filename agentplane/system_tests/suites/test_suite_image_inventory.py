"""Suite image manifests include the Observer exactly when their rendered stack deploys it."""

from __future__ import annotations

import json
import os
from typing import Any

import pytest
import pytest_bazel
from python.runfiles import Runfiles


def _read_json(runfiles: Runfiles, variable: str) -> dict[str, Any]:
    value = json.loads((runfiles.root() / os.environ[variable]).read_text())
    if not isinstance(value, dict):
        raise ValueError(f"{variable} did not resolve to a JSON object")
    return value


def _observer_image(fixture: dict[str, Any]) -> str | None:
    for doc in fixture["objects"]:
        if doc["kind"] == "Deployment" and doc["metadata"]["name"] == "github-observer":
            image = doc["spec"]["template"]["spec"]["containers"][0]["image"]
            if not isinstance(image, str):
                raise ValueError("GitHub Observer deployment image was not a string")
            return image
    return None


@pytest.mark.parametrize(
    ("fixture_variable", "manifest_variable", "observer_enabled"),
    [
        ("K3S_PROBE_FIXTURE_RLOCATION", "K3S_PROBE_IMAGE_MANIFEST_RLOCATION", True),
        ("K3S_DISPATCHER_FIXTURE_RLOCATION", "K3S_DISPATCHER_IMAGE_MANIFEST_RLOCATION", True),
        ("K3S_DISPATCHER_CRASH_FIXTURE_RLOCATION", "K3S_DISPATCHER_CRASH_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_POD_FIXTURE_RLOCATION", "K3S_POD_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_POD_NATIVE_FIXTURE_RLOCATION", "K3S_DELETION_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_POD_PLATFORM_FIXTURE_RLOCATION", "K3S_POD_PLATFORM_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_VM_FIXTURE_RLOCATION", "K3S_VM_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_VM_PROFILE_FIXTURE_RLOCATION", "K3S_VM_PROFILE_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_REAL_MODEL_FIXTURE_RLOCATION", "K3S_REAL_MODEL_IMAGE_MANIFEST_RLOCATION", True),
        ("K3S_VM_NATIVE_FIXTURE_RLOCATION", "K3S_VM_NATIVE_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_VM_HOST_ROOT_FIXTURE_RLOCATION", "K3S_VM_HOST_ROOT_IMAGE_MANIFEST_RLOCATION", False),
        ("K3S_CENTRAL_FIXTURE_RLOCATION", "K3S_CENTRAL_IMAGE_MANIFEST_RLOCATION", False),
    ],
)
def test_observer_inventory_matches_rendered_suite(
    runfiles: Runfiles, fixture_variable: str, manifest_variable: str, observer_enabled: bool
) -> None:
    fixture = _read_json(runfiles, fixture_variable)
    dispatcher_fixture = _read_json(runfiles, "K3S_DISPATCHER_FIXTURE_RLOCATION")
    observer_image = _observer_image(dispatcher_fixture)
    assert observer_image is not None

    manifest = _read_json(runfiles, manifest_variable)
    included = observer_image in manifest["fixture"]
    assert (_observer_image(fixture) is not None) is observer_enabled
    assert included is observer_enabled


if __name__ == "__main__":
    pytest_bazel.main()
