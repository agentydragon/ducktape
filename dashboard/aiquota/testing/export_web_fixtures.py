"""Write the API views that the browser dashboard's visual suites mount."""

import argparse
import json
from pathlib import Path

from dashboard.aiquota.testing.quota_fixtures import (
    BANKED_RESET_CASES,
    fixture_paths,
    load_quota_view_fixture,
    meter_quota_view,
)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    directory = parser.parse_args().directory
    for name, data in {
        "scenes": {name: load_quota_view_fixture(path) for name, path in fixture_paths().items()},
        "banked_resets": {
            f"banked_resets_{scenario}": {"default_visible": visible, "known": known}
            for scenario, visible, known in BANKED_RESET_CASES
        },
        # By the 5h window's used percentage.
        "meter": {str(usage): meter_quota_view(usage).model_dump(mode="json") for usage in (-5, 0, 99.9, 100, 105)},
    }.items():
        (directory / f"{name}.json").write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")


if __name__ == "__main__":
    main()
