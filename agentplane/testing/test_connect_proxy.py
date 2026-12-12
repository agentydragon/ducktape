import asyncio

import pytest
import pytest_bazel

from agentplane.testing.connect_proxy import loopback_connect
from util.net import listen_tcp


@pytest.mark.parametrize("authority", ["other.invalid:443", "fixture.invalid:444"])
async def test_connect_rejects_a_different_host_or_port(authority: str) -> None:
    with listen_tcp() as peer:
        async with loopback_connect("fixture.invalid:443", port=peer.port) as address:
            host, port = address.rsplit(":", 1)
            reader, writer = await asyncio.open_connection(host, int(port))
            try:
                writer.write(f"CONNECT {authority} HTTP/1.1\r\n\r\n".encode())
                await writer.drain()
                assert (await reader.readline()).startswith(b"HTTP/1.1 403 ")
                peer.socket.setblocking(False)
                with pytest.raises(BlockingIOError):
                    peer.socket.accept()
            finally:
                writer.close()
                await writer.wait_closed()


if __name__ == "__main__":
    pytest_bazel.main()
