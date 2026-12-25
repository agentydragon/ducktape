"""Supervise one explicitly owned page. JS handles bind observations and calls to its document."""

import asyncio
import logging
from contextlib import suppress
from pathlib import Path
from urllib.parse import urlsplit

from playwright.async_api import BrowserContext, Error as PlaywrightError, JSHandle, Page
from pydantic import JsonValue
from python.runfiles import Runfiles

from attendant.config import ConnectionConfig, Observation, Preferences, ProviderConfig

logger = logging.getLogger(__name__)

_PAGE = Path(str(Runfiles.CreateOrRaise().root() / "ducktape/attendant/page.js")).read_text()
_RESULT_LIMIT = 4 * 1024 * 1024


class Connection:
    def __init__(
        self, name: str, config: ConnectionConfig, provider: ProviderConfig, preferences: Preferences, path: Path
    ):
        self.name = name
        self.config = config
        self.provider = provider
        self.preferences = preferences
        self.path = path
        self.source = provider.module.read_text()
        self.origin = urlsplit(str(provider.url))[:2]
        self.page: Page | None = None
        self.target_id: str | None = None
        self.handle: JSHandle | None = None
        self.state = "starting"
        self.account: str | None = None
        self.task: asyncio.Task[None] | None = None
        self.control = asyncio.Lock()
        self.context: BrowserContext | None = None

    @property
    def enabled(self) -> bool:
        return self.preferences.enabled.get(self.name, self.config.enabled)

    @property
    def expected(self) -> str | None:
        return self.config.account_id or self.preferences.accounts.get(self.name)

    def is_ready(self) -> float:
        return float(self.enabled and self.state == "ready")

    def status(self) -> dict[str, object]:
        state = "manual_login" if self.preferences.manual_login is not None else self.state
        return {
            "profile": self.config.profile,
            "enabled": self.enabled,
            "state": state if self.enabled else "disabled",
            "account": self.account,
            "expected": self.expected,
        }

    async def bind(self, context: BrowserContext | None) -> None:
        async with self.control:
            if context and self.target_id:
                await self._retire_orphan(context)
            self.context = context
            await self._restart()

    def _owned_url(self, url: str) -> bool:
        return url == "about:blank" or urlsplit(url)[:2] == self.origin

    async def _retire_orphan(self, context: BrowserContext) -> None:
        # A transport failure can leave the old observer running in Chrome.
        # Never infer ownership from a URL alone or close a redirected SSO window.
        target, self.target_id = self.target_id, None
        if context.browser is None:
            return
        with suppress(PlaywrightError, TimeoutError):
            async with asyncio.timeout(3):
                session = await context.browser.new_browser_cdp_session()
                try:
                    info = await session.send("Target.getTargetInfo", {"targetId": target})
                    if self._owned_url(info["targetInfo"]["url"]):
                        await session.send("Target.closeTarget", {"targetId": target})
                finally:
                    await session.detach()

    async def control_provider(self, action: str) -> None:
        async with self.control:
            if action != "retry":
                self.preferences.enabled[self.name] = action == "enable"
                self.preferences.save(self.path)
            await self._restart()

    async def _restart(self) -> None:
        self.state = "starting"
        self.account = None
        if self.task:
            self.task.cancel()
            with suppress(asyncio.CancelledError):
                await self.task
            self.task = None
        if self.enabled and self.context:
            self.task = asyncio.create_task(self._maintain(self.context), name=self.name)

    async def _maintain(self, context: BrowserContext) -> None:
        delay = 1
        while True:
            try:
                self.state = "starting"
                self.page = await context.new_page()
                session = await context.new_cdp_session(self.page)
                try:
                    self.target_id = (await session.send("Target.getTargetInfo"))["targetInfo"]["targetId"]
                finally:
                    await session.detach()
                await self.page.goto(str(self.provider.url), wait_until="domcontentloaded")
                while not self.page.is_closed():
                    if urlsplit(self.page.url)[:2] != self.origin:
                        # An SSO redirect may take arbitrarily long. Never inject on the other origin.
                        self.state = "sign_in_needed"
                        await self.page.wait_for_url(
                            lambda url: urlsplit(url)[:2] == self.origin, wait_until="commit", timeout=0
                        )
                    await self.page.wait_for_load_state("domcontentloaded")
                    try:
                        await self._observe(self.page)
                    except PlaywrightError:
                        # A redirect can commit between the URL check and the
                        # in-page origin guard. Keep the sign-in tab in that case.
                        if self.page.is_closed() or urlsplit(self.page.url)[:2] == self.origin:
                            raise
            except (PlaywrightError, TimeoutError, ValueError, OSError, RuntimeError) as exc:
                logger.warning("connection=%s installation failed: %s", self.name, type(exc).__name__)
            finally:
                self.state = "integration_error"
                self.account = None
                page, self.page = self.page, None
                if page and not page.is_closed() and self._owned_url(page.url):
                    with suppress(PlaywrightError, TimeoutError):
                        await asyncio.wait_for(page.close(), 3)
                        self.target_id = None
            await asyncio.sleep(delay)
            delay = min(30, delay * 2)

    async def _observe(self, page: Page) -> None:
        args = {
            "source": self.source,
            "apiBase": str(self.provider.api_base),
            "origin": f"{self.origin[0]}://{self.origin[1]}",
        }
        async with asyncio.timeout(self.config.timeout_seconds):
            handle = await page.evaluate_handle(_PAGE, args)
        self.handle = handle
        try:
            first = True
            while True:
                async with asyncio.timeout(self.config.timeout_seconds if first else None):
                    value = await handle.evaluate("host => host.next()")
                first = False
                observation = Observation.model_validate(value)
                self.account = observation.account_id
                self.state = observation.state
                if self.state == "ready":
                    if self.expected is not None and self.account != self.expected:
                        self.state = "account_mismatch"
                    elif self.expected is None and self.account:
                        self.preferences.accounts[self.name] = self.account
                        self.preferences.save(self.path)
        except PlaywrightError:
            # Navigation destroys handles even on same-origin reload. Reinstall in
            # place if the document disappeared. A live, failed observer needs backoff.
            self.state = "starting"
            try:
                if await handle.evaluate("host => host.active"):
                    raise RuntimeError("Provider failed")
            except PlaywrightError:
                return
        finally:
            self.handle = None
            self.account = None
            self.state = "starting"
            with suppress(PlaywrightError, TimeoutError):
                async with asyncio.timeout(2):
                    await handle.evaluate("host => host.retire()")
                    await handle.dispose()

    async def evaluate(self, function: str, args: JsonValue) -> dict[str, str]:
        # Only the trusted caller supplies code. Arguments always travel as data.
        script = "(host, input) => host.run((attendant, args) => (" + function + "\n)(args), input)"
        return await self._dispatch(script, args)

    async def read(self, path: str) -> dict[str, str]:
        return await self._dispatch("(host, input) => host.read(input)", path)

    async def _dispatch(self, script: str, args: JsonValue) -> dict[str, str]:
        handle = self.handle
        if not self.enabled or self.state != "ready" or handle is None:
            return {"error": "not_ready"}
        params = {
            "args": args,
            "account": self.account,
            "timeout": self.config.timeout_seconds * 1000,
            "limit": _RESULT_LIMIT,
        }
        try:
            async with asyncio.timeout(self.config.timeout_seconds):
                result = await handle.evaluate(script, params)
        except PlaywrightError:
            return {"error": "outcome_unknown"}
        except TimeoutError:
            async with self.control:
                if self.handle is handle:
                    await self._restart()
            return {"error": "outcome_unknown"}
        if self.handle is not handle:
            return {"error": "outcome_unknown"}
        if isinstance(result, dict):
            if isinstance(result.get("json"), str):
                return {"json": result["json"]}
            if result.get("error") in ("session_changed", "invalid_result", "result_too_large", "javascript_error"):
                return {"error": result["error"]}
        return {"error": "outcome_unknown"}
