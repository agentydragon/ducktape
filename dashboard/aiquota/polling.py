"""Discover provider accounts and retain their last substantive observations between polls."""

import asyncio
from dataclasses import replace
from datetime import UTC, datetime

from dashboard.aiquota.config import Config
from dashboard.aiquota.models import (
    AllQuotas,
    FetchError,
    FetchSuccess,
    ProviderFetch,
    ProviderQuota,
    SuccessfulProviderFetch,
    is_substantive,
)
from dashboard.aiquota.providers.anthropic_platform import AnthropicPlatformProvider
from dashboard.aiquota.providers.base import Provider
from dashboard.aiquota.providers.claude import ClaudeProvider
from dashboard.aiquota.providers.cli_proxy_api import CLIProxyAPIManagementClient
from dashboard.aiquota.providers.client import ProviderClientFactory
from dashboard.aiquota.providers.codex import CodexProvider
from dashboard.aiquota.providers.openai_platform import OpenAIPlatformProvider
from dashboard.aiquota.providers.zai import ZaiProvider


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
