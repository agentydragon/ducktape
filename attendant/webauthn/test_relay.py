"""Exercise Chrome native messaging framing across an owner session change."""

import asyncio
import json
import struct
from unittest.mock import AsyncMock

import pytest_bazel
from starlette.websockets import WebSocket

from attendant.webauthn.relay import KeyRelay


async def test_desktop_lifetime() -> None:
    relay = KeyRelay()
    former = AsyncMock(spec=WebSocket)
    current = AsyncMock(spec=WebSocket)
    disconnected = asyncio.Event()

    async def observe(message: dict[str, str]) -> None:
        if message["type"] == "unavailable":
            disconnected.set()

    current.send_json.side_effect = observe
    await relay.receive(former, '{"type":"enable"}')
    former.send_json.assert_awaited_once_with({"type": "unavailable"})
    former.reset_mock()
    async with relay.listen() as path, asyncio.timeout(3):
        reader, writer = await asyncio.open_unix_connection(path)

        async def command() -> dict[str, str]:
            (size,) = struct.unpack("=I", await reader.readexactly(4))
            message: dict[str, str] = json.loads(await reader.readexactly(size))
            return message

        def emit(session: str, kind: str) -> None:
            payload = json.dumps({"session": session, "type": kind}).encode()
            writer.write(struct.pack("=I", len(payload)) + payload)

        await relay.connected.wait()
        await relay.receive(former, '{"type":"enable"}')
        first = await command()
        assert first["type"] == "attach"
        relay.disconnect()
        assert await command() == {**first, "type": "detach"}
        await relay.receive(current, '{"type":"enable"}')
        second = await command()
        assert second["session"] != first["session"]
        emit(first["session"], "get")
        emit(second["session"], "ready")
        writer.close()
        await writer.wait_closed()
        await disconnected.wait()
    former.send_json.assert_not_awaited()
    assert [call.args[0] for call in current.send_json.await_args_list] == [{"type": "ready"}, {"type": "unavailable"}]


if __name__ == "__main__":
    pytest_bazel.main()
