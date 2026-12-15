"""Visual tests collected from CI output records, before baseline comparison."""

from __future__ import annotations

from dataclasses import dataclass, field
from pathlib import Path

from devinfra.pr_visuals.image_storage import ImageSource
from devinfra.pr_visuals.metadata import ReviewIssue, ReviewResult
from devinfra.testing.output_records import output_key


@dataclass(frozen=True)
class CollectedVariant:
    local_path: Path
    sha256: str
    results: list[ReviewResult]
    size: int | None = None

    @property
    def cas_source(self) -> ImageSource | None:
        source = self.results[0] if self.results else None
        if source is None or source.uri is None:
            return None
        return ImageSource(source.uri, source.invocation, self.size)


@dataclass(frozen=True)
class ImageMaterialization:
    """One CAS source per remote digest and the subset deferred until upload."""

    cas_only_digests: frozenset[str]
    sources: dict[str, ImageSource]


@dataclass(frozen=True)
class CollectedAsset:
    case_id: str
    checkpoint: str | None
    role: str
    label: str
    variants: list[CollectedVariant]

    @property
    def review_filename(self) -> str:
        return f"{output_key(self.case_id, self.checkpoint, self.role)}.png"


@dataclass(frozen=True)
class CollectedVisualTest:
    target_label: str
    slug: str
    title: str
    assets: list[CollectedAsset]
    configuration: str | None
    issues: list[ReviewIssue]
    notices: list[ReviewIssue] = field(default_factory=list)
