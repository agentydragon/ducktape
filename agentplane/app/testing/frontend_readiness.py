"""Readiness check for the static frontend behind the test ingress."""

import asyncio

import httpx


async def wait_for_frontend(upstream: str) -> None:
    async with asyncio.timeout(30), httpx.AsyncClient(timeout=2) as client:
        while True:
            try:
                response = await client.get(f"{upstream}/healthz")
            # Docker can publish the port before nginx can answer: connections may be
            # refused, reset, or closed before HTTP response headers arrive.
            except httpx.TransportError:
                await asyncio.sleep(0.1)
                continue
            response.raise_for_status()
            return
