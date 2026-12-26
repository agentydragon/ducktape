"""Presentation decisions shared by the API, CLI, browser and GNOME."""

from datetime import UTC, datetime, timedelta
from decimal import Decimal, InvalidOperation
from typing import Literal, cast

from pydantic import BaseModel, Field

from dashboard.aiquota.models import (
    AllQuotas,
    AnthropicPlatformCredits,
    AnthropicPlatformTranche,
    ExtraSpend,
    FetchSuccess,
    OpenAIPlatformCredits,
    PrepaidBalance,
    ProviderFetch,
    ProviderQuota,
    QuotaWindow,
    SuccessfulProviderFetch,
    is_substantive,
)
from dashboard.aiquota.pace import TINT_RANK, compute_pace, is_exhausted, tint_for
from dashboard.aiquota.peak_windows import BurnStatus, status_for
from dashboard.aiquota.render.format import (
    display_used_percent,
    format_duration,
    format_exact_usd,
    format_exhaustion_duration,
    format_minor_currency,
    format_pace,
    format_pace_forecast,
    format_paid_credit_balance,
    format_prepaid_balance,
    format_summary_minor_currency,
    format_summary_usd,
    format_window_label,
    same_at_precision,
    summary_hides_fraction,
)

ExtraStatus = Literal["none", "informational", "active"]


Tint = Literal["cool", "ok", "warn", "hot", "unknown", "stale"]


class WindowView(QuotaWindow):
    label: str
    used: int
    reset: str
    pace: str | None
    forecast: str | None
    exhaustion_duration: str | None = None
    tint: Tint
    # Installed desktop daemons require a number even when the window has no deadline.
    elapsed: float = Field(description="Fraction elapsed when reset_at is known. Ignore it when reset_at is absent.")
    exhausted: bool
    reset_pending: bool = False


class DisplaySelection(BaseModel):
    source: Literal["current", "last_success", "none"]
    observed_at: datetime | None
    result: FetchSuccess | None
    prepaid_balance: PrepaidBalance | None = None
    prepaid_stale_since: datetime | None = None


class BalanceView(BaseModel):
    label: str
    value: str
    exact_value: str | None = None
    pool_detail: str | None = None
    group: str | None = None
    stale_since: datetime | None = None
    observed_at: datetime | None = None
    stale_at: datetime | None = None
    error: str | None = None


class GrantView(BaseModel):
    label: str
    remaining: str
    exact_remaining: str | None = None
    original: str
    original_repeats_remaining: bool = False
    expires_at: datetime | None
    scope: str | None = None
    scope_detail: str | None = None
    status: str | None = None
    group: str | None = None


class ProviderView(BaseModel):
    provider: str
    account_id: str | None = None
    account_label: str | None = None
    plan_type: str | None = None
    account_tier: str | None = None
    label: str = ""
    balances: list[BalanceView] = Field(default_factory=list)
    grants: list[GrantView] = Field(default_factory=list)
    stale_since: datetime | None = None
    stale_at: datetime | None = None
    status: str | None = None
    error_summary: str | None = None
    error_detail: str | None = None
    display: DisplaySelection
    last_output: ProviderFetch
    last_success: SuccessfulProviderFetch | None
    currently_over_plan: bool
    extra_status: ExtraStatus
    monthly_extra_spend: ExtraSpend | None = None
    paid_credits_active: bool
    burn: BurnStatus | None
    display_windows: list[WindowView]
    display_openai_platform_credits: OpenAIPlatformCredits | None = None
    display_anthropic_platform_credits: AnthropicPlatformCredits | None = None
    summary_tint: Tint
    summary_index: int | None


class AllQuotasView(BaseModel):
    connection_error: str | None = None
    presentation_at: datetime | None = None
    fetched_at: datetime
    providers: list[ProviderView]

    def with_retained_readings(self, quotas: AllQuotas) -> AllQuotasView:
        """Rebuild only fallback rows. Keep every unaffected server projection intact."""
        originals = {(p.provider, p.account_id): p for p in self.providers}
        now = self.presentation_at or datetime.now(UTC)
        providers = []
        for quota in quotas.providers:
            current = originals.get((quota.provider, quota.account_id))
            if current and (current.display.source != "none" or quota.last_success is None):
                providers.append(current)
            else:
                providers.append(_provider_view(quota, now, stale_after=_STALE_AFTER))
        return self.model_copy(update={"providers": providers})

    @property
    def observed_at(self) -> datetime | None:
        return min((p.display.observed_at for p in self.providers if p.display.observed_at is not None), default=None)


# Leave room for the next scheduled poll to finish before warning about staleness.
_STALE_AFTER = timedelta(minutes=10)


def to_view(quotas: AllQuotas, now: datetime | None = None, *, poll_interval: timedelta | None = None) -> AllQuotasView:
    moment = now or datetime.now(UTC)
    stale_after = max(_STALE_AFTER, 2 * poll_interval) if poll_interval is not None else _STALE_AFTER
    return AllQuotasView(
        fetched_at=quotas.fetched_at,
        presentation_at=moment,
        providers=[_provider_view(pq, moment, stale_after=stale_after) for pq in quotas.providers],
    )


def refresh_view(
    view: AllQuotasView, now: datetime | None = None, *, connection_error: str | None = None
) -> AllQuotasView:
    moment = now or datetime.now(UTC)
    return AllQuotasView(
        fetched_at=view.fetched_at,
        presentation_at=moment,
        connection_error=connection_error,
        providers=[
            _provider_view(
                ProviderQuota(
                    provider=pv.provider,
                    account_id=pv.account_id,
                    account_label=pv.account_label,
                    plan_type=pv.plan_type,
                    account_tier=pv.account_tier,
                    last_output=pv.last_output,
                    last_success=pv.last_success,
                ),
                moment,
                selection=pv.display,
                stale_after=(
                    pv.stale_at - pv.display.observed_at
                    if pv.stale_at is not None and pv.display.observed_at is not None
                    else _STALE_AFTER
                ),
            )
            for pv in view.providers
        ],
    )


def _select_display(pq: ProviderQuota) -> DisplaySelection:
    result = pq.last_output.result
    if isinstance(result, FetchSuccess) and is_substantive(result):
        selection = DisplaySelection(source="current", observed_at=pq.last_output.fetched_at, result=result)
    elif pq.last_success is not None:
        selection = DisplaySelection(
            source="last_success", observed_at=pq.last_success.fetched_at, result=pq.last_success.result
        )
    else:
        selection = DisplaySelection(source="none", observed_at=None, result=None)
    # Prepaid is a separate endpoint; preserve the CLI's per-field fallback.
    if isinstance(result, FetchSuccess) and result.prepaid_balance is not None:
        selection.prepaid_balance = result.prepaid_balance
    elif pq.last_success is not None and pq.last_success.result.prepaid_balance is not None:
        selection.prepaid_balance = pq.last_success.result.prepaid_balance
        selection.prepaid_stale_since = pq.last_success.fetched_at
    return selection


_PROVIDER_LABELS = {
    "claude": "Claude",
    "codex": "Codex",
    "zai": "z.ai",
    "openai_platform": "OpenAI API",
    "anthropic_platform": "Anthropic API",
}
_PRODUCT_LABELS = {"claude_api": "Claude API", "claude_code": "Claude Code"}
# The broad API promo scope in the observed account fixture. Unknown products or
# model-specific qualifiers remain visible restrictions, never inferred as universal.
_BROAD_API_PRODUCTS = {"agent_sdk", "api", "batch", "console", "managed-agents", "managed-agents-onprem"}


def _provider_view(
    pq: ProviderQuota, now: datetime, *, stale_after: timedelta, selection: DisplaySelection | None = None
) -> ProviderView:
    selection = selection if selection is not None else _select_display(pq)
    observed_at = selection.observed_at
    stale_since = observed_at if observed_at is not None and now - observed_at >= stale_after else None
    source = selection.result
    windows = [window for window in source.windows if window.display] if source is not None else []
    longest = max((window.window_seconds for window in windows), default=0)
    display_windows = [
        _window_view(window, now, window.window_seconds < longest, observed_at, stale_since is not None)
        for window in windows
    ]
    tint: Tint = "unknown"
    for window in display_windows:
        if tint == "unknown" or TINT_RANK[window.tint] > TINT_RANK[tint]:
            tint = window.tint
    preferred = next((i for i in reversed(range(len(windows))) if windows[i].name is None), len(windows) - 1)
    # Included usage can resume only after the last exhausted window resets.
    exhausted = [i for i, window in enumerate(display_windows) if window.exhausted and window.tint == "hot"]
    index = None
    if exhausted:
        # A countdown is meaningful only if every exhausted window has a deadline.
        index = max(
            exhausted,
            key=lambda i: (display_windows[i].reset_at is None, display_windows[i].reset_seconds, i == preferred),
        )
    elif windows:
        index = (
            preferred
            if display_windows[preferred].tint == tint
            else next((i for i, window in enumerate(display_windows) if window.tint == tint), None)
        )
    openai_platform_credits = source.openai_platform_credits if source is not None else None
    # OpenAI's billing backend returns fully used grants with expires_at=null;
    # its billing page calls them inactive. Hide depleted and expired grants,
    # but keep scheduled and held grants unless their reported expiry has passed.
    # Filter a copy so the underlying provider response remains available.
    display_openai_platform_credits = (
        openai_platform_credits.model_copy(
            update={
                "grants": [
                    grant
                    for grant in openai_platform_credits.grants
                    if (grant.expires_at is None or grant.expires_at > now)
                    and (
                        grant.used_usd < grant.granted_usd or grant.is_scheduled or grant.is_held_for_prepaid_transition
                    )
                ]
            }
        )
        if openai_platform_credits is not None
        else None
    )
    anthropic_credits = source.anthropic_platform_credits if source is not None else None
    display_anthropic_credits = (
        anthropic_credits.model_copy(
            update={
                "organizations": [
                    organization.model_copy(
                        update={
                            "tranches": _active_anthropic_tranches(organization.tranches, now),
                            "promo_tranches": _active_anthropic_tranches(organization.promo_tranches, now),
                        }
                    )
                    for organization in anthropic_credits.organizations
                ]
            }
        )
        if anthropic_credits is not None
        else None
    )
    org_label = (
        display_anthropic_credits.organizations[0].name
        if pq.provider == "anthropic_platform"
        and display_anthropic_credits is not None
        and len(display_anthropic_credits.organizations) == 1
        else None
    )
    balances, grants = _credit_rows(
        selection,
        display_openai_platform_credits,
        display_anthropic_credits,
        stale_since,
        now=now,
        stale_after=stale_after,
        inline_anthropic_org=org_label is not None,
    )
    grants.extend(_reset_grant_rows(source, now))
    reset_pending = any(window.reset_pending for window in display_windows)
    activity_current = stale_since is None and not reset_pending
    selected_fetch = ProviderFetch(fetched_at=observed_at, result=source) if observed_at and source else None
    over_plan = activity_current and selected_fetch is not None and currently_over_plan(selected_fetch)
    paid_active = activity_current and selected_fetch is not None and _paid_credits_active(selected_fetch)
    extra = source.extra_spend if source is not None else None
    monthly_extra = extra if extra is not None and extra.used_usd > 0 else None
    status = None
    if reset_pending:
        status = "Reset time passed · awaiting updated usage"
    elif over_plan and monthly_extra is None:
        # Keep the setting visible when no monthly-spend row can carry it.
        status = "Extra usage enabled"
    error = pq.last_output.result.error if not isinstance(pq.last_output.result, FetchSuccess) else None
    return ProviderView(
        provider=pq.provider,
        account_id=pq.account_id,
        account_label=pq.account_label,
        plan_type=pq.plan_type,
        account_tier=pq.account_tier,
        error_summary=_error_summary(error),
        error_detail=error,
        label=" · ".join(
            filter(
                None,
                [
                    _PROVIDER_LABELS.get(pq.provider, pq.provider),
                    pq.account_label,
                    pq.account_tier or pq.plan_type,
                    org_label,
                ],
            )
        ),
        balances=balances,
        grants=grants,
        stale_since=stale_since,
        stale_at=observed_at + stale_after if observed_at is not None else None,
        status=status,
        display=selection,
        last_output=pq.last_output,
        last_success=pq.last_success,
        currently_over_plan=over_plan,
        extra_status="active" if over_plan else "informational" if monthly_extra is not None else "none",
        monthly_extra_spend=monthly_extra,
        paid_credits_active=paid_active,
        burn=status_for(pq.provider, now),
        display_windows=display_windows,
        display_openai_platform_credits=display_openai_platform_credits,
        display_anthropic_platform_credits=display_anthropic_credits,
        summary_tint=tint,
        summary_index=index,
    )


def _error_summary(error: str | None) -> str | None:
    if error is None:
        return None
    if error in {"no credentials found", "no codex auth found"}:
        return "Credentials unavailable"
    if error.startswith("HTTP 401") or "invalid_token" in error or "token refresh failed" in error:
        return "Authentication failed"
    return "Refresh failed"


def _active_anthropic_tranches(
    tranches: list[AnthropicPlatformTranche], now: datetime
) -> list[AnthropicPlatformTranche]:
    """Keep funded Anthropic tranches whose reported expiry is still in the future."""
    return [
        tranche
        for tranche in tranches
        if (tranche.expires_at is None or tranche.expires_at > now)
        and tranche.remaining.credits is not None
        and tranche.remaining.credits.amount_minor > 0
    ]


def _window_view(
    window: QuotaWindow, now: datetime, is_short: bool, observed_at: datetime | None, stale: bool
) -> WindowView:
    deadline = window.reset_at
    if deadline is None and observed_at is not None and window.reset_seconds > 0:
        deadline = observed_at + timedelta(seconds=window.reset_seconds)
    reset_pending = deadline is not None and deadline <= now
    if deadline is not None:
        window = window.model_copy(
            update={"reset_at": deadline, "reset_seconds": max(0.0, (deadline - now).total_seconds())}
        )
    exhausted = is_exhausted(window)
    pace = None if exhausted or reset_pending or stale else compute_pace(window)
    if deadline is None:
        reset = "unknown"
        elapsed = 0.0
    else:
        reset = "awaiting update" if reset_pending else format_duration(window.reset_seconds)
        elapsed = max(0.0, min(1.0, (window.window_seconds - window.reset_seconds) / window.window_seconds))
    return WindowView(
        **window.model_dump(),
        label=format_window_label(window),
        used=display_used_percent(window),
        reset=reset,
        pace=format_pace(pace),
        forecast=None if reset_pending or stale else "exhausted" if exhausted else format_pace_forecast(pace),
        exhaustion_duration=format_exhaustion_duration(pace),
        tint="stale"
        if stale or reset_pending
        else "hot"
        if exhausted
        else cast(Tint, tint_for(pace, window.used_percent, is_short=is_short)),
        elapsed=elapsed,
        exhausted=exhausted,
        reset_pending=reset_pending,
    )


# Keep the default visibility rule in sync with dashboard/shared/presentation.ts.
def show_reset_credits(count: int | None, windows: list[WindowView], *, details: bool = False) -> bool:
    return count is not None and (
        count > 0
        or details
        or (any(window.exhausted for window in windows) and not any(window.reset_pending for window in windows))
    )


def _reset_grant_rows(result: FetchSuccess | None, now: datetime) -> list[GrantView]:
    if result is None:
        return []
    groups: dict[tuple[str, datetime | None, str | None], tuple[int, int]] = {}
    for grant in result.claude_reset_grants or []:
        if grant.remaining == 0 or (grant.expires_at is not None and grant.expires_at <= now):
            continue
        status = (
            "paused" if grant.paused else "scheduled" if grant.starts_at is not None and grant.starts_at > now else None
        )
        key = (grant.label, grant.expires_at, status)
        remaining, original = groups.get(key, (0, 0))
        groups[key] = (remaining + grant.remaining, original + grant.original)
    return [
        GrantView(
            label=label,
            remaining=str(remaining),
            original=str(original),
            original_repeats_remaining=original == remaining,
            expires_at=expiry,
            status=status,
        )
        for (label, expiry, status), (remaining, original) in groups.items()
    ]


def _credit_rows(
    selection: DisplaySelection,
    openai: OpenAIPlatformCredits | None,
    anthropic: AnthropicPlatformCredits | None,
    stale_since: datetime | None,
    *,
    now: datetime,
    stale_after: timedelta,
    inline_anthropic_org: bool = False,
) -> tuple[list[BalanceView], list[GrantView]]:
    balances: list[BalanceView] = []
    grants: list[GrantView] = []
    prepaid = selection.prepaid_balance
    prepaid_observed_at = (
        selection.prepaid_stale_since if selection.prepaid_stale_since != selection.observed_at else None
    )
    if prepaid is not None:
        exact = format_prepaid_balance(prepaid) if prepaid.kind == "available" else "unavailable"
        summary = (
            format_summary_minor_currency(prepaid.amount_minor, prepaid.exponent, prepaid.currency)
            if prepaid.kind == "available"
            else exact
        )
        balances.append(
            BalanceView(
                label="Balance",
                value=summary,
                pool_detail="Claude prepaid credits",
                exact_value=(
                    exact
                    if prepaid.kind == "available"
                    and summary_hides_fraction(
                        Decimal(prepaid.amount_minor).scaleb(-prepaid.exponent),
                        2 if prepaid.currency == "USD" else prepaid.exponent,
                    )
                    else None
                ),
                observed_at=prepaid_observed_at,
                stale_at=prepaid_observed_at + stale_after if prepaid_observed_at else None,
                stale_since=(
                    prepaid_observed_at
                    if prepaid_observed_at is not None
                    and prepaid_observed_at != stale_since
                    and now - prepaid_observed_at >= stale_after
                    else None
                ),
            )
        )
    result = selection.result
    if result is not None and result.paid_credits is not None:
        credits = result.paid_credits
        value = format_paid_credit_balance(credits.balance, credits.unlimited)
        balances.append(BalanceView(label="" if value.endswith(" credits") else "Paid credits", value=value))
    if openai is not None:
        exact = format_exact_usd(openai.total_available_usd)
        summary = format_summary_usd(openai.total_available_usd)
        balances.append(
            BalanceView(
                label="Balance",
                value=summary,
                exact_value=exact if summary_hides_fraction(openai.total_available_usd) else None,
            )
        )
        for grant in openai.grants:
            remaining_amount = grant.granted_usd - grant.used_usd
            remaining_label = format_summary_usd(remaining_amount)
            exact_remaining = format_exact_usd(remaining_amount)
            grants.append(
                GrantView(
                    label="Grant",
                    remaining=remaining_label,
                    exact_remaining=exact_remaining if summary_hides_fraction(remaining_amount) else None,
                    original=format_exact_usd(grant.granted_usd),
                    original_repeats_remaining=same_at_precision(grant.granted_usd, remaining_amount),
                    expires_at=grant.expires_at,
                    status="scheduled"
                    if grant.is_scheduled
                    else "held"
                    if grant.is_held_for_prepaid_transition
                    else None,
                )
            )
    if anthropic is not None:
        for org in anthropic.organizations:
            balance = org.balance.credits if org.balance is not None else None
            value = (
                format_summary_minor_currency(balance.amount_minor, balance.exponent, org.currency or "USD")
                if balance is not None
                else "unavailable"
            )
            exact = (
                format_minor_currency(balance.amount_minor, balance.exponent, org.currency or "USD")
                if balance is not None
                else value
            )
            if org.error is not None:
                value = "lookup failed"
            balances.append(
                BalanceView(
                    label="Balance",
                    value=value,
                    exact_value=(
                        exact
                        if balance is not None
                        and org.error is None
                        and summary_hides_fraction(
                            Decimal(balance.amount_minor).scaleb(-balance.exponent),
                            2 if (org.currency or "USD") == "USD" else balance.exponent,
                        )
                        else None
                    ),
                    group=None if inline_anthropic_org else org.name,
                    error=org.error,
                )
            )
            for label, tranches in (("Grant", org.tranches), ("Promo grant", org.promo_tranches)):
                for tranche in tranches:
                    remaining, original = tranche.remaining.credits, tranche.granted.credits
                    if remaining is None or original is None:
                        continue
                    products = sorted(
                        {
                            _scope_product(item.product, item.model_family, item.model_version)
                            for item in tranche.scope.applies_to
                        }
                    )
                    scope = ", ".join(products) or (
                        tranche.scope.kind if tranche.scope.kind not in {"unrestricted", "unscoped"} else None
                    )
                    broad_scope = (
                        tranche.scope.kind == "scoped"
                        and {item.product for item in tranche.scope.applies_to} == _BROAD_API_PRODUCTS
                        and all(
                            item.model_family is None and item.model_version is None
                            for item in tranche.scope.applies_to
                        )
                    )
                    grants.append(
                        GrantView(
                            label=label,
                            remaining=format_summary_minor_currency(
                                remaining.amount_minor, remaining.exponent, tranche.currency
                            ),
                            exact_remaining=(
                                format_minor_currency(remaining.amount_minor, remaining.exponent, tranche.currency)
                                if summary_hides_fraction(
                                    Decimal(remaining.amount_minor).scaleb(-remaining.exponent),
                                    2 if tranche.currency == "USD" else remaining.exponent,
                                )
                                else None
                            ),
                            original=format_minor_currency(original.amount_minor, original.exponent, tranche.currency),
                            original_repeats_remaining=same_at_precision(
                                Decimal(original.amount_minor).scaleb(-original.exponent),
                                Decimal(remaining.amount_minor).scaleb(-remaining.exponent),
                                2 if tranche.currency == "USD" else max(original.exponent, remaining.exponent),
                            ),
                            expires_at=tranche.expires_at,
                            scope=None if broad_scope else scope,
                            scope_detail=scope if broad_scope else None,
                            group=None if inline_anthropic_org else org.name,
                        )
                    )
    return balances, grants


def _scope_product(product: str, family: str | None, version: str | None) -> str:
    label = _PRODUCT_LABELS.get(product, product)
    family_label = family.capitalize() if family in {"opus", "sonnet", "haiku"} else family
    qualifiers = ", ".join(value for value in (family_label, version) if value)
    return f"{label} ({qualifiers})" if qualifiers else label


def currently_over_plan(out: ProviderFetch) -> bool:
    """Included quota exhausted with extra usage enabled, without inferring live requests."""
    if not isinstance(out.result, FetchSuccess):
        return False
    extra = out.result.extra_spend
    if extra is None or not extra.is_enabled:
        return False
    return any(is_exhausted(window) for window in out.result.windows if window.display)


def _paid_credits_active(out: ProviderFetch) -> bool:
    if not isinstance(out.result, FetchSuccess) or out.result.paid_credits is None:
        return False
    credits = out.result.paid_credits
    if not credits.unlimited and credits.balance is not None:
        try:
            if Decimal(credits.balance) <= 0:
                return False
        except InvalidOperation:
            return False
    return any(is_exhausted(window) for window in out.result.windows if window.display)
