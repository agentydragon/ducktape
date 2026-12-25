"""Browser CDP transport. Only tabs created by new_tab get a debugging session."""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, suppress
from dataclasses import dataclass
from typing import Any

from websockets.asyncio.client import ClientConnection, connect
from websockets.exceptions import WebSocketException


class CDPError(Exception):
    """Chrome rejected a command or its target disappeared."""


@dataclass
class _Pending:
    session: str | None
    method: str
    result: asyncio.Future[dict[str, Any]]


class Browser:
    def __init__(self, socket: ClientConnection):
        self.socket = socket
        self.sequence = 0
        self.pending: dict[int, _Pending] = {}
        self.tabs: dict[str, Tab] = {}
        self.disconnected = asyncio.Event()

    @classmethod
    @asynccontextmanager
    async def connect(cls, endpoint: str) -> AsyncIterator[Browser]:
        async with connect(endpoint, proxy=None, max_size=32 * 1024 * 1024, close_timeout=2) as socket:
            browser = cls(socket)
            reader = asyncio.create_task(browser._read())
            try:
                yield browser
            finally:
                await socket.close()
                await reader

    async def send(self, method: str, *, session: str | None = None, **params: object) -> dict[str, Any]:
        if self.disconnected.is_set():
            raise CDPError("Disconnected")
        self.sequence += 1
        key = self.sequence
        command: dict[str, object] = {"id": key, "method": method, "params": params}
        if session:
            command["sessionId"] = session
        future: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self.pending[key] = _Pending(session, method, future)
        try:
            await self.socket.send(json.dumps(command))
            return await future
        except WebSocketException as exc:
            raise CDPError("Disconnected") from exc
        finally:
            self.pending.pop(key, None)

    def _detach(self, session: str) -> None:
        tab = self.tabs.pop(session, None)
        if tab:
            tab.closed = True
            tab.loaded.set()
        for call in self.pending.values():
            if call.session == session and not call.result.done():
                call.result.set_exception(CDPError("Tab detached"))

    async def _read(self) -> None:
        try:
            async for raw in self.socket:
                message = json.loads(raw)
                if "id" in message:
                    pending = self.pending.get(message["id"])
                    if pending and not pending.result.done():
                        future = pending.result
                        if "error" in message:
                            future.set_exception(CDPError(f"{pending.method} rejected"))
                        else:
                            future.set_result(message["result"])
                    continue
                self._event(message)
        except WebSocketException:
            pass
        finally:
            self.disconnected.set()
            for session in list(self.tabs):
                self._detach(session)
            for call in self.pending.values():
                if not call.result.done():
                    call.result.set_exception(CDPError("Disconnected"))

    def _event(self, message: dict[str, Any]) -> None:
        method = message["method"]
        params = message.get("params", {})
        session = message.get("sessionId")
        if method == "Target.detachedFromTarget":
            self._detach(params["sessionId"])
            return
        if session is None or session not in self.tabs:
            return
        tab = self.tabs[session]
        if method in ("Inspector.detached", "Inspector.targetCrashed"):
            self._detach(session)
        elif method == "Page.frameNavigated" and "parentId" not in params["frame"]:
            tab.url = params["frame"]["url"]
            tab.document += 1
            # Restoring a cached document doesn't fire DOMContentLoaded again.
            if params.get("type") == "BackForwardCacheRestore":
                tab.loaded.set()
            else:
                tab.loaded.clear()
            # A frozen document can keep a pending promise indefinitely.
            for call in self.pending.values():
                if call.session == session and call.method.startswith("Runtime.") and not call.result.done():
                    call.result.set_exception(CDPError("Document replaced"))
        elif method == "Page.domContentEventFired":
            tab.loaded.set()

    async def new_tab(self) -> Tab:
        target = (await self.send("Target.createTarget", url="about:blank", background=True))["targetId"]
        try:
            session = (await self.send("Target.attachToTarget", targetId=target, flatten=True))["sessionId"]
            tab = Tab(self, target, session)
            self.tabs[session] = tab
            return tab
        except CDPError, asyncio.CancelledError:
            with suppress(CDPError, TimeoutError):
                async with asyncio.timeout(3):
                    await self.send("Target.closeTarget", targetId=target)
            raise


class Tab:
    def __init__(self, browser: Browser, target: str, session: str):
        self.browser = browser
        self.target = target
        self.session = session
        self.url = "about:blank"
        self.closed = False
        self.document = 0
        self.loaded = asyncio.Event()

    async def send(self, method: str, **params: object) -> dict[str, Any]:
        if self.closed:
            raise CDPError("Tab detached")
        return await self.browser.send(method, session=self.session, **params)

    async def navigate(self, url: str) -> None:
        await self.send("Page.enable")
        self.loaded.clear()
        result = await self.send("Page.navigate", url=url)
        if result.get("errorText"):
            raise CDPError("Navigation failed")

    async def next_document(self) -> str:
        await self.loaded.wait()
        self.loaded.clear()
        if self.closed:
            raise CDPError("Tab closed")
        return self.url

    async def install(self, source: str, args: dict[str, str]) -> Installation:
        response = await self.send("Runtime.evaluate", expression=f"({source})({json.dumps(args)})")
        if "objectId" not in response["result"] or "exceptionDetails" in response:
            raise CDPError("Installation failed")
        return Installation(self, response["result"]["objectId"])


class Installation:
    """The remote object's lifetime binds calls to the original document."""

    def __init__(self, tab: Tab, object_id: str):
        self.tab = tab
        self.object_id = object_id
        self.document = tab.document

    async def evaluate(self, function: str, argument: object = None) -> object:
        if self.tab.document != self.document:
            raise CDPError("Document replaced")
        response = await self.tab.send(
            "Runtime.callFunctionOn",
            objectId=self.object_id,
            functionDeclaration="function(input) { return (" + function + ")(this, input); }",
            arguments=[{"value": argument}],
            awaitPromise=True,
            returnByValue=True,
        )
        if "exceptionDetails" in response:
            raise CDPError("Evaluation failed")
        return response["result"].get("value")

    async def dispose(self) -> None:
        await self.tab.send("Runtime.releaseObject", objectId=self.object_id)
