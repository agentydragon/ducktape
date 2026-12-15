"""WebSocket fan-out and static-file serving for the Study Casino app."""

import logging
import os
from collections import defaultdict
from collections.abc import MutableMapping
from pathlib import Path
from typing import Any

from fastapi import Response, WebSocket
from fastapi.staticfiles import StaticFiles

logger = logging.getLogger(__name__)


class WSManager:
    """Per-user WebSocket registry for state_changed fan-out."""

    def __init__(self) -> None:
        self._connections: dict[str, set[WebSocket]] = defaultdict(set)

    def add(self, username: str, ws: WebSocket) -> None:
        self._connections[username].add(ws)

    def remove(self, username: str, ws: WebSocket) -> None:
        self._connections[username].discard(ws)

    async def push(self, username: str, message: dict) -> None:
        """Fan out `message` to every connected client for `username`."""
        dead: list[WebSocket] = []
        for ws in list(self._connections.get(username, ())):
            try:
                await ws.send_json(message)
            except Exception:
                logger.warning("ws push failed for user=%s; dropping connection", username, exc_info=True)
                dead.append(ws)
        for ws in dead:
            self._connections[username].discard(ws)


class CasinoStaticFiles(StaticFiles):
    """Static serving with an uncacheable SPA shell.

    Bazel normalizes output mtimes, and Vite's `index.html` can keep the same
    byte size when only the hashed bundle name changes. Serving the shell
    without validators avoids false 304s that keep an old bundle URL alive.
    """

    def file_response(
        self,
        full_path: str | os.PathLike[str],
        stat_result: os.stat_result,
        scope: MutableMapping[str, Any],
        status_code: int = 200,
    ) -> Response:
        path = Path(full_path)
        if path.name == "index.html":
            return Response(
                content=path.read_bytes(),
                headers={"Cache-Control": "no-store"},
                media_type="text/html",
                status_code=status_code,
            )
        return super().file_response(full_path, stat_result, scope, status_code=status_code)
