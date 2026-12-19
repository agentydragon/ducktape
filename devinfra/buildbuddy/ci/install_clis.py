"""Install the pinned BuildBuddy CLIs on the GitHub runner."""

import argparse
import base64
import hashlib
import json
import shutil
import sys
import tempfile
import time
from collections.abc import Callable, Sequence
from pathlib import Path
from urllib.error import URLError
from urllib.request import urlopen

# GitHub release downloads occasionally time out in the TLS handshake.
RETRY_DELAYS = (5, 15)


def download(url: str, destination: Path, *, retry_delays: Sequence[float], sleep: Callable[[float], None]) -> None:
    for delay in (*retry_delays, None):
        try:
            with urlopen(url, timeout=60) as response, destination.open("wb") as output:
                shutil.copyfileobj(response, output)
            return
        except (URLError, TimeoutError, ConnectionError) as error:
            if delay is None:
                raise
            print(f"::warning::Download of {url} failed, retrying in {delay}s: {error}", file=sys.stderr, flush=True)
            sleep(delay)


def install_clis(
    pins_path: Path,
    bin_dir: Path,
    *,
    retry_delays: Sequence[float] = RETRY_DELAYS,
    sleep: Callable[[float], None] = time.sleep,
) -> None:
    pins = json.loads(pins_path.read_text())["pins"]
    bin_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=bin_dir) as temp_dir:
        staging = Path(temp_dir)
        names = ("bb", "bbapi")
        for name in names:
            pin = pins[name]
            expected_digest = base64.b64decode(pin["sha256"], validate=True)
            downloaded = staging / name
            download(pin["url"], downloaded, retry_delays=retry_delays, sleep=sleep)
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
