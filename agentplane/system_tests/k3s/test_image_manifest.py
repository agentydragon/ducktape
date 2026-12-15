"""The grouped manifest carries each image's runfiles into its consumer."""

import pytest_bazel
from python.runfiles import Runfiles

from agentplane.system_tests.k3s.image_manifest import ImageManifest


def test_grouped_manifest_and_layout_runfiles(runfiles: Runfiles) -> None:
    manifest = ImageManifest(runfiles.root())
    groups = manifest.groups
    assert set(groups) == {"fixture", "pki", "vm", "guest"}
    assert set(groups["fixture"]) == {"example/fixture-a:1", "example/fixture-b:1"}
    assert groups["pki"] == {"example/fixture-a:1": groups["fixture"]["example/fixture-a:1"]}
    assert groups["vm"] == groups["guest"] == {}
    layouts = manifest.layouts("fixture")
    assert layouts["example/fixture-a:1"].read_text() == "layout a\n"
    assert layouts["example/fixture-b:1"].read_text() == "layout b\n"


if __name__ == "__main__":
    pytest_bazel.main()
