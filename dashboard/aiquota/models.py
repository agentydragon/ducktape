from __future__ import annotations

from dataclasses import dataclass, field
from datetime import date, datetime
from decimal import Decimal
from enum import StrEnum
from typing import Annotated, Literal

from pydantic import AwareDatetime, BaseModel, Field, field_validator


class QuotaWindow(BaseModel):
    name: str | None = None
    display: bool = True
    used_percent: float
    reset_seconds: float = Field(ge=0)
    window_seconds: float = Field(gt=0)
    reset_at: datetime | None = None


class PaceResult(BaseModel):
    deviation: float
    projected_at_reset: float | None
    seconds_to_exhaust: float | None
    forecast_stable: bool


class ExtraSpend(BaseModel):
    """Internal summary of billable spend above the subscription quota."""

    is_enabled: bool
    monthly_limit_usd: float
    used_usd: float
    utilization: float


class PaidCredits(BaseModel):
    """Codex usage credits, separate from earned rate-limit resets."""

    balance: str | None = None
    unlimited: bool = False


class OpenAIPlatformCreditGrant(BaseModel):
    granted_usd: Decimal
    used_usd: Decimal
    effective_at: datetime
    expires_at: datetime | None
    is_scheduled: bool
    is_held_for_prepaid_transition: bool


class OpenAIPlatformCredits(BaseModel):
    total_available_usd: Decimal
    total_paid_available_usd: Decimal
    grants: list[OpenAIPlatformCreditGrant]


class AnthropicPlatformCreditAmount(BaseModel):
    amount_minor: int
    exponent: int = Field(ge=0, le=9)


class AnthropicPlatformCreditValue(BaseModel):
    credits: AnthropicPlatformCreditAmount | None = None
    money: object | None = None


class AnthropicPlatformProduct(BaseModel):
    product: str
    model_family: str | None = None
    model_version: str | None = None


class AnthropicPlatformScope(BaseModel):
    kind: str
    applies_to: list[AnthropicPlatformProduct] = Field(default_factory=list)


class AnthropicPlatformTranche(BaseModel):
    id: str
    name: str | None = None
    currency: str
    granted_at: datetime
    expires_at: datetime | None = None
    granted: AnthropicPlatformCreditValue
    remaining: AnthropicPlatformCreditValue
    scope: AnthropicPlatformScope


class AnthropicPlatformOrganization(BaseModel):
    uuid: str
    name: str
    currency: str | None = None
    balance: AnthropicPlatformCreditValue | None = None
    tranches: list[AnthropicPlatformTranche] = Field(default_factory=list)
    promo_tranches: list[AnthropicPlatformTranche] = Field(default_factory=list)
    error: str | None = None


class AnthropicPlatformCredits(BaseModel):
    organizations: list[AnthropicPlatformOrganization]


class PrepaidBalanceAvailable(BaseModel):
    """An exact provider-reported prepaid monetary balance."""

    kind: Literal["available"] = "available"
    amount_minor: int
    exponent: int = Field(ge=0, le=9)
    currency: str


class PrepaidBalanceUnavailable(BaseModel):
    """A supplemental prepaid balance lookup failed after usage succeeded."""

    kind: Literal["unavailable"] = "unavailable"


PrepaidBalance = Annotated[PrepaidBalanceAvailable | PrepaidBalanceUnavailable, Field(discriminator="kind")]


class ClaudeResetGrant(BaseModel):
    label: str
    remaining: int = Field(ge=0)
    original: int = Field(ge=0)
    starts_at: AwareDatetime | None = None
    expires_at: AwareDatetime | None = None
    paused: bool = False
    usable_now: bool | None = None


class FetchSuccess(BaseModel):
    """Payload from a quota fetch that returned without error.

    Providers sometimes respond 200 but omit window data (e.g. codex on a
    fresh account returns no rate_limit). That's still "success with no
    data", not an error.
    """

    kind: Literal["success"] = "success"
    windows: list[QuotaWindow] = Field(default_factory=list)
    extra_spend: ExtraSpend | None = None
    paid_credits: PaidCredits | None = None
    openai_platform_credits: OpenAIPlatformCredits | None = None
    anthropic_platform_credits: AnthropicPlatformCredits | None = None
    # Claude's prepaid monetary balance is a separate endpoint and denomination
    # from Codex paid credits. None means this provider does not report it.
    prepaid_balance: PrepaidBalance | None = None
    # None means the inventory was unavailable, not that there are no resets.
    claude_reset_grants: list[ClaudeResetGrant] | None = None
    # Earned Codex rate-limit resets. None means the provider did not publish a
    # count; 0 is an authoritative "none available" response.
    available_reset_credits: int | None = Field(default=None, ge=0)
    # Expiries from the best-effort reset-credit detail endpoint. This can be
    # incomplete even when `available_reset_credits` is authoritative.
    available_reset_credit_expiries: list[datetime] = Field(default_factory=list)
    # True only when the supplemental detail lookup or its response parsing
    # failed. An empty expiry list on success does not imply lookup failure.
    reset_credit_expiry_lookup_failed: bool = False

    @field_validator("windows")
    @classmethod
    def sort_unique_windows(cls, windows: list[QuotaWindow]) -> list[QuotaWindow]:
        identities = [(window.name, window.window_seconds) for window in windows]
        if len(identities) != len(set(identities)):
            raise ValueError("quota window identities must be unique")
        return sorted(windows, key=lambda window: (window.window_seconds, window.name is not None, window.name or ""))


def is_substantive(result: FetchSuccess) -> bool:
    """Whether a success contains data worth retaining and displaying."""
    return bool(
        result.windows
        or result.claude_reset_grants is not None
        or result.available_reset_credits is not None
        or (result.extra_spend is not None and result.extra_spend.used_usd > 0)
        or result.paid_credits is not None
        or result.openai_platform_credits is not None
        or (
            result.anthropic_platform_credits is not None
            and any(
                organization.balance is not None for organization in result.anthropic_platform_credits.organizations
            )
        )
        or result.prepaid_balance is not None
    )


class FetchError(BaseModel):
    kind: Literal["error"] = "error"
    error: str

    @classmethod
    def from_exception(cls, e: BaseException, context: str | None = None) -> FetchError:
        message = str(e).strip() or type(e).__name__
        if context:
            message = f"{context}: {message}"
        return cls(error=message)


_FetchResult = Annotated[FetchSuccess | FetchError, Field(discriminator="kind")]


class ProviderFetch(BaseModel):
    fetched_at: datetime
    result: _FetchResult


class SuccessfulProviderFetch(BaseModel):
    """A `ProviderFetch` whose result is statically known to be `FetchSuccess`.

    Lets `ProviderQuota.last_success` express the "must have succeeded"
    invariant in the type system instead of via runtime convention.
    """

    fetched_at: datetime
    result: FetchSuccess


class ProviderQuota(BaseModel):
    provider: str
    account_id: str | None = None
    account_label: str | None = None
    plan_type: str | None = None
    account_tier: str | None = None
    last_output: ProviderFetch
    last_success: SuccessfulProviderFetch | None = None

    @property
    def reading(self) -> SuccessfulProviderFetch | None:
        output = self.last_output
        if isinstance(output.result, FetchSuccess) and is_substantive(output.result):
            return SuccessfulProviderFetch(fetched_at=output.fetched_at, result=output.result)
        return self.last_success


class AllQuotas(BaseModel):
    providers: list[ProviderQuota]
    fetched_at: datetime

    def retain_readings(self, previous: AllQuotas | None) -> AllQuotas:
        """Apply the same account boundaries after a failed poll or a collector restart."""
        prior = {(q.provider, q.account_id): q for q in previous.providers} if previous else {}
        providers = []
        discovery_errors = {}
        for current in self.providers:
            old = prior.pop((current.provider, current.account_id), None)
            reading = current.reading or (old.reading if old else None)
            providers.append(
                current if reading == current.last_success else current.model_copy(update={"last_success": reading})
            )
            if current.account_id is None and isinstance(current.last_output.result, FetchError):
                discovery_errors[current.provider] = current.last_output

        # A failed discovery cannot establish which accounts were removed. Keep
        # their identities separate until the next successful discovery.
        providers.extend(
            old.model_copy(update={"last_output": failure, "last_success": old.reading})
            for old in prior.values()
            if (failure := discovery_errors.get(old.provider))
        )
        return self.model_copy(update={"providers": providers})


class TokenActivityDay(BaseModel):
    """Account-wide tokens the provider attributes to one past day."""

    start_date: date
    tokens: int


class ResetCredit(BaseModel):
    """One rate-limit reset credit the provider has granted to the account."""

    credit_id: str
    reset_type: str
    status: str
    granted_at: datetime
    expires_at: datetime | None = None


class HistoryKind(StrEnum):
    TOKEN_ACTIVITY = "token_activity"
    RESET_CREDITS = "reset_credits"
    USAGE_BREAKDOWN = "usage_breakdown"
    USAGE_ATTRIBUTION = "usage_attribution"


class TokenActivityObservation(BaseModel):
    kind: Literal[HistoryKind.TOKEN_ACTIVITY] = HistoryKind.TOKEN_ACTIVITY
    days: list[TokenActivityDay]


class ResetCreditsObservation(BaseModel):
    kind: Literal[HistoryKind.RESET_CREDITS] = HistoryKind.RESET_CREDITS
    credits: list[ResetCredit]


class UsageBreakdownRow(BaseModel):
    """One provider-reported daily total, client, or model row.

    Missing counters are unknown, not zero. In particular, model rows may
    contain credits without token counts.
    """

    date: date
    dimension: Literal["total", "client", "model", "surface", "attribution"]
    name: str = ""
    unit: str | None = None
    value: float | None = None
    speed: str | None = None
    surface: str | None = None
    thread_source: str | None = None
    turn_trigger: str | None = None
    uncached_text_input_tokens: int | None = None
    cached_text_input_tokens: int | None = None
    text_output_tokens: int | None = None
    text_total_tokens: int | None = None
    credits: float | None = None
    threads: int | None = None
    turns: int | None = None
    users: int | None = None


class UsageBreakdownObservation(BaseModel):
    kind: Literal[HistoryKind.USAGE_BREAKDOWN] = HistoryKind.USAGE_BREAKDOWN
    balance_unit: str | None = None
    rows: list[UsageBreakdownRow]


class UsageAttributionObservation(BaseModel):
    kind: Literal[HistoryKind.USAGE_ATTRIBUTION] = HistoryKind.USAGE_ATTRIBUTION
    rows: list[UsageBreakdownRow]


_HistoryPayload = Annotated[
    TokenActivityObservation | ResetCreditsObservation | UsageBreakdownObservation | UsageAttributionObservation,
    Field(discriminator="kind"),
]


class HistoryObservation(BaseModel):
    """One reading of a provider endpoint describing the past, not the present.

    Quota windows say how full the account is right now; these endpoints report
    days or grants that already happened, so a single reading backfills history
    that predates aiquota's own collection.
    """

    provider: str
    account_id: str | None = None
    observed_at: datetime
    payload: _HistoryPayload


def account_capture_key(key: str, account_id: str | None) -> str:
    return f"{key}:{account_id}" if account_id is not None else key


def history_capture_key(provider: str, kind: HistoryKind, account_id: str | None = None) -> str:
    """Name under which one history endpoint's raw response is captured.

    Raw capture is keyed per endpoint, not per provider: a provider polling
    several endpoints in one cycle would otherwise overwrite its own bodies.
    """

    return account_capture_key(f"{provider}_{kind}", account_id)


class RawUpstreamResponse(BaseModel):
    """The safely exposable parts of one quota-endpoint response.

    Request and response headers are deliberately excluded: they can contain
    credentials, cookies, account identifiers, or proxy implementation data.
    """

    status_code: int
    content_type: str | None = None
    body: object | None = None
    body_base64: str | None = None
    body_sha256: str | None = None
    body_size_bytes: int | None = None
    truncated: bool = False


@dataclass(frozen=True)
class QuotaSnapshot:
    quotas: AllQuotas
    raw_responses: dict[str, RawUpstreamResponse]


@dataclass(frozen=True)
class HistorySnapshot:
    observations: list[HistoryObservation]
    fetched_at: datetime
    raw_responses: dict[str, RawUpstreamResponse]
    errors: list[str] = field(default_factory=list)
