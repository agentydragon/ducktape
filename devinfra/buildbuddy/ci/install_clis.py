"""Install the pinned BuildBuddy CLIs on the GitHub runner."""

import argparse
import base64
import hashlib
import json
import shutil
import sys
import tempfile
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import urlopen


def _download(url: str, path: Path) -> None:
    # urllib wraps connect and TLS handshake timeouts, but reads can time out directly.
    for attempt in range(2):
        try:
            with urlopen(url, timeout=60) as response, path.open("wb") as output:
                shutil.copyfileobj(response, output)
            return
        except (TimeoutError, URLError) as error:
            transient = (
                isinstance(error, TimeoutError)
                or (isinstance(error, HTTPError) and error.code in {502, 503, 504})
                or (isinstance(error, URLError) and isinstance(error.reason, TimeoutError))
            )
            if attempt or not transient:
                raise
            print(f"Transient download failure for {path.name}, retrying once: {error}", file=sys.stderr)


def install_clis(pins_path: Path, bin_dir: Path) -> None:
    pins = json.loads(pins_path.read_text())["pins"]
    bin_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=bin_dir) as temp_dir:
        staging = Path(temp_dir)
        names = ("bb", "bbapi")
        for name in names:
            pin = pins[name]
            expected_digest = base64.b64decode(pin["sha256"], validate=True)
            downloaded = staging / name
            _download(pin["url"], downloaded)
            with downloaded.open("rb") as source:
                if hashlib.file_digest(source, "sha256").digest() != expected_digest:
                    raise ValueError(f"{name} download does not match the pinned SHA-256")
            downloaded.chmod(0o755)

        for name in names:
            (staging / name).replace(bin_dir / name)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pins", type=Path, required=True)
    parser.add_argument("--bin-dir", type=Path, required=True)
    args = parser.parse_args()
    install_clis(args.pins, args.bin_dir)


if __name__ == "__main__":
    main()
