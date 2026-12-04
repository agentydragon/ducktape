"""Visual tests collected from CI output records, before baseline comparison."""

from __future__ import annotations

import logging
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING

from devinfra.pr_visuals.image_storage import ImageSource
from devinfra.pr_visuals.metadata import ReviewIssue, ReviewResult
from devinfra.testing.output_records import output_key

if TYPE_CHECKING:
    pass

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class CollectedVariant:
    local_path: Path
    sha256: str
    results: list[ReviewResult]
    size: int | None = None

    @property
    def cas_source(self) -> ImageSource:
        source = self.results[0]
        if source.uri is None:
            raise ValueError(f"screenshot {self.sha256} has no BuildBuddy CAS URI")
        return ImageSource(source.uri, source.invocation, self.size)


@dataclass(frozen=True)
class ImageMaterialization:
    """Candidate digests intentionally left in CAS until the image upload barrier."""

    cas_only_digests: frozenset[str]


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
