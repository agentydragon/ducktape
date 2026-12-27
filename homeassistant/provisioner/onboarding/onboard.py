"""Complete Home Assistant's onboarding and converge its UI-managed HTTP and core settings."""

from __future__ import annotations

import asyncio

import httpx2

from homeassistant.provisioner.client import HomeAssistantClient, OnboardingStep
from homeassistant.provisioner.onboarding.settings import CoreConfig, HttpConfig, Settings


def _matches_http_config(config: object, wanted: dict[str, object]) -> bool:
    """HA returns defaults and runtime metadata in addition to the settings we manage."""
    if not isinstance(config, dict):
        raise TypeError("Home Assistant returned an invalid HTTP config")
    return all(config.get(key) == value for key, value in wanted.items())


async def configure_http(client: HomeAssistantClient, http_config: HttpConfig, username: str, password: str) -> None:
    """Converge Home Assistant's UI-managed HTTP settings through its admin API."""
    wanted = http_config.model_dump(exclude_none=True)
    current = await client.websocket_command({"type": "http/config"})
    if not isinstance(current, dict):
        raise TypeError(f"Home Assistant returned an invalid HTTP config response: {current!r}")
    stable_matches = _matches_http_config(current.get("stable"), wanted)
    pending = current.get("pending")
    if stable_matches and pending is None:
        return
    if pending is not None and _matches_http_config(pending, wanted) and current.get("active_config_type") == "pending":
        await client.websocket_command({"type": "http/config/promote"})
        return

    result = await client.websocket_command({"type": "http/config/configure", "config": wanted})
    if not isinstance(result, dict) or not isinstance(result.get("restart"), bool):
        raise TypeError(f"Home Assistant returned an invalid HTTP configure response: {result!r}")
    if not result["restart"]:
        return

    await client.wait_until_ready()
    await client.login(username, password)
    await client.websocket_command({"type": "http/config/promote"})


async def configure_core(client: HomeAssistantClient, core_config: CoreConfig) -> None:
    """Converge the core settings `core_config` declares through Home Assistant's admin API."""
    wanted: dict[str, object] = {"time_zone": core_config.time_zone}
    if core_config.location is not None:
        wanted |= core_config.location.model_dump()
    current = await client.websocket_command({"type": "get_config"})
    if not isinstance(current, dict):
        raise TypeError(f"Home Assistant returned an invalid core config: {current!r}")
    if all(current.get(key) == value for key, value in wanted.items()):
        return
    await client.websocket_command({"type": "config/core/update", **wanted})


async def onboard(client: HomeAssistantClient, settings: Settings) -> None:
    """Finish whichever onboarding steps are pending, creating the owner if that is one of them, then
    converge the HTTP and core settings."""
    password = settings.owner_password.get_secret_value()
    pending = await client.wait_until_ready()
    if OnboardingStep.USER in pending:
        await client.create_owner(settings.owner_display_name, settings.owner_username, password)
    else:
        await client.login(settings.owner_username, password)
    if OnboardingStep.CORE_CONFIG in pending:
        await client.request_json("/api/onboarding/core_config", data={})
    if OnboardingStep.INTEGRATION in pending:
        await client.request_json(
            "/api/onboarding/integration",
            data={"client_id": settings.endpoint.client_id, "redirect_uri": settings.endpoint.redirect_uri},
        )
    if OnboardingStep.ANALYTICS in pending:
        await client.request_json("/api/onboarding/analytics", data={})
    await configure_http(client, settings.http_config, settings.owner_username, password)
    await configure_core(client, settings.core_config)
    print(f"Home Assistant onboarding is complete; steps this run did: {', '.join(sorted(pending)) or 'none'}")


async def async_main(settings: Settings) -> None:
    async with httpx2.AsyncClient() as http_client:
        await onboard(HomeAssistantClient(http_client, settings.endpoint), settings)


def main() -> None:
    asyncio.run(async_main(Settings()))


if __name__ == "__main__":
    main()
