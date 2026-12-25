"""Attach x11vnc to one authenticated viewer without opening a listening port."""

import asyncio
import socket
from contextlib import suppress

from starlette.websockets import WebSocket, WebSocketDisconnect


async def serve_desktop(client: WebSocket, display: str) -> None:
    parent, child = socket.socketpair()
    with parent, child:
        process = await asyncio.create_subprocess_exec(
            "x11vnc",
            "-inetd",
            "-display",
            display,
            "-nopw",
            "-quiet",
            "-noxdamage",
            "-noshm",
            "-xkb",
            stdin=child.fileno(),
            stdout=child.fileno(),
        )
        child.close()
        parent.setblocking(False)
        loop = asyncio.get_running_loop()

        async def inbound() -> None:
            async for data in client.iter_bytes():
                await loop.sock_sendall(parent, data)

        async def outbound() -> None:
            while data := await loop.sock_recv(parent, 65536):
                await client.send_bytes(data)

        try:
            async with asyncio.TaskGroup() as group:
                tasks = [group.create_task(inbound()), group.create_task(outbound())]
                _, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
                for task in pending:
                    task.cancel()
        except* WebSocketDisconnect, ConnectionError:
            pass
        finally:
            with suppress(ProcessLookupError):
                process.kill()
            await process.wait()
