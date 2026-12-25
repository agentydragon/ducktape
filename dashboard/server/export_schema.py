"""Generate Dashboard browser types from the same handlers as the server."""

import argparse
import json

from fastapi import FastAPI, Request

from dashboard.aiquota.collector import SnapshotFeed
from dashboard.aiquota.models import QuotaSnapshot
from dashboard.server import quota, spend


class _UnusedFetcher:
    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
        raise NotImplementedError("schema export never fetches quotas")


async def _authorize(_request: Request) -> None:
    raise NotImplementedError("schema export serves no requests")


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("section", choices=("quota", "spend"))
    section = parser.parse_args().section
    app = FastAPI(title=f"Dashboard {section}")
    if section == "quota":
        app.include_router(quota.create_router(authorize=_authorize, feed=SnapshotFeed(_UnusedFetcher())))
    else:
        app.include_router(spend.build_router(authorize=_authorize, authorize_summary=_authorize))
    print(json.dumps(app.openapi(), indent=2))


if __name__ == "__main__":
    main()
