"""Shared artifact definitions and SHA-256 helpers for the release pipeline."""

import base64
import hashlib
from collections.abc import Iterable
from pathlib import Path
from urllib.parse import quote

import httpx
from pydantic import BaseModel, Field

from devinfra.bazel.workspace import get_build_workspace_directory
from skills.skills_registry import SkillsRegistry

REPO = "agentydragon/ducktape"
RELEASE_DOWNLOAD_BASE = f"https://github.com/{REPO}/releases/download"


def release_asset_url(tag: str, filename: str) -> str:
    return f"{RELEASE_DOWNLOAD_BASE}/{quote(tag, safe='')}/{quote(filename, safe='')}"


def sources_path() -> Path:
    return get_build_workspace_directory() / "nix" / "artifact-pins.json"


def artifact_targets_path() -> Path:
    return get_build_workspace_directory() / "devinfra" / "ci" / "artifact_targets.json"


def skills_registry_path() -> Path:
    return get_build_workspace_directory() / "skills" / "skills_registry.json"


class Pin(BaseModel):
    url: str
    sha256: str


class Sources(BaseModel):
    pins: dict[str, Pin]


class ArtifactTarget(BaseModel):
    filename: str
    release: str


class ArtifactTargets(BaseModel):
    pins: dict[str, ArtifactTarget]


class Artifact(BaseModel, frozen=True):
    pkg: str = Field(description="artifact pin name (artifact-pins.json key)")
    filename: str = Field(description="Artifact filename attached to the GitHub release")
    tag_pkg: str | None = Field(
        default=None,
        description=(
            "Release component (e.g. 'aiquota' matches 'release/aiquota/sha256-<hash>'). "
            "Defaults to `pkg`. Use when multiple artifact pins share a single release tag."
        ),
    )

    @property
    def release_tag_prefix(self) -> str:
        return self.tag_pkg or self.pkg


def _skill_artifacts(registry_json: str) -> list[Artifact]:
    """One pin-managed Artifact per Nix-enabled skill in the registry.

    Each skill releases independently as `release/skill-<name>/sha256-<hash>` carrying a single
    `<name>.skill` asset. Nix-enabled skills also get a `skill-<name>` pin in
    artifact-pins.json.
    """
    registry = SkillsRegistry.model_validate_json(registry_json)
    return [Artifact(pkg=s.pkg, filename=s.filename) for s in registry.skills if s.nix]


def _release_artifacts(artifact_targets_json: str) -> list[Artifact]:
    targets = ArtifactTargets.model_validate_json(artifact_targets_json)
    return [
        Artifact(pkg=pkg, filename=target.filename, tag_pkg=target.release if target.release != pkg else None)
        for pkg, target in targets.pins.items()
    ]


def parse_artifacts(artifact_targets_json: str, skills_registry_json: str) -> list[Artifact]:
    return [*_release_artifacts(artifact_targets_json), *_skill_artifacts(skills_registry_json)]


ARTIFACTS = parse_artifacts(artifact_targets_path().read_text(), skills_registry_path().read_text())


def _sha256_of_chunks(chunks: Iterable[bytes]) -> str:
    h = hashlib.sha256()
    for chunk in chunks:
        h.update(chunk)
    return base64.b64encode(h.digest()).decode()


def url_sha256(url: str) -> str:
    with httpx.stream("GET", url, follow_redirects=True) as response:
        response.raise_for_status()
        return _sha256_of_chunks(response.iter_bytes(65536))
