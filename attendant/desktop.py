"""Attach x11vnc to one authenticated viewer without opening a listening port."""

import asyncio
import socket
from contextlib import suppress

from starlette.websockets import WebSocket, WebSocketDisconnect

from attendant.config import DesktopTimeout
from attendant.webauthn.relay import KeyRelay


async def serve_desktop(client: WebSocket, display: str, keys: list[KeyRelay], limits: DesktopTimeout) -> bool:
    """Return True on explicit exit or idle expiry. Allow reconnection on transport loss."""
    finished = False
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

        # RFB traffic includes automatic framebuffer requests even when nobody
        # is present. Only the viewer's explicit input notifications count.
        activity = asyncio.Event()
        confirmed = asyncio.Event()

        async def idle() -> None:
            nonlocal finished
            while True:
                activity.clear()
                with suppress(TimeoutError):
                    await asyncio.wait_for(activity.wait(), limits.idle_seconds)
                    continue
                confirmed.clear()
                try:
                    # A stalled viewer must not block the timeout while sending the prompt.
                    async with asyncio.timeout(limits.confirmation_seconds):
                        await client.send_json({"type": "idle", "seconds": limits.confirmation_seconds})
                        await confirmed.wait()
                except TimeoutError:
                    finished = True
                    return

        async def inbound() -> None:
            nonlocal finished
            while True:
                frame = await client.receive()
                if frame["type"] == "websocket.disconnect":
                    return
                match frame.get("text"):
                    case None:
                        await loop.sock_sendall(parent, frame["bytes"])
                    case "exit":
                        finished = True
                        return
                    case "activity":
                        activity.set()
                    case "stay":
                        confirmed.set()
                    case text:
                        for relay in keys:
                            await relay.receive(client, text)

        async def outbound() -> None:
            while data := await loop.sock_recv(parent, 65536):
                await client.send_bytes(data)

        try:
            async with asyncio.TaskGroup() as group:
                tasks = [group.create_task(inbound()), group.create_task(outbound()), group.create_task(idle())]
                _, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
                for task in pending:
                    task.cancel()
        except* WebSocketDisconnect, ConnectionError:
            pass
        finally:
            with suppress(ProcessLookupError):
                process.kill()
            await process.wait()
    return finished
