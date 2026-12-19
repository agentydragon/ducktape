import json

import pytest_bazel

from devinfra.ci import artifacts


def test_live_artifact_packages_are_unique() -> None:
    assert len({artifact.pkg for artifact in artifacts.ARTIFACTS}) == len(artifacts.ARTIFACTS)


def test_release_artifacts_use_the_release_tag_prefix() -> None:
    projected = artifacts.parse_artifacts(
        json.dumps(
            {
                "pins": {
                    "standalone": {"filename": "standalone.whl", "release": "standalone"},
                    "shared": {"filename": "shared.whl", "release": "bundle"},
                }
            }
        ),
        '{"skills": []}',
    )

    assert [(item.pkg, item.filename, item.release_tag_prefix) for item in projected] == [
        ("standalone", "standalone.whl", "standalone"),
        ("shared", "shared.whl", "bundle"),
    ]


def test_skill_artifacts_include_only_nix_enabled_skills() -> None:
    projected = artifacts.parse_artifacts(
        '{"pins": {}}',
        json.dumps(
            {
                "skills": [
                    {"name": "default", "target": "//fake:default_skill"},
                    {"name": "enabled", "target": "//fake:enabled_skill", "nix": True},
                    {"name": "disabled", "target": "//fake:disabled_skill", "nix": False},
                ]
            }
        ),
    )

    assert [(item.pkg, item.filename, item.release_tag_prefix) for item in projected] == [
        ("skill-default", "default.skill", "skill-default"),
        ("skill-enabled", "enabled.skill", "skill-enabled"),
    ]


if __name__ == "__main__":
    pytest_bazel.main()
