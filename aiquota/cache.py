import asyncio
from collections.abc import Awaitable, Callable
from dataclasses import replace
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
from atomicwrites import atomic_write
from platformdirs import user_cache_dir

from aiquota.config import Config
from aiquota.models import (
    AllQuotas,
    FetchError,
    FetchSuccess,
    ProviderFetch,
    ProviderQuota,
    SuccessfulProviderFetch,
    is_substantive,
)
from aiquota.providers.anthropic_platform import AnthropicPlatformProvider
from aiquota.providers.base import Provider
from aiquota.providers.claude import ClaudeProvider
from aiquota.providers.cli_proxy_api import CLIProxyAPIManagementClient
from aiquota.providers.client import ProviderClientFactory, provider_client
from aiquota.providers.codex import CodexProvider
from aiquota.providers.openai_platform import OpenAIPlatformProvider
from aiquota.providers.zai import ZaiProvider
from aiquota.remote import QuotaAPIClient
from aiquota.render.view_model import AllQuotasView, refresh_view, to_view

CACHE_TTL = timedelta(seconds=120)


async def poll_quotas(providers: list[Provider], previous: AllQuotas | None) -> AllQuotas:
    """Poll concurrently, preserving display order and each account's own last good reading."""
    prior = {(q.provider, q.account_id): q for q in previous.providers} if previous else {}
    outputs = await asyncio.gather(*(provider.fetch() for provider in providers))
    results = []
    for provider, output in zip(providers, outputs, strict=True):
        old = prior.get((provider.name, provider.account_id))
        success = old.last_success if old else None
        if isinstance(output.result, FetchSuccess) and is_substantive(output.result):
            success = SuccessfulProviderFetch(fetched_at=output.fetched_at, result=output.result)
        results.append(
            ProviderQuota(
                provider=provider.name,
                account_id=provider.account_id,
                account_label=provider.account_label,
                plan_type=provider.plan_type,
                account_tier=provider.account_tier,
                last_output=output,
                last_success=success,
            )
        )

    # Discovery can fail before identifying one or more accounts. Keep missing
    # accounts visible with that error, without transferring a success to another ID.
    failures = {
        q.provider: q.last_output
        for q in results
        if q.account_id is None and isinstance(q.last_output.result, FetchError)
    }
    present = {(q.provider, q.account_id) for q in results}
    for key, old in prior.items():
        if key not in present and old.provider in failures:
            results.append(old.model_copy(update={"last_output": failures[old.provider]}))
    return AllQuotas(providers=results, fetched_at=datetime.now(UTC))


class QuotaCache:
    def __init__(self, path: Path | None = None, ttl: timedelta = CACHE_TTL) -> None:
        self.path = path or Path(user_cache_dir("aiquota")) / "quotas.json"
        self.ttl = ttl

    def read(self) -> AllQuotas | None:
        try:
            return AllQuotas.model_validate_json(self.path.read_text())
        except OSError, ValueError:
            return None

    def write(self, quotas: AllQuotas | AllQuotasView) -> None:
        try:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            with atomic_write(self.path, overwrite=True, encoding="utf-8") as output:
                output.write(quotas.model_dump_json())
        except OSError:
            pass

    async def fetch_all(self, providers: list[Provider], force_refresh: bool = False) -> AllQuotas:
        cached = self.read()
        if not force_refresh and cached is not None and datetime.now(UTC) - cached.fetched_at < self.ttl:
            return cached
        fresh = await poll_quotas(providers, cached)
        self.write(fresh)
        return fresh

    async def fetch_remote_view(
        self, fetcher: Callable[[], Awaitable[AllQuotasView]], force_refresh: bool = False
    ) -> AllQuotasView:
        cached: AllQuotasView | None
        try:
            cached = AllQuotasView.model_validate_json(self.path.read_text())
        except OSError, ValueError:
            raw = self.read()
            cached = to_view(raw) if raw is not None else None
        if not force_refresh and cached is not None and datetime.now(UTC) - cached.fetched_at < self.ttl:
            return refresh_view(cached)
        try:
            fresh = await fetcher()
        except (httpx.HTTPError, httpx.InvalidURL, OSError, ValueError) as exc:
            if cached is None:
                raise
            message = str(exc)
            error = f"{type(exc).__name__}: {message}" if message else type(exc).__name__
            return refresh_view(cached, connection_error=error)
        self.write(fresh)
        return refresh_view(fresh)


class QuotaService:
    def __init__(self, config: Config, cache: QuotaCache | None = None, debug: bool = False) -> None:
        self.remote_client = (
            QuotaAPIClient(
                config.remote_api.url,
                config.remote_api.bearer_token.get_secret_value() if config.remote_api.bearer_token else None,
            )
            if config.remote_api.url
            else None
        )
        self.providers = [] if self.remote_client else _instantiate(config, client_factory=provider_client(debug))
        self.cache = cache or QuotaCache()
        self.debug = debug

    async def fetch_all(self) -> AllQuotas:
        if self.remote_client:
            view = await self.cache.fetch_remote_view(self.remote_client.fetch, force_refresh=self.debug)
            return AllQuotas.model_validate(view, from_attributes=True)
        return await self.cache.fetch_all(self.providers, force_refresh=self.debug)

    async def fetch_view(self) -> AllQuotasView:
        if self.remote_client:
            return await self.cache.fetch_remote_view(self.remote_client.fetch, force_refresh=self.debug)
        return to_view(await self.fetch_all())


def _instantiate(
    config: Config, client_factory: ProviderClientFactory, cli_proxy_api_key: str | None = None
) -> list[Provider]:
    """Build the enabled provider instances in display order."""
    management_client = (
        CLIProxyAPIManagementClient(url=config.cli_proxy_api.url, key=cli_proxy_api_key, client_factory=client_factory)
        if config.cli_proxy_api.url
        else None
    )
    settings = config.openai_platform
    openai_providers: list[Provider] = []
    if settings.enabled:
        if settings.accounts:
            for account_id, account in settings.accounts.items():
                provider = OpenAIPlatformProvider(
                    settings.model_copy(update={"url": account.url, "accounts": {}}), client_factory
                )
                provider.account_id = account_id
                provider.account_label = account.label
                openai_providers.append(provider)
        else:
            openai_providers.append(OpenAIPlatformProvider(settings, client_factory))
    candidates: list[tuple[Provider, bool]] = [
        (ClaudeProvider(config.claude, client_factory, management_client), config.claude.enabled),
        (CodexProvider(config.codex, client_factory, management_client), config.codex.enabled),
        *((provider, True) for provider in openai_providers),
        (AnthropicPlatformProvider(config.anthropic_platform, client_factory), config.anthropic_platform.enabled),
        (ZaiProvider(config.zai, client_factory), config.zai.enabled),
    ]
    return [p for p, enabled in candidates if enabled]


async def _instantiate_accounts(
    config: Config, client_factory: ProviderClientFactory, cli_proxy_api_key: str | None
) -> list[Provider]:
    providers = _instantiate(config, client_factory, cli_proxy_api_key)
    if not config.cli_proxy_api.url:
        return providers
    management = CLIProxyAPIManagementClient(config.cli_proxy_api.url, cli_proxy_api_key, client_factory)
    try:
        entries = await management.list_auth_files()
    except Exception as error:
        return [
            _UnavailableProvider(p.name, f"CLIProxyAPI inventory: {type(error).__name__}")
            if p.name in {"claude", "codex"}
            else p
            for p in providers
        ]

    async def account(entry: dict[str, object], provider: Provider) -> Provider:
        index = entry.get("auth_index")
        if not isinstance(index, str) or not index:
            return _UnavailableProvider(provider.name, "credential is missing its auth index")
        bound = replace(management, auth_index=index)
        try:
            if provider.name == "codex":
                claims = entry.get("id_token")
                account_id = claims.get("chatgpt_account_id") if isinstance(claims, dict) else None
                plan = claims.get("plan_type") if isinstance(claims, dict) else None
                if not isinstance(account_id, str) or not account_id:
                    raise ValueError("provider account identity is unavailable")
                result: Provider = CodexProvider(config.codex, client_factory, replace(bound, account_id=account_id))
                result.account_id = account_id
            else:
                result = await ClaudeProvider.for_managed_account(config.claude, bound)
                plan = None
            metadata = config.accounts.get(f"{provider.name}:{result.account_id}")
            email = entry.get("email")
            result.account_label = (
                metadata.label if metadata and metadata.label else email if isinstance(email, str) else None
            )
            result.account_tier = metadata.tier if metadata else None
            result.plan_type = plan if isinstance(plan, str) else None
            return result
        except Exception as error:
            return _UnavailableProvider(provider.name, f"account identity unavailable: {type(error).__name__}")

    expanded: list[Provider] = []
    for provider in providers:
        if provider.name not in {"codex", "claude"}:
            expanded.append(provider)
            continue
        matching = [e for e in entries if str(e.get("provider", "")).lower() == provider.name]
        if not matching:
            expanded.append(_UnavailableProvider(provider.name, "no credential found"))
            continue
        accounts = await asyncio.gather(*(account(e, provider) for e in matching))
        ids = [p.account_id for p in accounts if p.account_id is not None]
        if len(ids) != len(set(ids)):
            expanded.append(_UnavailableProvider(provider.name, "duplicate provider account identity"))
        else:
            expanded.extend(p for p in accounts if p.account_id is not None)
            unknown = [p for p in accounts if p.account_id is None]
            if unknown:
                expanded.append(
                    _UnavailableProvider(provider.name, f"{len(unknown)} credential(s) could not be identified")
                )
    return expanded


class _UnavailableProvider(Provider):
    def __init__(self, name: str, error: str) -> None:
        self.name = name
        self.error = error

    async def fetch(self) -> ProviderFetch:
        return ProviderFetch(fetched_at=datetime.now(UTC), result=FetchError(error=self.error))
