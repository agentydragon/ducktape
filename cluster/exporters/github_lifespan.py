"""Shared lifespan for exporters that poll GitHub with an `httpx` client."""

from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager

import httpx
from fastapi import FastAPI


def github_client_lifespan(
    transport: httpx.AsyncBaseTransport | None = None,
) -> Callable[[FastAPI], AsyncIterator[None]]:
    """Lifespan storing an `httpx` client on `app.state.github_client` for the app's lifetime."""

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        async with httpx.AsyncClient(transport=transport, timeout=10) as client:
            app.state.github_client = client
            yield

    return lifespan
