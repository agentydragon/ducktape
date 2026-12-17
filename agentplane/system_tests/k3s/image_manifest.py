"""Grouped OCI layouts from the K3s image_manifest rule."""

import json
import os
from pathlib import Path


class ImageManifest:
    def __init__(self, runfiles_root: Path) -> None:
        self._root = runfiles_root
        # Keep runfiles-relative paths for portable diagnostic artifacts.
        self.groups: dict[str, dict[str, str]] = json.loads(
            (self._root / os.environ["K3S_IMAGE_MANIFEST_RLOCATION"]).read_text()
        )

    def layouts(self, group: str) -> dict[str, Path]:
        return {reference: self._root / path for reference, path in self.groups[group].items()}
