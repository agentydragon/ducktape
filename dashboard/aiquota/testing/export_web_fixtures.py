"""Emit browser scenarios from the same Python view served by the API."""

import argparse
import json
from pathlib import Path

from dashboard.aiquota.testing.quota_fixtures import fixture_paths, load_quota_view_fixture


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--scenes", type=Path, required=True, help="Where to write the /api/quota/v1/quotas payload per scene"
    )
    args = parser.parse_args()

    scenes = {name: load_quota_view_fixture(path) for name, path in fixture_paths().items()}
    args.scenes.parent.mkdir(parents=True, exist_ok=True)
    args.scenes.write_text(json.dumps(scenes, indent=2, sort_keys=True) + "\n")


if __name__ == "__main__":
    main()
