from abc import ABC, abstractmethod
from typing import Protocol, runtime_checkable

from dashboard.aiquota.models import HistoryObservation, ProviderFetch
from dashboard.aiquota.providers.client import ProviderClientFactory


class Provider(ABC):
    """One AI subscription whose quota status we can poll.

    Subclasses are constructed with their typed settings from `Config` and
    expose a single `fetch()` method returning the latest quota state.
    """

    name: str
    account_id: str | None = None
    account_label: str | None = None
    plan_type: str | None = None
    account_tier: str | None = None

    def __init__(self, settings: object, client_factory: ProviderClientFactory) -> None:
        self.settings = settings
        self.client_factory = client_factory

    @abstractmethod
    async def fetch(self) -> ProviderFetch: ...


@runtime_checkable
class SupportsHistory(Protocol):
    """A provider that also exposes endpoints describing past usage.

    Collected on its own slower schedule: these endpoints restate the same
    months of history on every call, so polling them at the quota cadence
    would rewrite an unchanged year every five minutes.
    """

    async def fetch_history(self) -> list[HistoryObservation]: ...
