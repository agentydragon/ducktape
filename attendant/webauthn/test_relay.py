"""Exercise Chrome native messaging framing across an owner session change."""

import asyncio
import json
import struct
from unittest.mock import AsyncMock

import pytest
import pytest_bazel
from starlette.websockets import WebSocket

from attendant.webauthn.relay import KeyRelay, listen


async def command(reader: asyncio.StreamReader) -> dict[str, str]:
    (size,) = struct.unpack("=I", await reader.readexactly(4))
    message: dict[str, str] = json.loads(await reader.readexactly(size))
    return message


def emit(writer: asyncio.StreamWriter, **message: object) -> None:
    payload = json.dumps(message).encode()
    writer.write(struct.pack("=I", len(payload)) + payload)


async def test_enrollment_requires_a_dedicated_socket() -> None:
    relay = KeyRelay()
    with pytest.raises(ValueError, match="dedicated"):
        async with listen({"first": relay, "second": KeyRelay()}, enroll=True):
            pytest.fail("Shared enrollment accepted")
    async with listen({"first": relay}, enroll=True) as path, asyncio.timeout(3):
        reader, writer = await asyncio.open_unix_connection(path)
        assert await command(reader) == {"type": "enroll", "profile": "first"}
        assert not relay.connected.is_set()
        emit(writer, type="hello", profile="second")
        assert await reader.read() == b""
        writer.close()
        assert not relay.connected.is_set()


async def test_stop_closes_unidentified_port() -> None:
    async with asyncio.timeout(3):
        async with listen({"first": KeyRelay()}) as path:
            reader, writer = await asyncio.open_unix_connection(path)
            assert await command(reader) == {"type": "identify"}
        assert await reader.read() == b""
        writer.close()


async def test_shared_socket() -> None:
    first, second = KeyRelay(), KeyRelay()
    async with listen({"first": first, "second": second}) as path, asyncio.timeout(3):
        reader, writer = await asyncio.open_unix_connection(path)
        assert await command(reader) == {"type": "identify"}
        emit(writer, type="hello", profile="second")
        await second.connected.wait()
        invalid: list[dict[str, object]] = [
            {"type": "permission", "allowed": True},
            {"type": "hello"},
            {"type": "hello", "profile": "unknown"},
            {"type": "hello", "profile": "second"},
        ]
        for message in invalid:
            rejected, other = await asyncio.open_unix_connection(path)
            assert await command(rejected) == {"type": "identify"}
            emit(other, **message)
            assert await rejected.read() == b""
            other.close()
        assert not first.connected.is_set()
        assert second.connected.is_set()
        second.notify("reconcile")
        assert (await command(reader))["action"] == "reconcile"
        writer.close()


async def test_same_request_id_on_two_profiles() -> None:
    relays = {"first": KeyRelay(), "second": KeyRelay()}
    viewer = AsyncMock(spec=WebSocket)
    async with listen(relays) as path, asyncio.timeout(3):
        ports = {}
        sessions = {}
        for name, relay in relays.items():
            reader, writer = await asyncio.open_unix_connection(path)
            assert await command(reader) == {"type": "identify"}
            emit(writer, type="hello", profile=name)
            await relay.connected.wait()
            await relay.receive(viewer, '{"type":"enable"}')
            attach = await command(reader)
            sessions[name] = attach["session"]
            ports[name] = reader, writer
        assert sessions["first"] != sessions["second"]
        # The shared desktop broadcasts viewer frames. Only the originating
        # port may receive this response even if both used request ID 1.
        for relay in relays.values():
            await relay.receive(
                viewer,
                json.dumps({"type": "reply", "session": sessions["second"], "requestId": 1, "responseJson": "signed"}),
            )
            relay.disconnect()
        assert (await command(ports["first"][0]))["type"] == "detach"
        assert await command(ports["second"][0]) == {
            "type": "reply",
            "requestId": 1,
            "session": sessions["second"],
            "responseJson": "signed",
        }
        for _, writer in ports.values():
            writer.close()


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
    async with listen({"first": relay}, enroll=True) as path, asyncio.timeout(3):
        reader, writer = await asyncio.open_unix_connection(path)

        assert await command(reader) == {"type": "enroll", "profile": "first"}
        emit(writer, type="hello", profile="first")
        await relay.connected.wait()
        await relay.receive(former, '{"type":"enable"}')
        first = await command(reader)
        assert first["type"] == "attach"
        relay.disconnect()
        assert await command(reader) == {**first, "type": "detach"}
        await relay.receive(current, '{"type":"enable"}')
        second = await command(reader)
        assert second["session"] != first["session"]
        emit(writer, session=first["session"], type="get")
        emit(writer, session=second["session"], type="ready")
        writer.close()
        await writer.wait_closed()
        await disconnected.wait()
    former.send_json.assert_not_awaited()
    assert [call.args[0] for call in current.send_json.await_args_list] == [
        {"type": "ready", "profile": "first", "session": second["session"]},
        {"type": "unavailable"},
    ]


if __name__ == "__main__":
    pytest_bazel.main()
