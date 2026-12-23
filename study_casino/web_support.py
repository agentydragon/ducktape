"""WebSocket fan-out for the Study Casino app."""

import logging
from collections import defaultdict

from fastapi import WebSocket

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
