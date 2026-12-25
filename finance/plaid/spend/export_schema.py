"""Print the Plaid Spend API's OpenAPI schema for frontend type generation."""

import json

from fastapi import FastAPI, Request

from finance.plaid.spend.app import build_router


def main() -> None:
    async def authorize(_request: Request) -> None:
        raise NotImplementedError("schema export serves no requests")

    app = FastAPI(title="Spending API")
    app.include_router(build_router(authorize=authorize, authorize_summary=authorize))
    print(json.dumps(app.openapi(), indent=2))


if __name__ == "__main__":
    main()
