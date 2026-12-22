"""Connect server streams for tests using an authenticated HTTPX client."""

from __future__ import annotations

import json
import struct
from collections.abc import AsyncGenerator, AsyncIterator, Mapping
from contextlib import asynccontextmanager
from typing import Any

import httpx
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message

from agentplane.app.testing.connect import procedure


class ConnectStreamError(RuntimeError):
    """A terminal Connect error frame from a server stream."""

    def __init__(self, error: dict[str, Any]) -> None:
        self.error = error
        self.code = error.get("code", "unknown")
        super().__init__(error.get("message", "Connect stream failed"))


def encode_frame(message: Mapping[str, object], flags: int = 0) -> bytes:
    payload = json.dumps(message, separators=(",", ":")).encode()
    return frame(payload, flags)


def frame(payload: bytes, flags: int = 0) -> bytes:
    return bytes([flags]) + struct.pack(">I", len(payload)) + payload


@asynccontextmanager
async def rpc_stream(
    client: httpx.AsyncClient,
    service: str,
    method: str,
    payload: dict[str, Any] | Message | None = None,
    *,
    binary: bool = False,
    **kwargs: Any,
) -> AsyncIterator[httpx.Response]:
    """Open a framed server stream. EndStream always uses JSON."""
    headers = httpx.Headers(kwargs.pop("headers", None))
    headers["Connect-Protocol-Version"] = "1"
    if binary:
        if not isinstance(payload, Message):
            raise TypeError("Binary streams require a protobuf request")
        headers["Content-Type"] = "application/connect+proto"
        framed = frame(payload.SerializeToString())
    else:
        headers["Content-Type"] = "application/connect+json"
        framed = encode_frame(MessageToDict(payload) if isinstance(payload, Message) else payload or {})
    headers["Accept"] = headers["Content-Type"]
    async with client.stream("POST", procedure(service, method), content=framed, headers=headers, **kwargs) as response:
        yield response


async def results(response: httpx.Response) -> AsyncGenerator[dict[str, Any]]:
    async for data in data_frames(response):
        yield json.loads(data)


async def data_frames(response: httpx.Response) -> AsyncGenerator[bytes]:
    """Yield Connect data frames and raise for an error in the EndStream frame."""
    pending = bytearray()
    ended = False
    async for chunk in response.aiter_bytes():
        pending.extend(chunk)
        while len(pending) >= 5:
            flags = pending[0]
            length = struct.unpack(">I", pending[1:5])[0]
            if len(pending) < 5 + length:
                break
            data = bytes(pending[5 : 5 + length])
            del pending[: 5 + length]
            if flags == 0:
                yield data
            elif flags == 2:
                message = json.loads(data)
                if "error" in message:
                    raise ConnectStreamError(message["error"])
                ended = True
                break
            else:
                raise ValueError(f"Unsupported Connect stream frame flags: {flags}")
        if ended:
            break
    if not ended:
        detail = "incomplete frame" if pending else "missing EndStream frame"
        raise ValueError(f"Connect stream ended with {detail}")
