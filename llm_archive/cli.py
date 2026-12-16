"""One archiver pass, configured from the environment (see `llm_archive.settings`)."""

from __future__ import annotations

import logging
from datetime import UTC, datetime

import boto3
from botocore.config import Config

from llm_archive.archiver import run
from llm_archive.borg import BorgRepository, find_pinned_borg_binary
from llm_archive.object_store import CONCURRENCY, ObjectStore
from llm_archive.settings import Settings


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    settings = Settings()
    borg = BorgRepository(binary=find_pinned_borg_binary(), location=settings.repository)
    borg.create_if_missing()
    run(
        store=ObjectStore(
            client=boto3.client(
                "s3", endpoint_url=settings.s3_endpoint_url, config=Config(max_pool_connections=CONCURRENCY)
            ),
            bucket=settings.bucket,
        ),
        borg=borg,
        settings=settings,
        now=datetime.now(UTC),
    )


if __name__ == "__main__":
    main()
