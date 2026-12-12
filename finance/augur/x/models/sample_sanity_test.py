from __future__ import annotations

import numpy as np
import pytest_bazel

from finance.augur.model.exogenous import (
    ExogenousSamplingRequest,
    SampledExogenousBundle,
    level_series_request_channels,
)
from finance.augur.model.series import (
    SP500_SYMBOL,
    HomeValueKey,
    IssuerId,
    LocationId,
    PrivateEquityEventKindCode,
    SecurityKey,
)
from finance.augur.model.testing import ConstantFrameModel, PrivateEquityChannels
from finance.augur.x.models.sample_sanity import (
    EventKindObservedCheck,
    EventSeriesSanityCheck,
    LevelSeriesSanityCheck,
    LevelThresholdProbabilityBound,
    MonthlyPercentileBound,
    MonthlyPercentileRangeBound,
    PercentileBound,
    PercentileRangeBound,
    PrivateEquityMarkSanityCheck,
    SampleSanitySpec,
    SanityStatus,
    evaluate_sample_checks,
    partition_spec_coverage,
)

_HORIZON_MONTHS = 12
_ROLLOUT_COUNT = 8
_SP500_LEVEL = 1000.0

# A passing band straddles the constant level; the failing band sits entirely above it.
_PASSING_BAND = MonthlyPercentileRangeBound(
    month=12, lower_percentile=1, upper_percentile=99, lower=900.0, upper=1100.0
)
_FAILING_BAND = MonthlyPercentileRangeBound(
    month=12, lower_percentile=1, upper_percentile=99, lower=2000.0, upper=3000.0
)


def _spec_with_bands(*bands: MonthlyPercentileRangeBound) -> SampleSanitySpec:
    return SampleSanitySpec(
        horizon_months=_HORIZON_MONTHS,
        rollout_count=_ROLLOUT_COUNT,
        level_checks=(LevelSeriesSanityCheck(key=SecurityKey(symbol=SP500_SYMBOL), value_percentile_ranges=bands),),
    )


def _sample_constant_sp500(*, horizon_months: int = _HORIZON_MONTHS) -> SampledExogenousBundle:
    model = ConstantFrameModel(levels={SecurityKey(symbol=SP500_SYMBOL): _SP500_LEVEL})
    request = ExogenousSamplingRequest(
        horizon_months=horizon_months,
        rollout_seeds=tuple(range(_ROLLOUT_COUNT)),
        **level_series_request_channels(frozenset({SecurityKey(symbol=SP500_SYMBOL)})),
    )
    return model.sample(request)


def test_evaluate_sample_checks_reports_pass_and_fail() -> None:
    """A passing and a failing band against the same deterministic series both surface."""

    sampled = _sample_constant_sp500()
    results = evaluate_sample_checks(
        _spec_with_bands(_PASSING_BAND, _FAILING_BAND),
        sampled,
        rollout_count=_ROLLOUT_COUNT,
        horizon_months=_HORIZON_MONTHS,
    )

    statuses = {result.status for result in results}
    assert SanityStatus.PASS in statuses
    assert SanityStatus.FAIL in statuses

    failures = [result for result in results if result.status == SanityStatus.FAIL]
    # The above-the-level band is the only band that should fail.
    assert any("2000" in failure.detail and "3000" in failure.detail for failure in failures)
    # The passing range band records the observed percentile values it bounded.
    passing_ranges = [r for r in results if r.kind == "percentile_range" and r.status == SanityStatus.PASS]
    assert passing_ranges
    assert all(r.observed == (_SP500_LEVEL, _SP500_LEVEL) for r in passing_ranges)


def test_evaluate_sample_checks_skips_bands_beyond_sampled_horizon() -> None:
    """A band whose month exceeds the sampled horizon is skipped, not indexed OOB."""

    far_band = MonthlyPercentileRangeBound(
        month=120, lower_percentile=1, upper_percentile=99, lower=900.0, upper=1100.0
    )
    sampled = _sample_constant_sp500()
    results = evaluate_sample_checks(
        _spec_with_bands(far_band), sampled, rollout_count=_ROLLOUT_COUNT, horizon_months=_HORIZON_MONTHS
    )

    skipped = [result for result in results if result.status == SanityStatus.SKIPPED]
    assert len(skipped) == 1
    assert skipped[0].detail == f"month 120 > sampled horizon {_HORIZON_MONTHS}"


def test_evaluate_sample_checks_surfaces_unmodeled_level_check() -> None:
    """A level check whose key the sampler can't emit returns one `unmodeled` summary row."""

    unmodeled_key = HomeValueKey(location_id=LocationId("prices_of_tea_china"))
    spec = SampleSanitySpec(
        horizon_months=_HORIZON_MONTHS,
        rollout_count=_ROLLOUT_COUNT,
        level_checks=(
            LevelSeriesSanityCheck(key=SecurityKey(symbol=SP500_SYMBOL), value_percentile_ranges=(_PASSING_BAND,)),
            LevelSeriesSanityCheck(
                key=unmodeled_key,
                value_percentile_ranges=(_PASSING_BAND, _FAILING_BAND),
                threshold_probability_bounds=(),
            ),
        ),
    )
    model = ConstantFrameModel(levels={SecurityKey(symbol=SP500_SYMBOL): _SP500_LEVEL})
    modeled_level, modeled_pe, unmodeled_level, unmodeled_pe = partition_spec_coverage(spec, model)
    assert modeled_level == frozenset({SecurityKey(symbol=SP500_SYMBOL)})
    assert unmodeled_level == frozenset({unmodeled_key})
    assert modeled_pe == frozenset()
    assert unmodeled_pe == frozenset()
    sampled = _sample_constant_sp500()
    results = evaluate_sample_checks(
        spec,
        sampled,
        rollout_count=_ROLLOUT_COUNT,
        horizon_months=_HORIZON_MONTHS,
        unmodeled_level_keys=unmodeled_level,
        unmodeled_pe_issuers=unmodeled_pe,
    )

    # The unmodeled level check collapses to a single summary row regardless of how many bands
    # it carried, and never indexes into the (absent) series — proves the partition gate works.
    unmodeled_rows = [result for result in results if result.status == SanityStatus.UNMODELED]
    assert len(unmodeled_rows) == 1
    assert unmodeled_rows[0].series_id == unmodeled_key.wire_id
    assert unmodeled_rows[0].kind == "unmodeled"
    # Other bands (against the modeled SP500 series) still surface.
    assert any(result.kind == "percentile_range" and result.status == SanityStatus.PASS for result in results)


def test_evaluate_sample_checks_surfaces_unmodeled_pe_mark_check() -> None:
    """A PE mark check whose issuer the sampler can't emit returns one `unmodeled` summary row."""

    spec = SampleSanitySpec(
        horizon_months=_HORIZON_MONTHS,
        rollout_count=_ROLLOUT_COUNT,
        private_equity_mark_checks=(
            PrivateEquityMarkSanityCheck(issuer_id=IssuerId("unmodeled_co"), initial_value=100.0),
        ),
    )
    model = ConstantFrameModel(levels={SecurityKey(symbol=SP500_SYMBOL): _SP500_LEVEL})
    _, _, unmodeled_level, unmodeled_pe = partition_spec_coverage(spec, model)
    assert unmodeled_pe == frozenset({IssuerId("unmodeled_co")})
    sampled = _sample_constant_sp500()
    results = evaluate_sample_checks(
        spec,
        sampled,
        rollout_count=_ROLLOUT_COUNT,
        horizon_months=_HORIZON_MONTHS,
        unmodeled_level_keys=unmodeled_level,
        unmodeled_pe_issuers=unmodeled_pe,
    )

    assert len(results) == 1
    assert results[0].status == SanityStatus.UNMODELED
    assert "unmodeled_co" in results[0].series_id


def test_mark_bands_use_each_rollouts_initial_mark_and_the_sampled_horizon() -> None:
    issuer = IssuerId("example")
    model = ConstantFrameModel(
        private_equity={issuer: PrivateEquityChannels(mark_usd_per_unit=np.array([[10.0, 20.0], [40.0, 20.0]]))}
    )
    sampled = model.sample(
        ExogenousSamplingRequest(
            horizon_months=1, rollout_seeds=(1, 2), required_private_equity_issuers=frozenset({issuer})
        )
    )
    threshold = LevelThresholdProbabilityBound(
        month=1,
        comparison="gt",
        threshold_kind="ratio_of_initial",
        threshold=1,
        probability_lower=0.5,
        probability_upper=0.5,
    )
    spec = SampleSanitySpec(
        horizon_months=12,
        rollout_count=8,
        private_equity_mark_checks=(
            PrivateEquityMarkSanityCheck(
                issuer_id=issuer,
                ratio_percentile_bounds=(MonthlyPercentileBound(month=1, percentile=50, upper=1),),
                ratio_percentile_ranges=(
                    MonthlyPercentileRangeBound(month=1, lower_percentile=0, upper_percentile=100, lower=0.5, upper=2),
                ),
                threshold_probability_bounds=(threshold, threshold.model_copy(update={"month": 2})),
            ),
        ),
    )
    median, spread, probability, skipped = evaluate_sample_checks(spec, sampled, rollout_count=2, horizon_months=1)
    assert (median.observed, median.status) == ((1.25,), SanityStatus.FAIL)
    assert (spread.observed, spread.status) == ((0.5, 2.0), SanityStatus.PASS)
    assert (probability.observed, probability.status) == ((0.5,), SanityStatus.PASS)
    assert (skipped.month, skipped.observed, skipped.status) == (2, (), SanityStatus.SKIPPED)
    assert skipped.expected_lower == skipped.expected_upper == 0.5


def test_event_bands_distinguish_active_month_count_from_occurrence_probability() -> None:
    issuer = IssuerId("example")
    tender = PrivateEquityEventKindCode.TENDER
    events = np.array([[0, tender, tender], [0, 0, 0]])
    model = ConstantFrameModel(
        private_equity={
            issuer: PrivateEquityChannels(
                mark_usd_per_unit=10.0, event_kind_code=events, sale_opportunity_active=events == tender
            )
        }
    )
    sampled = model.sample(
        ExogenousSamplingRequest(
            horizon_months=2, rollout_seeds=(1, 2), required_private_equity_issuers=frozenset({issuer})
        )
    )
    spec = SampleSanitySpec(
        horizon_months=2,
        rollout_count=2,
        event_checks=(
            EventSeriesSanityCheck(
                issuer_id=issuer,
                active_count_percentile_bounds=(PercentileBound(percentile=100, upper=1),),
                active_count_percentile_ranges=(
                    PercentileRangeBound(lower_percentile=0, upper_percentile=100, lower=0, upper=2),
                ),
            ),
        ),
        event_kind_observed_checks=(
            EventKindObservedCheck(
                issuer_id=issuer,
                event_kind_codes=(tender,),
                by_month=1,
                count_op="at_least_one",
                probability_lower=0.5,
                probability_upper=0.5,
            ),
        ),
    )
    probability, maximum, spread = evaluate_sample_checks(spec, sampled, rollout_count=2, horizon_months=2)
    assert (probability.observed, probability.status) == ((0.5,), SanityStatus.PASS)
    assert (maximum.observed, maximum.status) == ((2.0,), SanityStatus.FAIL)
    assert (spread.observed, spread.status) == ((0.0, 2.0), SanityStatus.PASS)
    assert maximum.month is spread.month is None


if __name__ == "__main__":
    pytest_bazel.main()
