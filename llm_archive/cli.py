"""One archiver pass, configured from the environment (see `llm_archive.settings`).

`days` archives a prefix's `YYYY/MM/DD/` day folders one archive per day (`archiver.run`); `prefix`
archives a whole retired prefix as one archive (`archiver.run_prefix`).
"""

from __future__ import annotations

import argparse
import logging
import signal
from datetime import UTC, datetime

import boto3
from botocore.config import Config

from llm_archive.archiver import run, run_prefix
from llm_archive.borg import BorgRepository, find_pinned_borg_binary
from llm_archive.object_store import CONCURRENCY, ObjectStore, RateLimiter
from llm_archive.settings import PrefixSettings, Settings


def main() -> None:
    # As a container's PID 1, Python would ignore SIGTERM. Raising KeyboardInterrupt instead
    # unwinds through `BorgRepository`, which stops Borg cleanly before the pod is killed.
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=["days", "prefix"])
    command = parser.parse_args().command
    settings = Settings() if command == "days" else PrefixSettings()
    borg = BorgRepository(binary=find_pinned_borg_binary(), location=settings.repository)
    borg.create_if_missing()
    store = ObjectStore(
        client=boto3.client(
            "s3", endpoint_url=settings.s3_endpoint_url, config=Config(max_pool_connections=CONCURRENCY)
        ),
        bucket=settings.bucket,
        byte_limiter=RateLimiter(per_second=settings.max_read_bytes_per_second),
        get_limiter=(
            None if settings.max_gets_per_second is None else RateLimiter(per_second=settings.max_gets_per_second)
        ),
    )
    match settings:
        case Settings():
            run(store=store, borg=borg, settings=settings, now=datetime.now(UTC))
        case PrefixSettings():
            run_prefix(store=store, borg=borg, settings=settings, now=datetime.now(UTC))


if __name__ == "__main__":
    main()
