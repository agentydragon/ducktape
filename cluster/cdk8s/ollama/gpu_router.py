"""Serialize access to wyrm2's GPU pair across TabbyAPI and llama.cpp."""

from __future__ import annotations

import asyncio
import json
import logging
import os
import shlex
import signal
import sys
from asyncio.subprocess import Process

from aiohttp import ClientError, ClientSession, ClientTimeout, DummyCookieJar, web

_TABBY = "http://127.0.0.1:5001"
_LLAMA = "http://127.0.0.1:5002"
_WEIGHTS = "/qwen4/UD-Q5_K_XL/Qwen4-35B-A3B-UD-Q5_K_XL-00001-of-00002.gguf"
_LOGGER = logging.getLogger(__name__)
_LLAMA_COMMAND = shlex.split(
    "/llama/llama-server --host 127.0.0.1 --port 5002 --alias qwen4 --no-webui "
    "-ngl all -sm layer -ts 46,54 --fit off --load-mode mmap --lazy-mode off -ot per_layer_token_embd=CPU "
    "-fa on -ctk q8_0 -ctv q8_0 -c 1048576 -np 1 --jinja --cache-ram 0 "
    "--reasoning-effort high --temp 1 --top-p 0.95 --top-k 20 --min-p 0 --presence-penalty 0 --repeat-penalty 1"
)
_HOP_HEADERS = {"connection", "keep-alive", "transfer-encoding", "upgrade", "te", "trailer", "host", "content-length"}


async def _stop(process: Process) -> None:
    if process.returncode is None:
        process.terminate()
        try:
            await asyncio.wait_for(process.wait(), timeout=15)
        except TimeoutError:
            process.kill()
            await process.wait()


class Router:
    def __init__(self, client: ClientSession) -> None:
        self.client = client
        self.lock = asyncio.Lock()
        self.llama: Process | None = None

    def application(self) -> web.Application:
        # A million tokens of code can exceed aiohttp's default one MiB body limit.
        app = web.Application(client_max_size=64 * 1024 * 1024)
        app.router.add_route("*", "/{path:.*}", self.handle)
        return app

    async def stop_llama(self) -> None:
        if self.llama is not None:
            await _stop(self.llama)
            self.llama = None

    async def start_llama(self) -> None:
        if self.llama is not None and self.llama.returncode is None:
            return

        async with self.client.get(f"{_TABBY}/v1/status", raise_for_status=True) as response:
            status = await response.json()
        if status["jobs"]:
            raise web.HTTPServiceUnavailable(text="TabbyAPI still has active jobs")
        if status["model"]:
            async with self.client.post(f"{_TABBY}/v1/model/unload", raise_for_status=True) as response:
                await response.read()

        env = os.environ.copy()
        env["LD_LIBRARY_PATH"] = "/llama:" + env.get("LD_LIBRARY_PATH", "/usr/local/cuda/lib64")
        process = await asyncio.create_subprocess_exec(*_LLAMA_COMMAND, "-m", _WEIGHTS, env=env)
        try:
            async with asyncio.timeout(600):
                while process.returncode is None:
                    try:
                        async with self.client.get(f"{_LLAMA}/health") as response:
                            if response.status == 200:
                                self.llama = process
                                return
                    except ClientError:
                        pass  # Still binding the listener.
                    await asyncio.sleep(0.5)
            raise web.HTTPServiceUnavailable(text=f"llama-server exited during startup ({process.returncode})")
        finally:
            if self.llama is not process:
                await _stop(process)

    async def forward(self, request: web.Request, base: str) -> web.StreamResponse:
        headers = {k: v for k, v in request.headers.items() if k.lower() not in _HOP_HEADERS}
        async with self.client.request(
            request.method,
            base + request.rel_url.raw_path_qs,
            data=await request.read(),
            headers=headers,
            allow_redirects=False,
        ) as upstream:
            response = web.StreamResponse(
                status=upstream.status,
                headers={k: v for k, v in upstream.headers.items() if k.lower() not in _HOP_HEADERS},
            )
            await response.prepare(request)
            async for chunk in upstream.content.iter_any():
                await response.write(chunk)
            await response.write_eof()
            return response

    async def handle(self, request: web.Request) -> web.StreamResponse:
        try:
            # Probes, metrics, operator status and cancellation must work during generation.
            if request.method in {"GET", "HEAD"} or request.path.startswith("/v1/status/jobs/"):
                return await self.forward(request, _TABBY)

            qwen4 = False
            if request.path == "/v1/chat/completions":
                try:
                    body = await request.json()
                except (json.JSONDecodeError, UnicodeDecodeError) as exc:
                    raise web.HTTPBadRequest(text="Invalid JSON") from exc
                qwen4 = isinstance(body, dict) and body.get("model") == "qwen4"

            # Keep the lock until the final SSE chunk. Tabby's inline loader alone
            # only serializes weight changes, leaving an interval before generation.
            async with self.lock:
                if request.transport is None or request.transport.is_closing():
                    raise web.HTTPServiceUnavailable(text="Client left the queue")
                if qwen4:
                    await self.start_llama()
                    return await self.forward(request, _LLAMA)
                await self.stop_llama()
                return await self.forward(request, _TABBY)
        except (ClientError, OSError) as exc:
            _LOGGER.warning("Local inference backend unavailable: %s", exc)
            raise web.HTTPBadGateway(text="Local inference backend unavailable") from exc


async def main() -> None:
    shutdown = asyncio.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        asyncio.get_running_loop().add_signal_handler(sig, shutdown.set)
    async with ClientSession(
        timeout=ClientTimeout(total=None, sock_connect=5, sock_read=900),
        auto_decompress=False,
        cookie_jar=DummyCookieJar(),
    ) as client:
        router = Router(client)
        runner = web.AppRunner(router.application(), access_log=None, auto_decompress=False, shutdown_timeout=10)
        tabby = await asyncio.create_subprocess_exec(sys.executable, "main.py", "--host", "127.0.0.1", "--port", "5001")
        try:
            await runner.setup()
            await web.TCPSite(runner, "0.0.0.0", 5000).start()
            async with asyncio.TaskGroup() as tasks:
                exited = tasks.create_task(tabby.wait())
                stopping = tasks.create_task(shutdown.wait())
                await asyncio.wait([exited, stopping], return_when=asyncio.FIRST_COMPLETED)
                stopping.cancel()
                exited.cancel()
        finally:
            await runner.cleanup()
            await router.stop_llama()
            await _stop(tabby)


if __name__ == "__main__":
    asyncio.run(main())
