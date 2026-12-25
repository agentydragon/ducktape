"""One Chrome native messaging port per profile. Only the live desktop can use it."""

import asyncio
import json
import secrets
import struct
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, suppress
from pathlib import Path
from tempfile import TemporaryDirectory

from starlette.websockets import WebSocket, WebSocketDisconnect

# Chrome native messaging uses a native-endian uint32 length followed by JSON.
_LENGTH = struct.Struct("=I")
_LIMIT = 1024 * 1024


class KeyRelay:
    def __init__(self) -> None:
        self.connected = asyncio.Event()
        self._host: asyncio.StreamWriter | None = None
        self._viewer: WebSocket | None = None
        self._session: str | None = None

    @asynccontextmanager
    async def listen(self) -> AsyncIterator[str]:
        with TemporaryDirectory() as directory:
            path = str(Path(directory) / "host.sock")
            async with await asyncio.start_unix_server(self._connect, path) as server:
                try:
                    yield path
                finally:
                    server.close()
                    if self._host:
                        self._host.close()

    async def _connect(self, reader: asyncio.StreamReader, host: asyncio.StreamWriter) -> None:
        if self._host:
            host.close()
            return
        self._host = host
        self.connected.set()
        try:
            while True:
                (size,) = _LENGTH.unpack(await reader.readexactly(_LENGTH.size))
                if size > _LIMIT:
                    break
                message = json.loads(await reader.readexactly(size))
                viewer = self._viewer
                if viewer is not None and self._session and message.pop("session", None) == self._session:
                    try:
                        await viewer.send_json(message)
                    except WebSocketDisconnect:
                        # The native port belongs to Chrome and outlives individual viewers.
                        if viewer is self._viewer:
                            self.disconnect()
        except asyncio.IncompleteReadError, ConnectionError:
            pass
        finally:
            self.connected.clear()
            self._host = None
            host.close()
            if self._viewer is not None and self._session:
                viewer = self._viewer
                self.disconnect()
                with suppress(WebSocketDisconnect):
                    await viewer.send_json({"type": "unavailable"})

    def _send(self, message: dict[str, object]) -> None:
        if self._host and self._session:
            payload = json.dumps({**message, "session": self._session}).encode()
            self._host.write(_LENGTH.pack(len(payload)) + payload)

    async def receive(self, viewer: WebSocket, text: str) -> None:
        if len(text) > _LIMIT:
            return
        try:
            message = json.loads(text)
        except json.JSONDecodeError:
            return
        match message:
            case {"type": "enable"}:
                if not self.connected.is_set():
                    await viewer.send_json({"type": "unavailable"})
                    return
                self._viewer = viewer
                self._session = secrets.token_urlsafe()
                self._send({"type": "attach"})
            case {"type": "disable"}:
                self.disconnect()
            case {"type": "reply", "requestId": int(request_id), "responseJson": str() | None}:
                if viewer is self._viewer:
                    self._send({"type": "reply", "requestId": request_id, "responseJson": message["responseJson"]})

    def disconnect(self) -> None:
        self._send({"type": "detach"})
        self._session = None
        self._viewer = None
