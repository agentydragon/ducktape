from datetime import UTC, datetime, timedelta
from decimal import Decimal

import pytest_bazel

from dashboard.aiquota.models import (
    AllQuotas,
    AnthropicPlatformCreditAmount,
    AnthropicPlatformCredits,
    AnthropicPlatformCreditValue,
    AnthropicPlatformOrganization,
    AnthropicPlatformProduct,
    AnthropicPlatformScope,
    AnthropicPlatformTranche,
    ClaudeResetGrant,
    ExtraSpend,
    FetchError,
    FetchSuccess,
    OpenAIPlatformCreditGrant,
    OpenAIPlatformCredits,
    PaidCredits,
    PrepaidBalanceAvailable,
    ProviderFetch,
    ProviderQuota,
    QuotaWindow,
    SuccessfulProviderFetch,
)
from dashboard.aiquota.render.view_model import GrantView, currently_over_plan, refresh_view, to_view

if __name__ == "__main__":
    pytest_bazel.main()


_NOW = datetime(2026, 1, 15, 12, 0, 0, tzinfo=UTC)


def _provider(name: str, result: FetchSuccess | FetchError) -> ProviderQuota:
    return ProviderQuota(provider=name, last_output=ProviderFetch(fetched_at=_NOW, result=result))


def _quotas(*providers: ProviderQuota) -> AllQuotas:
    return AllQuotas(fetched_at=_NOW, providers=list(providers))


def test_old_grant_payload_keeps_original_string_visible() -> None:
    grant = GrantView.model_validate({"label": "Grant", "remaining": "$5", "original": "$5.00", "expires_at": None})
    assert grant.original == "$5.00"
    assert not grant.original_repeats_remaining


def test_credit_display_ignores_subcent_artifacts_without_changing_source_values() -> None:
    granted = Decimal("100.000000000000001")
    used = Decimal("0.000000000000001")
    credits = OpenAIPlatformCredits(
        total_available_usd=granted,
        total_paid_available_usd=granted,
        grants=[
            OpenAIPlatformCreditGrant(
                granted_usd=granted,
                used_usd=used,
                effective_at=_NOW - timedelta(days=1),
                expires_at=_NOW + timedelta(days=1),
                is_scheduled=False,
                is_held_for_prepaid_transition=False,
            )
        ],
    )
    quota = _quotas(_provider("openai_platform", FetchSuccess(openai_platform_credits=credits)))
    view = to_view(quota, _NOW).providers[0]
    assert view.balances[0].value == "$100"
    assert view.balances[0].exact_value is None
    assert view.grants[0].remaining == "$100"
    assert view.grants[0].exact_remaining is None
    assert view.grants[0].original_repeats_remaining
    assert view.display_openai_platform_credits == credits


def test_non_usd_credit_display_keeps_provider_minor_unit_precision() -> None:
    original = AnthropicPlatformCreditValue(credits=AnthropicPlatformCreditAmount(amount_minor=10002, exponent=3))
    remaining = AnthropicPlatformCreditValue(credits=AnthropicPlatformCreditAmount(amount_minor=10001, exponent=3))
    tranche = AnthropicPlatformTranche(
        id="kwd-grant",
        currency="KWD",
        granted_at=_NOW,
        granted=original,
        remaining=remaining,
        scope=AnthropicPlatformScope(kind="restricted"),
    )
    credits = AnthropicPlatformCredits(
        organizations=[
            AnthropicPlatformOrganization(
                uuid="kwd-org", name="KWD org", currency="KWD", balance=original, tranches=[tranche]
            )
        ]
    )
    quota = _quotas(_provider("anthropic_platform", FetchSuccess(anthropic_platform_credits=credits)))
    view = to_view(quota, _NOW).providers[0]
    assert view.balances[0].value == "10 KWD"
    assert view.balances[0].exact_value == "10.002 KWD"
    assert view.grants[0].remaining == "10 KWD"
    assert view.grants[0].exact_remaining == "10.001 KWD"
    assert not view.grants[0].original_repeats_remaining


def test_claude_reset_rows_group_counts_keep_scope_and_hide_expired() -> None:
    expiry = _NOW + timedelta(days=2)
    result = FetchSuccess(
        claude_reset_grants=[
            ClaudeResetGrant(label="Fable resets", remaining=1, original=1, expires_at=expiry, usable_now=False),
            ClaudeResetGrant(label="Fable resets", remaining=1, original=1, expires_at=expiry, usable_now=True),
            ClaudeResetGrant(label="Full resets", remaining=1, original=1, expires_at=expiry, paused=True),
            ClaudeResetGrant(label="Fable resets", remaining=0, original=1, expires_at=expiry),
            ClaudeResetGrant(label="Fable resets", remaining=1, original=1, expires_at=_NOW - timedelta(seconds=1)),
        ]
    )
    quotas = _quotas(_provider("claude", result))
    view = to_view(quotas, _NOW).providers[0]
    assert [(grant.label, grant.remaining, grant.original, grant.status) for grant in view.grants] == [
        ("Fable resets", "2", "2", None),
        ("Full resets", "1", "1", "paused"),
    ]
    assert refresh_view(to_view(quotas, _NOW), expiry).providers[0].grants == []
    assert len(result.claude_reset_grants or []) == 5


def _fetch(
    short_window: QuotaWindow | None = None,
    long_window: QuotaWindow | None = None,
    extra_spend: ExtraSpend | None = None,
    paid_credits: PaidCredits | None = None,
) -> ProviderFetch:
    return ProviderFetch(
        fetched_at=_NOW,
        result=FetchSuccess(
            windows=[window for window in (short_window, long_window) if window],
            extra_spend=extra_spend,
            paid_credits=paid_credits,
        ),
    )


def test_feature_off_is_not_over_plan() -> None:
    # is_enabled=False (no credit card / opted out) → never over plan, no matter the 7d window.
    fetch = _fetch(
        long_window=QuotaWindow(used_percent=100, reset_seconds=0, window_seconds=604800),
        extra_spend=ExtraSpend(is_enabled=False, monthly_limit_usd=100, used_usd=0, utilization=0),
    )
    assert not currently_over_plan(fetch)


def test_short_window_exhausted_with_feature_on_is_over_plan() -> None:
    # 5h window exhausted (burning extra) but 7d window still has headroom.
    fetch = _fetch(
        short_window=QuotaWindow(used_percent=105, reset_seconds=1200, window_seconds=18000),
        long_window=QuotaWindow(used_percent=96, reset_seconds=86400, window_seconds=604800),
        extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=4600, used_usd=3120, utilization=67),
    )
    assert currently_over_plan(fetch)


def test_extra_status_transitions() -> None:
    quotas = _quotas(
        # over plan
        ProviderQuota(
            provider="claude",
            last_output=_fetch(
                long_window=QuotaWindow(used_percent=100, reset_seconds=86400, window_seconds=604800),
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=50, utilization=50),
            ),
        ),
        # informational: feature on, money spent this month, but prepaid has room
        ProviderQuota(
            provider="codex",
            last_output=_fetch(
                long_window=QuotaWindow(used_percent=5, reset_seconds=86400, window_seconds=604800),
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=10, utilization=10),
            ),
        ),
        # none: no extra spend at all
        ProviderQuota(
            provider="zai",
            last_output=_fetch(long_window=QuotaWindow(used_percent=5, reset_seconds=86400, window_seconds=604800)),
        ),
        # none: feature on but nothing spent yet this month
        ProviderQuota(
            provider="opus",
            last_output=_fetch(
                long_window=QuotaWindow(used_percent=5, reset_seconds=86400, window_seconds=604800),
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=0, utilization=0),
            ),
        ),
    )
    statuses = {pv.provider: pv.extra_status for pv in to_view(quotas, _NOW).providers}
    assert statuses == {"claude": "active", "codex": "informational", "zai": "none", "opus": "none"}


def test_paid_credits_active_only_with_balance_and_exhausted_window() -> None:
    window = QuotaWindow(used_percent=100, reset_seconds=1200, window_seconds=18000)
    providers = [
        ProviderQuota(provider=name, last_output=_fetch(short_window=window, paid_credits=PaidCredits(balance=balance)))
        for name, balance in (("positive", "12.5"), ("empty", "0"))
    ]
    providers.append(ProviderQuota(provider="no_credits", last_output=_fetch(short_window=window)))
    statuses = {view.provider: view.paid_credits_active for view in to_view(_quotas(*providers), _NOW).providers}
    assert statuses == {"positive": True, "empty": False, "no_credits": False}


def test_status_keeps_only_distinct_current_extra_enablement() -> None:
    exhausted = QuotaWindow(used_percent=100, reset_seconds=1200, window_seconds=18000)
    quotas = _quotas(
        ProviderQuota(
            provider="extra",
            last_output=_fetch(
                short_window=exhausted,
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=25, utilization=25),
            ),
        ),
        ProviderQuota(
            provider="extra_without_spend_row",
            last_output=_fetch(
                short_window=exhausted,
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=0, utilization=0),
            ),
        ),
        ProviderQuota(
            provider="paid", last_output=_fetch(short_window=exhausted, paid_credits=PaidCredits(balance="500"))
        ),
        ProviderQuota(provider="plain", last_output=_fetch(short_window=exhausted)),
    )

    views = {view.provider: view for view in to_view(quotas, _NOW).providers}

    assert views["extra"].status is None
    assert views["extra"].currently_over_plan
    assert views["extra"].monthly_extra_spend is not None
    assert views["extra_without_spend_row"].status == "Extra usage enabled"
    assert views["paid"].status is None
    assert any(balance.value == "500 credits" and not balance.label for balance in views["paid"].balances)
    assert views["plain"].status is None


def test_pace_and_tint_cover_the_full_window_even_when_forecasts_are_suppressed() -> None:
    for remaining, used, delta, tint in (
        (100, 0, "0 pp", "ok"),
        (99, 25, "+24 pp", "hot"),
        (95, 15, "+10 pp", "warn"),
        (5, 75, "-20 pp", "cool"),
        (1, 70, "-29 pp", "cool"),
        (1, 98.8, "0 pp", "ok"),
        (1, 99.2, "0 pp", "ok"),
    ):
        window = QuotaWindow(used_percent=used, reset_seconds=remaining, window_seconds=100)
        quotas = _quotas(_provider("codex", FetchSuccess(windows=[window])))
        view = to_view(quotas, _NOW).providers[0]
        (shown,) = view.display_windows
        assert (shown.pace, shown.tint, view.summary_tint) == (delta, tint, tint)
        assert (shown.forecast, shown.exhaustion_duration) == (None, None)


def test_summary_prefers_the_last_exhausted_window_to_reset_among_hot_windows() -> None:
    short = QuotaWindow(used_percent=100, reset_seconds=1800, window_seconds=18000)
    for weekly_used, weekly_remaining, expected in ((20, 598752, 0), (100, 600, 0), (100, 3600, 1)):
        weekly = QuotaWindow(used_percent=weekly_used, reset_seconds=weekly_remaining, window_seconds=604800)
        quotas = _quotas(_provider("codex", FetchSuccess(windows=[short, weekly])))
        view = to_view(quotas, _NOW).providers[0]
        assert [window.tint for window in view.display_windows] == ["hot", "hot"]
        assert (view.summary_index, view.summary_tint) == (expected, "hot")


def test_exhaustion_with_unknown_reset_takes_priority_over_a_countdown() -> None:
    for short_reset, weekly_reset, expected in ((0, 1800, 0), (1800, 0, 1)):
        short = QuotaWindow(used_percent=100, reset_seconds=short_reset, window_seconds=18000)
        weekly = QuotaWindow(used_percent=100, reset_seconds=weekly_reset, window_seconds=604800)
        quotas = _quotas(_provider("codex", FetchSuccess(windows=[short, weekly])))
        view = to_view(quotas, _NOW).providers[0]
        assert view.summary_index == expected


def test_window_presentation_updates_from_one_snapshot() -> None:
    window = QuotaWindow(
        used_percent=60, reset_seconds=9000, window_seconds=18000, reset_at=_NOW + timedelta(hours=2, minutes=30)
    )
    quota = _quotas(ProviderQuota(provider="claude", last_output=_fetch(short_window=window)))
    first = to_view(quota, _NOW).providers[0]
    later = to_view(quota, _NOW + timedelta(minutes=5)).providers[0]
    assert (first.display_windows[0].pace, first.summary_tint, first.summary_index) == ("+10 pp", "warn", 0)
    assert (later.display_windows[0].pace, later.summary_tint) == ("+8 pp", "warn")
    assert (first.display_windows[0].reset, later.display_windows[0].reset) == ("2h 30m", "2h 25m")
    assert (first.display_windows[0].forecast, first.display_windows[0].exhaustion_duration) == (
        "0% left in ~1h 40m",
        "1h 40m",
    )
    assert (first.display_windows[0].elapsed, later.display_windows[0].elapsed) == (0.5, 31 / 60)


def test_openai_platform_grants_filter_tracks_time_and_preserves_snapshot() -> None:
    def grant(used: int, expires: datetime | None, *, scheduled: bool = False) -> OpenAIPlatformCreditGrant:
        return OpenAIPlatformCreditGrant(
            granted_usd=Decimal(10),
            used_usd=Decimal(used),
            effective_at=_NOW - timedelta(days=1),
            expires_at=expires,
            is_scheduled=scheduled,
            is_held_for_prepaid_transition=False,
        )

    credits = OpenAIPlatformCredits(
        total_available_usd=Decimal(20),
        total_paid_available_usd=Decimal(20),
        grants=[
            grant(0, _NOW + timedelta(hours=1)),
            grant(1, _NOW),
            grant(10, None),
            grant(2, None),
            grant(10, None, scheduled=True),
        ],
    )
    success = FetchSuccess(openai_platform_credits=credits)
    quota = _quotas(_provider("openai_platform", success))
    first = to_view(quota, _NOW).providers[0]
    assert first.display_openai_platform_credits is not None
    assert first.display_openai_platform_credits.grants == [credits.grants[i] for i in (0, 3, 4)]
    assert isinstance(first.last_output.result, FetchSuccess)
    assert first.last_output.result.openai_platform_credits == credits

    quota.providers[0].last_success = SuccessfulProviderFetch(fetched_at=_NOW, result=success)
    quota.providers[0].last_output = ProviderFetch(fetched_at=_NOW, result=FetchError(error="offline"))
    stale = to_view(quota, _NOW + timedelta(hours=1)).providers[0]
    assert stale.display_openai_platform_credits is not None
    assert stale.display_openai_platform_credits.grants == [credits.grants[i] for i in (3, 4)]
    assert stale.last_success is not None
    assert stale.last_success.result.openai_platform_credits == credits


def test_display_selection_preserves_latest_check_and_snapshot_provenance() -> None:
    older = _NOW - timedelta(hours=1)
    old_result = FetchSuccess(windows=[QuotaWindow(used_percent=25, reset_seconds=60, window_seconds=3600)])
    old = SuccessfulProviderFetch(fetched_at=older, result=old_result)
    cases: list[tuple[FetchSuccess | FetchError, SuccessfulProviderFetch | None, str, datetime | None]] = [
        (FetchSuccess(available_reset_credits=0), old, "current", _NOW),
        (FetchSuccess(), old, "last_success", older),
        (FetchError(error="offline"), old, "last_success", older),
        (FetchError(error="offline"), None, "none", None),
        (FetchSuccess(paid_credits=PaidCredits(balance="1")), old, "current", _NOW),
    ]
    for result, prior, expected_source, expected_time in cases:
        pq = ProviderQuota(
            provider="codex", last_output=ProviderFetch(fetched_at=_NOW, result=result), last_success=prior
        )
        view = to_view(_quotas(pq), _NOW).providers[0]
        assert (view.display.source, view.display.observed_at) == (expected_source, expected_time)
        assert view.last_output == pq.last_output
        assert view.display.result == (result if expected_source == "current" else old_result if prior else None)


def test_display_selection_handles_hidden_windows_and_credit_metadata() -> None:
    hidden = QuotaWindow(used_percent=25, reset_seconds=60, window_seconds=3600, display=False)
    result = FetchSuccess(windows=[hidden], available_reset_credits=0, reset_credit_expiry_lookup_failed=True)
    view = to_view(_quotas(_provider("codex", result)), _NOW).providers[0]
    assert view.display.source == "current"
    assert view.display.result == result
    assert view.display_windows == []
    assert view.display.result is not None
    assert view.display.result.available_reset_credits == 0
    assert view.display.result.reset_credit_expiry_lookup_failed


def test_display_selection_retains_prepaid_balance_with_its_own_timestamp() -> None:
    older = _NOW - timedelta(hours=1)
    balance = PrepaidBalanceAvailable(amount_minor=12345, exponent=2, currency="USD")
    prior = SuccessfulProviderFetch(fetched_at=older, result=FetchSuccess(prepaid_balance=balance))
    current = FetchSuccess(available_reset_credits=0)
    pq = ProviderQuota(
        provider="claude", last_output=ProviderFetch(fetched_at=_NOW, result=current), last_success=prior
    )
    view = to_view(_quotas(pq), _NOW).providers[0]
    assert view.display.source == "current"
    assert view.display.prepaid_balance == balance
    assert view.display.prepaid_stale_since == older


def test_anthropic_platform_expiries_filter_without_losing_provider_response() -> None:
    def tranche(identifier: str, expires_at: datetime | None, amount_minor: int) -> AnthropicPlatformTranche:
        amount = AnthropicPlatformCreditValue(
            credits=AnthropicPlatformCreditAmount(amount_minor=amount_minor, exponent=2)
        )
        return AnthropicPlatformTranche(
            id=identifier,
            currency="USD",
            granted_at=_NOW - timedelta(days=1),
            expires_at=expires_at,
            granted=amount,
            remaining=amount,
            scope=AnthropicPlatformScope(kind="unscoped"),
        )

    credits = AnthropicPlatformCredits(
        organizations=[
            AnthropicPlatformOrganization(
                uuid="org-1",
                name="Main org",
                currency="USD",
                balance=AnthropicPlatformCreditValue(
                    credits=AnthropicPlatformCreditAmount(amount_minor=12345, exponent=2)
                ),
                tranches=[
                    tranche("current", _NOW + timedelta(hours=1), 5000),
                    tranche("at-boundary", _NOW, 2000),
                    tranche("expired", _NOW - timedelta(seconds=1), 1000),
                    tranche("empty", None, 0),
                ],
            )
        ]
    )
    quota = _quotas(_provider("anthropic_platform", FetchSuccess(anthropic_platform_credits=credits)))

    first = to_view(quota, _NOW).providers[0]

    assert first.display_anthropic_platform_credits is not None
    assert [item.id for item in first.display_anthropic_platform_credits.organizations[0].tranches] == ["current"]
    assert isinstance(first.last_output.result, FetchSuccess)
    assert first.last_output.result.anthropic_platform_credits == credits

    later = to_view(quota, _NOW + timedelta(hours=1)).providers[0]
    assert later.display_anthropic_platform_credits is not None
    assert later.display_anthropic_platform_credits.organizations[0].tranches == []


def test_unknown_reset_keeps_usage_without_inventing_a_deadline_or_pace() -> None:
    window = QuotaWindow(used_percent=0, reset_seconds=0, window_seconds=18000)
    quotas = _quotas(_provider("zai", FetchSuccess(windows=[window])))
    view = to_view(quotas, _NOW)
    for snapshot in (view, refresh_view(view, _NOW + timedelta(minutes=1))):
        (shown,) = snapshot.providers[0].display_windows
        assert (shown.used, shown.reset_at, shown.reset_pending, shown.reset) == (0, None, False, "unknown")
        assert (shown.pace, shown.forecast, shown.exhaustion_duration) == (None, None, None)
        assert shown.tint == "ok"


def test_reset_boundary_keeps_last_usage_without_predicting_renewal() -> None:
    window = QuotaWindow(used_percent=100, reset_seconds=60, window_seconds=18000, reset_at=_NOW + timedelta(minutes=1))
    quotas = _quotas(ProviderQuota(provider="codex", last_output=_fetch(short_window=window)))
    refreshed = refresh_view(to_view(quotas, _NOW), _NOW + timedelta(minutes=2)).providers[0]
    shown = refreshed.display_windows[0]
    assert refreshed.summary_index == 0
    assert (shown.used, shown.exhausted, shown.reset_pending, shown.reset) == (100, True, True, "awaiting update")
    assert (shown.pace, shown.forecast, shown.exhaustion_duration) == (None, None, None)
    assert refreshed.status == "Reset time passed · awaiting updated usage"
    assert refreshed.display.result is not None
    assert refreshed.display.result.windows[0].reset_seconds == 60


def test_old_success_and_offline_views_suppress_forecasts_without_reselecting() -> None:
    window = QuotaWindow(used_percent=45, reset_seconds=7200, window_seconds=18000)
    quotas = _quotas(ProviderQuota(provider="claude", last_output=_fetch(short_window=window)))
    original = to_view(quotas, _NOW)
    old = refresh_view(original, _NOW + timedelta(minutes=11)).providers[0]
    assert old.display.source == "current"
    assert old.stale_since == _NOW
    assert (
        old.display_windows[0].pace,
        old.display_windows[0].forecast,
        old.display_windows[0].exhaustion_duration,
    ) == (None, None, None)
    offline = refresh_view(original, _NOW + timedelta(minutes=1), connection_error="offline")
    assert offline.connection_error == "offline"
    assert offline.providers[0].stale_since is None
    assert offline.providers[0].display == original.providers[0].display
    assert offline.providers[0].display_windows[0].reset == "1h 59m"


def test_failed_refresh_keeps_recent_fallback_fresh_until_age_deadline() -> None:
    window = QuotaWindow(used_percent=100, reset_seconds=7200, window_seconds=18000)
    result = FetchSuccess(
        windows=[window],
        extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=25.5, utilization=25.5),
        paid_credits=PaidCredits(balance="500"),
    )
    prior = SuccessfulProviderFetch(fetched_at=_NOW, result=result)
    provider = ProviderQuota(
        provider="claude",
        last_output=ProviderFetch(fetched_at=_NOW + timedelta(minutes=1), result=FetchError(error="offline")),
        last_success=prior,
    )
    quotas = _quotas(provider)
    fresh = to_view(quotas, _NOW + timedelta(minutes=9)).providers[0]
    assert fresh.display.source == "last_success"
    assert fresh.error_summary == "Refresh failed"
    assert fresh.stale_since is None
    assert fresh.currently_over_plan
    assert fresh.paid_credits_active
    stale = to_view(quotas, _NOW + timedelta(minutes=10)).providers[0]
    assert stale.stale_since == _NOW
    assert not stale.currently_over_plan
    assert not stale.paid_credits_active


def test_prepaid_fallback_ages_independently_of_fresh_quota() -> None:
    balance = PrepaidBalanceAvailable(amount_minor=12345, exponent=2, currency="USD")
    prior = SuccessfulProviderFetch(
        fetched_at=_NOW - timedelta(minutes=9), result=FetchSuccess(prepaid_balance=balance)
    )
    provider = ProviderQuota(
        provider="claude",
        last_output=ProviderFetch(fetched_at=_NOW, result=FetchSuccess(available_reset_credits=1)),
        last_success=prior,
    )
    view = to_view(_quotas(provider), _NOW)
    assert view.providers[0].stale_since is None
    assert view.providers[0].balances[0].stale_since is None
    assert view.providers[0].balances[0].stale_at == _NOW + timedelta(minutes=1)
    aged = refresh_view(view, _NOW + timedelta(minutes=1)).providers[0]
    assert aged.stale_since is None
    assert aged.balances[0].stale_since == _NOW - timedelta(minutes=9)


def test_normalized_credit_rows_keep_pools_organizations_and_restrictions_separate() -> None:
    amount = AnthropicPlatformCreditValue(credits=AnthropicPlatformCreditAmount(amount_minor=12345, exponent=2))
    organization = AnthropicPlatformOrganization(
        uuid="org",
        name="Main org",
        currency="USD",
        balance=amount,
        promo_tranches=[
            AnthropicPlatformTranche(
                id="promo",
                currency="USD",
                granted_at=_NOW,
                expires_at=_NOW + timedelta(days=30),
                granted=amount,
                remaining=amount,
                scope=AnthropicPlatformScope(kind="restricted"),
            )
        ],
    )
    result = FetchSuccess(
        prepaid_balance=PrepaidBalanceAvailable(amount_minor=2575, exponent=2, currency="USD"),
        paid_credits=PaidCredits(balance="2745.759713"),
        anthropic_platform_credits=AnthropicPlatformCredits(organizations=[organization]),
    )
    view = to_view(_quotas(_provider("claude", result)), _NOW).providers[0]
    assert [(row.label, row.value, row.group) for row in view.balances] == [
        ("Balance", "$26", None),
        ("", "2,746 credits", None),
        ("Balance", "$123", "Main org"),
    ]
    assert [(row.label, row.remaining, row.scope, row.group) for row in view.grants] == [
        ("Promo grant", "$123", "restricted", "Main org")
    ]
    assert view.balances[0].pool_detail == "Claude prepaid credits"
    assert view.balances[0].exact_value == "$25.75"
    assert view.grants[0].original == "$123.45"
    assert view.grants[0].original_repeats_remaining


def test_normalized_prepaid_balances_preserve_exact_minor_units_and_currency() -> None:
    for minor, exponent, currency, expected, exact in (
        (123, 0, "USD", "$123", None),
        (1234567, 3, "EUR", "1,235 EUR", "1,234.567 EUR"),
        (20000, 2, "USD", "$200", None),
        (525, 2, "USD", "$5.25", None),
        (-123, 2, "USD", "-$1.23", None),
        (0, 2, "USD", "$0", None),
    ):
        result = FetchSuccess(
            prepaid_balance=PrepaidBalanceAvailable(amount_minor=minor, exponent=exponent, currency=currency)
        )
        row = to_view(_quotas(_provider("claude", result)), _NOW).providers[0].balances[0]
        assert row.value == expected
        assert row.exact_value == exact


def test_broad_api_promo_scope_is_detail_while_model_and_product_restrictions_remain_visible() -> None:
    amount = AnthropicPlatformCreditValue(credits=AnthropicPlatformCreditAmount(amount_minor=2500, exponent=2))
    scope = AnthropicPlatformScope(
        kind="scoped",
        applies_to=[
            AnthropicPlatformProduct(product=product)
            for product in ("agent_sdk", "api", "batch", "console", "managed-agents", "managed-agents-onprem")
        ],
    )
    tranche = AnthropicPlatformTranche(
        id="broad-api-promo", currency="USD", granted_at=_NOW, granted=amount, remaining=amount, scope=scope
    )
    result = FetchSuccess(
        anthropic_platform_credits=AnthropicPlatformCredits(
            organizations=[
                AnthropicPlatformOrganization(
                    uuid="test-org", name="Broad promo scope", balance=amount, promo_tranches=[tranche]
                )
            ]
        )
    )
    quotas = _quotas(_provider("anthropic_platform", result))
    broad = to_view(quotas, _NOW).providers[0].grants[0]
    assert broad.scope is None
    assert broad.scope_detail is not None
    assert "managed-agents-onprem" in broad.scope_detail

    scope.applies_to[1].model_family = "sonnet"
    restricted = to_view(quotas, _NOW).providers[0].grants[0]
    assert restricted.scope is not None
    assert "api (Sonnet)" in restricted.scope
    assert restricted.scope_detail is None

    scope.applies_to[1].model_family = None
    scope.applies_to.pop()
    assert to_view(quotas, _NOW).providers[0].grants[0].scope is not None


def test_unexhausted_usage_never_rounds_up_to_an_exhausted_display() -> None:
    provider = ProviderQuota(
        provider="codex",
        last_output=_fetch(
            short_window=QuotaWindow(used_percent=99.9, reset_seconds=3600, window_seconds=18000),
            paid_credits=PaidCredits(balance="20"),
        ),
    )
    view = to_view(_quotas(provider), _NOW).providers[0]
    assert view.display_windows[0].used == 99
    assert not view.display_windows[0].exhausted
    assert not view.paid_credits_active


def test_error_summaries_keep_authentication_and_transport_failures_distinct() -> None:
    for error, summary in (
        ("no credentials found", "Credentials unavailable"),
        ("HTTP 401 invalid_token", "Authentication failed"),
        ("HTTP 503 upstream unavailable", "Refresh failed"),
    ):
        view = to_view(_quotas(_provider("claude", FetchError(error=error))), _NOW).providers[0]
        assert (view.error_summary, view.error_detail) == (summary, error)


def test_current_paid_signals_expire_without_losing_monthly_spend() -> None:
    quotas = _quotas(
        ProviderQuota(
            provider="claude",
            last_output=_fetch(
                short_window=QuotaWindow(used_percent=100, reset_seconds=7200, window_seconds=18000),
                extra_spend=ExtraSpend(is_enabled=True, monthly_limit_usd=100, used_usd=25.5, utilization=25.5),
                paid_credits=PaidCredits(balance="500"),
            ),
        )
    )
    original = to_view(quotas, _NOW)
    fresh = original.providers[0]
    assert fresh.currently_over_plan
    assert fresh.paid_credits_active
    refreshed_views = (
        refresh_view(original, _NOW + timedelta(minutes=10)),
        refresh_view(original, _NOW + timedelta(hours=2)),
    )
    for refreshed in refreshed_views:
        provider = refreshed.providers[0]
        assert not provider.currently_over_plan
        assert not provider.paid_credits_active
        assert provider.monthly_extra_spend == fresh.monthly_extra_spend
        assert provider.extra_status == "informational"
    assert [view.providers[0].status for view in refreshed_views] == [
        None,
        "Reset time passed · awaiting updated usage",
    ]
