from urllib.parse import unquote

import pytest_bazel
from python.runfiles import Runfiles

from devinfra.ci.artifacts import ARTIFACTS, RELEASE_DOWNLOAD_BASE, Sources, release_asset_url
from devinfra.ci.release_content_hash import tag_package


def test_ducktape_pins_use_canonical_release_urls(runfiles: Runfiles) -> None:
    path = runfiles.root() / "ducktape/nix/artifact-pins.json"
    pins = Sources.model_validate_json(path.read_text()).pins
    artifacts = {artifact.pkg: artifact for artifact in ARTIFACTS}

    errors = []
    for pkg, pin in pins.items():
        if pkg == "bb":  # Published by BuildBuddy.
            continue
        if (artifact := artifacts.get(pkg)) is None:
            errors.append(f"{pkg}: missing from the artifact registry")
            continue
        tag = unquote(pin.url.removeprefix(f"{RELEASE_DOWNLOAD_BASE}/").partition("/")[0])
        if tag_package(tag) != artifact.release_tag_prefix or pin.url != release_asset_url(tag, artifact.filename):
            errors.append(
                f"{pkg}: expected an asset URL for {artifact.release_tag_prefix}/{artifact.filename}: {pin.url}"
            )

    assert not errors, "Artifact pins must use canonical release URLs:\n" + "\n".join(errors)


if __name__ == "__main__":
    pytest_bazel.main()
