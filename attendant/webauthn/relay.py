"""One Chrome native messaging port per profile. Only the live desktop can forward keys."""

import asyncio
import json
import logging
import secrets
import struct
from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import asynccontextmanager, suppress
from pathlib import Path
from tempfile import TemporaryDirectory

from starlette.websockets import WebSocket, WebSocketDisconnect

# Chrome native messaging uses a native-endian uint32 length followed by JSON.
_LENGTH = struct.Struct("=I")
_LIMIT = 1024 * 1024
_RESPONSE_LIMIT = 5 * _LIMIT


logger = logging.getLogger(__name__)


def _write(host: asyncio.StreamWriter, message: dict[str, object]) -> None:
    payload = json.dumps(message).encode()
    host.write(_LENGTH.pack(len(payload)) + payload)


async def _read(reader: asyncio.StreamReader, limit: int) -> dict[str, object]:
    (size,) = _LENGTH.unpack(await reader.readexactly(_LENGTH.size))
    if size > limit:
        raise ValueError("Oversized native message")
    message = json.loads(await reader.readexactly(size))
    if not isinstance(message, dict):
        raise ValueError("Invalid native message")
    return message


@asynccontextmanager
async def listen(profiles: Mapping[str, KeyRelay], *, enroll: bool = False) -> AsyncIterator[str]:
    """Only a dedicated Chrome process may bind a fresh extension to a profile."""
    if enroll and len(profiles) != 1:
        raise ValueError("Enrollment requires a dedicated browser")

    # Uvicorn's uvloop lacks Server.close_clients(). Track ports even
    # during the handshake so stopping a profile closes every connection.
    clients: set[asyncio.StreamWriter] = set()
    closing = False

    async def accept(reader: asyncio.StreamReader, host: asyncio.StreamWriter) -> None:
        clients.add(host)
        try:
            if closing:
                return
            _write(host, {"type": "enroll", "profile": next(iter(profiles))} if enroll else {"type": "identify"})
            async with asyncio.timeout(10):
                hello = await _read(reader, 1024)
            name = hello.get("profile")
            if hello.get("type") != "hello" or not isinstance(name, str) or name not in profiles:
                logger.warning("Rejected unenrolled or unexpected Chrome profile")
                return
            await profiles[name].connect(name, reader, host)
        except asyncio.IncompleteReadError, ConnectionError, TimeoutError, ValueError:
            pass
        finally:
            clients.discard(host)
            host.close()

    with TemporaryDirectory() as directory:
        path = str(Path(directory) / "host.sock")
        async with await asyncio.start_unix_server(accept, path) as server:
            try:
                yield path
            finally:
                closing = True
                server.close()
                for host in clients:
                    host.close()


class KeyRelay:
    def __init__(self, event: Callable[[dict[str, object]], None] | None = None) -> None:
        self.event = event
        self.pending: dict[str, asyncio.Future[dict[str, str]]] = {}
        self.connected = asyncio.Event()
        self.scripts_allowed: bool | None = None
        self._host: asyncio.StreamWriter | None = None
        self._viewer: WebSocket | None = None
        self._session: str | None = None

    async def connect(self, name: str, reader: asyncio.StreamReader, host: asyncio.StreamWriter) -> None:
        if self._host:
            logger.warning("Rejected duplicate Chrome profile connection")
            return
        self._host = host
        self.connected.set()
        try:
            while True:
                message = await _read(reader, _RESPONSE_LIMIT)
                if message.get("type") == "result":
                    key = message.get("id")
                    future = self.pending.get(key) if isinstance(key, str) else None
                    if future and not future.done():
                        result = message.get("result")
                        if isinstance(result, dict):
                            future.set_result(result)
                        else:
                            future.set_exception(ConnectionError("Invalid extension result"))
                    continue
                if message.get("type") in ("permission", "state", "tabs"):
                    if message["type"] == "permission":
                        if not isinstance(allowed := message.get("allowed"), bool):
                            continue
                        self.scripts_allowed = allowed
                    if self.event:
                        self.event(message)
                    continue
                viewer = self._viewer
                if viewer is not None and self._session and message.get("session") == self._session:
                    try:
                        await viewer.send_json({**message, "profile": name})
                    except WebSocketDisconnect:
                        # The native port belongs to Chrome and outlives individual viewers.
                        if viewer is self._viewer:
                            self.disconnect()
        finally:
            self.connected.clear()
            self.scripts_allowed = None
            self._host = None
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
            _write(self._host, {**message, "session": self._session})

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
            case {"type": "reply", "session": str(session), "requestId": int(request_id), "responseJson": str() | None}:
                if viewer is self._viewer and session == self._session:
                    self._send({"type": "reply", "requestId": request_id, "responseJson": message["responseJson"]})

    def disconnect(self) -> None:
        self._send({"type": "detach"})
        self._session = None
        self._viewer = None
