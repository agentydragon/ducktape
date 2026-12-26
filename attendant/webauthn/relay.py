"""One Chrome native messaging port per profile. Only the live desktop can forward keys."""

import asyncio
import json
import secrets
import struct
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager, suppress
from pathlib import Path
from tempfile import TemporaryDirectory

from starlette.websockets import WebSocket, WebSocketDisconnect

# Chrome native messaging uses a native-endian uint32 length followed by JSON.
_LENGTH = struct.Struct("=I")
_LIMIT = 1024 * 1024
_RESPONSE_LIMIT = 5 * _LIMIT


class KeyRelay:
    def __init__(self, event: Callable[[dict[str, object]], None] | None = None) -> None:
        self.event = event
        self.pending: dict[str, asyncio.Future[dict[str, str]]] = {}
        self.connected = asyncio.Event()
        self.scripts_allowed: bool | None = None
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
                if size > _RESPONSE_LIMIT:
                    break
                message = json.loads(await reader.readexactly(size))
                if message.get("type") == "result":
                    future = self.pending.get(message.get("id"))
                    if future and not future.done():
                        future.set_result(message.get("result"))
                    continue
                if message.get("type") in ("permission", "state", "tabs"):
                    if message["type"] == "permission":
                        if not isinstance(message.get("allowed"), bool):
                            continue
                        self.scripts_allowed = message["allowed"]
                    if self.event:
                        self.event(message)
                    continue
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
            self.scripts_allowed = None
            self._host = None
            host.close()
            for future in self.pending.values():
                if not future.done():
                    future.set_exception(ConnectionError("Extension disconnected"))
            if self.event:
                self.event({"type": "disconnected"})
            if self._viewer is not None and self._session:
                viewer = self._viewer
                self.disconnect()
                with suppress(WebSocketDisconnect):
                    await viewer.send_json({"type": "unavailable"})

    def notify(self, action: str, **kwargs: object) -> None:
        if self.connected.is_set():
            self._send({"type": "command", "action": action, **kwargs})

    async def request(self, action: str, *, deadline_seconds: float = 10, **kwargs: object) -> dict[str, str]:
        if not self.connected.is_set():
            raise ConnectionError("Extension unavailable")
        key = secrets.token_hex(16)
        future: asyncio.Future[dict[str, str]] = asyncio.get_running_loop().create_future()
        self.pending[key] = future
        try:
            self.notify(action, id=key, **kwargs)
            async with asyncio.timeout(deadline_seconds):
                result = await future
                if not isinstance(result, dict) or (action != "read" and "error" in result):
                    raise ConnectionError("Extension command failed")
                return result
        finally:
            del self.pending[key]

    def _send(self, message: dict[str, object]) -> None:
        if self._host and (self._session or message["type"] == "command"):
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
