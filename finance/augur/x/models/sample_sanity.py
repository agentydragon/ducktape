"""Model-agnostic sanity checks for sampled exogenous trajectories."""

from __future__ import annotations

from collections.abc import Collection
from enum import StrEnum
from typing import Literal, Self

import numpy as np
from pydantic import Field, model_validator

from finance.augur.model.exogenous import SampledExogenousBundle, Sampler
from finance.augur.model.schemas import FrozenModel
from finance.augur.model.series import IssuerId, LevelSeriesKey, PrivateEquityEventKindCode


class PercentileBound(FrozenModel):
    percentile: float = Field(ge=0.0, le=100.0)
    lower: float | None = None
    upper: float | None = None

    @property
    def label(self) -> str:
        return f"p{self.percentile:g}"


class PercentileRangeBound(FrozenModel):
    lower_percentile: float = Field(ge=0.0, le=100.0)
    upper_percentile: float = Field(ge=0.0, le=100.0)
    lower: float
    upper: float

    @model_validator(mode="after")
    def _validate_ordering(self) -> Self:
        if self.lower_percentile > self.upper_percentile:
            raise ValueError("lower_percentile must be <= upper_percentile")
        if self.lower > self.upper:
            raise ValueError("lower must be <= upper")
        return self

    @property
    def label(self) -> str:
        return f"p{self.lower_percentile:g}..p{self.upper_percentile:g}"


class MonthlyPercentileBound(PercentileBound):
    month: int = Field(ge=0)


class MonthlyPercentileRangeBound(PercentileRangeBound):
    month: int = Field(ge=0)


class LevelThresholdProbabilityBound(FrozenModel):
    """Acceptance band on the fraction of rollouts whose level at `month` satisfies a threshold.

    Threshold semantics:
    - `absolute`: compare against `threshold` directly (same units as the series).
    - `ratio_of_initial`: compare against `threshold * level_at_month_0`.

    `comparison` is the predicate that defines the success event whose probability is bounded.
    """

    month: int = Field(ge=0)
    comparison: Literal["lt", "le", "gt", "ge"]
    threshold_kind: Literal["absolute", "ratio_of_initial"]
    threshold: float
    probability_lower: float = Field(ge=0.0, le=1.0)
    probability_upper: float = Field(ge=0.0, le=1.0)

    @model_validator(mode="after")
    def _validate_probability_ordering(self) -> LevelThresholdProbabilityBound:
        if self.probability_lower > self.probability_upper:
            raise ValueError("probability_lower must be <= probability_upper")
        return self


class _SeriesCheck(FrozenModel):
    initial_value: float | None = None
    initial_atol: float = Field(default=1e-6, ge=0.0)
    initial_rtol: float = Field(default=1e-9, ge=0.0)
    require_positive: bool = True
    ratio_percentile_bounds: tuple[MonthlyPercentileBound, ...] = ()
    ratio_percentile_ranges: tuple[MonthlyPercentileRangeBound, ...] = ()
    threshold_probability_bounds: tuple[LevelThresholdProbabilityBound, ...] = ()


class LevelSeriesSanityCheck(_SeriesCheck):
    key: LevelSeriesKey
    value_percentile_bounds: tuple[MonthlyPercentileBound, ...] = ()
    value_percentile_ranges: tuple[MonthlyPercentileRangeBound, ...] = ()


class PrivateEquityMarkSanityCheck(_SeriesCheck):
    issuer_id: IssuerId


class EventSeriesSanityCheck(FrozenModel):
    """Sanity check on the `sale_opportunity_active` channel of one PE issuer."""

    issuer_id: IssuerId
    active_count_percentile_bounds: tuple[PercentileBound, ...] = ()
    active_count_percentile_ranges: tuple[PercentileRangeBound, ...] = ()


class EventKindObservedCheck(FrozenModel):
    """Acceptance band on the fraction of rollouts whose `event_kind_code` channel
    contains at least one (or exactly zero) occurrence of any code in `event_kind_codes`
    within the inclusive month window `[0, by_month]`.

    Multiple codes are treated as a union (OR), so the same check can express
    "at least one TENDER or PUBLIC_MARKET_OPEN by month 24" by listing both codes.
    """

    issuer_id: IssuerId
    event_kind_codes: tuple[int, ...] = Field(min_length=1)
    by_month: int = Field(ge=0)
    count_op: Literal["at_least_one", "exactly_zero"]
    probability_lower: float = Field(ge=0.0, le=1.0)
    probability_upper: float = Field(ge=0.0, le=1.0)

    @model_validator(mode="after")
    def _validate(self) -> EventKindObservedCheck:
        if self.probability_lower > self.probability_upper:
            raise ValueError("probability_lower must be <= probability_upper")
        allowed = {int(code) for code in PrivateEquityEventKindCode}
        unexpected = sorted(set(self.event_kind_codes) - allowed)
        if unexpected:
            raise ValueError(f"event_kind_codes {unexpected} are not PrivateEquityEventKindCode values")
        return self


class PrivateEquityProtocolSanityCheck(FrozenModel):
    issuer_id: IssuerId
    allowed_regime_codes: tuple[int, ...] = ()
    allowed_event_kind_codes: tuple[int, ...] = ()


class SampleSanitySpec(FrozenModel):
    """Each check requests a series or issuer from the deployment's model.
    Calibration uses the live request's dimensions and seed when sampling.
    """

    horizon_months: int = Field(ge=0)
    rollout_seed_start: int = Field(default=1301, ge=0)
    rollout_count: int = Field(gt=0)
    level_checks: tuple[LevelSeriesSanityCheck, ...] = ()
    event_checks: tuple[EventSeriesSanityCheck, ...] = ()
    event_kind_observed_checks: tuple[EventKindObservedCheck, ...] = ()
    private_equity_protocol_checks: tuple[PrivateEquityProtocolSanityCheck, ...] = ()
    private_equity_mark_checks: tuple[PrivateEquityMarkSanityCheck, ...] = ()

    @property
    def attempted_level_keys(self) -> frozenset[LevelSeriesKey]:
        """Level keys this spec bounds, derived from `level_checks[*].key`."""

        return frozenset(check.key for check in self.level_checks)

    @property
    def attempted_private_equity_issuers(self) -> frozenset[IssuerId]:
        """PE issuers this spec bounds, derived from every check carrying an `issuer_id`."""
        # Accumulate per check-type so mypy sees each concrete `issuer_id`; a single combined
        # comprehension widens the loop variable to the common `FrozenModel` base, which has none.
        issuers: set[IssuerId] = set()
        issuers.update(check.issuer_id for check in self.event_checks)
        issuers.update(check.issuer_id for check in self.event_kind_observed_checks)
        issuers.update(check.issuer_id for check in self.private_equity_protocol_checks)
        issuers.update(check.issuer_id for check in self.private_equity_mark_checks)
        return frozenset(issuers)


class SanityStatus(StrEnum):
    PASS = "pass"
    FAIL = "fail"
    SKIPPED = "skipped"
    UNMODELED = "unmodeled"


class CalibrationSanityBand(FrozenModel):
    """One calibration check. A skipped band exceeds the sampled horizon.
    An unmodeled series has one summary row in place of its bands.
    """

    label: str
    series_id: str
    kind: str
    month: int | None = None
    expected_lower: float | None = None
    expected_upper: float | None = None
    observed: tuple[float, ...] = Field(default_factory=tuple)
    observed_labels: tuple[str, ...] = Field(default_factory=tuple)
    status: SanityStatus
    detail: str


def partition_spec_coverage(
    spec: SampleSanitySpec, model: Sampler
) -> tuple[frozenset[LevelSeriesKey], frozenset[IssuerId], frozenset[LevelSeriesKey], frozenset[IssuerId]]:
    """Partition a spec's attempted keys into (modeled_level, modeled_pe, unmodeled_level, unmodeled_pe).

    `modeled_*` is the subset the provider advertises it can emit and goes into the sampling
    request; `unmodeled_*` becomes `status="unmodeled"` rows in the result. The caller (the
    server's calibration run) decides which to request — this split is pure."""

    attempted_level = spec.attempted_level_keys
    attempted_pe = spec.attempted_private_equity_issuers
    emittable_level = model.emittable_level_keys()
    emittable_pe = model.emittable_private_equity_issuers()
    modeled_level = attempted_level & emittable_level
    modeled_pe = attempted_pe & emittable_pe
    unmodeled_level = attempted_level - emittable_level
    unmodeled_pe = attempted_pe - emittable_pe
    return modeled_level, modeled_pe, unmodeled_level, unmodeled_pe


def evaluate_sample_checks(
    spec: SampleSanitySpec,
    sampled: SampledExogenousBundle,
    *,
    rollout_count: int,
    horizon_months: int,
    unmodeled_level_keys: Collection[LevelSeriesKey] = (),
    unmodeled_pe_issuers: Collection[IssuerId] = (),
) -> list[CalibrationSanityBand]:
    """Use the actual sampled dimensions, which may differ from the spec.
    Skip bands beyond the horizon and summarize each unmodeled check in one row.
    """

    results: list[CalibrationSanityBand] = []
    for level_check in spec.level_checks:
        if level_check.key in unmodeled_level_keys:
            series_id = level_check.key.wire_id
            results.append(_unmodeled_row(series_id, source=f"level series {series_id!r}"))
            continue
        results.extend(
            _evaluate_series(level_check, sampled, rollout_count=rollout_count, horizon_months=horizon_months)
        )
    for event_kind_check in spec.event_kind_observed_checks:
        if event_kind_check.issuer_id in unmodeled_pe_issuers:
            results.append(_unmodeled_pe_row(event_kind_check.issuer_id, kind_label="event_kind"))
            continue
        results.append(
            _evaluate_event_kind_check(
                event_kind_check, sampled, rollout_count=rollout_count, horizon_months=horizon_months
            )
        )
    for mark_check in spec.private_equity_mark_checks:
        if mark_check.issuer_id in unmodeled_pe_issuers:
            results.append(_unmodeled_pe_row(mark_check.issuer_id, kind_label="mark"))
            continue
        results.extend(
            _evaluate_series(mark_check, sampled, rollout_count=rollout_count, horizon_months=horizon_months)
        )
    for event_check in spec.event_checks:
        if event_check.issuer_id in unmodeled_pe_issuers:
            results.append(_unmodeled_pe_row(event_check.issuer_id, kind_label="event"))
            continue
        results.extend(
            _evaluate_event_check(event_check, sampled, rollout_count=rollout_count, horizon_months=horizon_months)
        )
    for protocol_check in spec.private_equity_protocol_checks:
        if protocol_check.issuer_id in unmodeled_pe_issuers:
            results.append(_unmodeled_pe_row(protocol_check.issuer_id, kind_label="protocol"))
            continue
        results.extend(
            _evaluate_protocol_check(
                protocol_check, sampled, rollout_count=rollout_count, horizon_months=horizon_months
            )
        )
    return results


def _unmodeled_pe_row(issuer_id: IssuerId, *, kind_label: str) -> CalibrationSanityBand:
    source = f"PE issuer {issuer_id!r}"
    return _unmodeled_row(f"{source} {kind_label}", source=source)


def _unmodeled_row(series_id: str, *, source: str) -> CalibrationSanityBand:
    return CalibrationSanityBand(
        label=f"{series_id} (not modeled)",
        series_id=series_id,
        kind="unmodeled",
        status=SanityStatus.UNMODELED,
        detail=f"{source} is not produced by the deployment's preset",
    )


def _evaluate_series(
    check: LevelSeriesSanityCheck | PrivateEquityMarkSanityCheck,
    sampled: SampledExogenousBundle,
    *,
    rollout_count: int,
    horizon_months: int,
) -> list[CalibrationSanityBand]:
    if isinstance(check, LevelSeriesSanityCheck):
        series_id = check.key.wire_id
        levels = sampled.level_matrix(check.key, rollout_count=rollout_count, horizon_months=horizon_months)
    else:
        series_id = f"PE issuer {check.issuer_id!r} mark"
        levels = sampled.private_equity.issuer_float_matrix(
            check.issuer_id, "mark_usd_per_unit", rollout_count=rollout_count, horizon_months=horizon_months
        )
    _assert_finite(levels, series_id=series_id)
    if check.require_positive:
        _assert_positive(levels, series_id=series_id)

    results: list[CalibrationSanityBand] = []
    if check.initial_value is not None:
        results.append(
            _check_anchor(
                levels,
                series_id=series_id,
                initial_value=check.initial_value,
                atol=check.initial_atol,
                rtol=check.initial_rtol,
                rollout_count=rollout_count,
            )
        )
    if isinstance(check, LevelSeriesSanityCheck):
        value_bands: tuple[MonthlyPercentileBound | MonthlyPercentileRangeBound, ...] = (
            *check.value_percentile_bounds,
            *check.value_percentile_ranges,
        )
        results.extend(
            _monthly_percentile(levels, bound, series_id=series_id, ratio=False, horizon_months=horizon_months)
            for bound in value_bands
        )
    ratio_bands: tuple[MonthlyPercentileBound | MonthlyPercentileRangeBound, ...] = (
        *check.ratio_percentile_bounds,
        *check.ratio_percentile_ranges,
    )
    results.extend(
        _monthly_percentile(levels, bound, series_id=series_id, ratio=True, horizon_months=horizon_months)
        for bound in ratio_bands
    )
    results.extend(
        _check_threshold_probability_bound(
            levels, bound, series_id=series_id, rollout_count=rollout_count, horizon_months=horizon_months
        )
        for bound in check.threshold_probability_bounds
    )
    return results


def _monthly_percentile(
    levels: np.ndarray,
    bound: MonthlyPercentileBound | MonthlyPercentileRangeBound,
    *,
    series_id: str,
    ratio: bool,
    horizon_months: int,
) -> CalibrationSanityBand:
    month = bound.month
    label = f"{series_id} ratio m{month}/m0" if ratio else f"{series_id} value m{month}"
    if month > horizon_months:
        return _skipped(
            series_id=series_id,
            label=f"{label} {bound.label}",
            kind="percentile_bound" if isinstance(bound, MonthlyPercentileBound) else "percentile_range",
            month=month,
            horizon_months=horizon_months,
            lower=bound.lower,
            upper=bound.upper,
        )
    values = levels[:, month]
    if ratio:
        values = values / levels[:, 0]
    return _check_percentile(values, bound, series_id=series_id, label=label, month=month)


def _evaluate_event_check(
    event_check: EventSeriesSanityCheck, sampled: SampledExogenousBundle, *, rollout_count: int, horizon_months: int
) -> list[CalibrationSanityBand]:
    series_id = f"PE issuer {event_check.issuer_id!r} sale_opportunity_active"
    events = sampled.private_equity.issuer_bool_matrix(
        event_check.issuer_id, "sale_opportunity_active", rollout_count=rollout_count, horizon_months=horizon_months
    )
    active_counts = events.astype(np.int64).sum(axis=1)
    count_bands: tuple[PercentileBound | PercentileRangeBound, ...] = (
        *event_check.active_count_percentile_bounds,
        *event_check.active_count_percentile_ranges,
    )
    return [
        _check_percentile(
            active_counts, bound, series_id=series_id, label=f"{event_check.issuer_id} active-count", month=None
        )
        for bound in count_bands
    ]


def _evaluate_protocol_check(
    protocol_check: PrivateEquityProtocolSanityCheck,
    sampled: SampledExogenousBundle,
    *,
    rollout_count: int,
    horizon_months: int,
) -> list[CalibrationSanityBand]:
    results: list[CalibrationSanityBand] = []
    if protocol_check.allowed_regime_codes:
        regime_codes = sampled.private_equity.issuer_int_matrix(
            protocol_check.issuer_id, "regime_code", rollout_count=rollout_count, horizon_months=horizon_months
        )
        results.append(
            _check_codes_allowed(
                regime_codes,
                allowed=frozenset(protocol_check.allowed_regime_codes),
                series_id=f"private-equity issuer {protocol_check.issuer_id!r} regime_code",
            )
        )
    if protocol_check.allowed_event_kind_codes:
        event_kind_codes = sampled.private_equity.issuer_int_matrix(
            protocol_check.issuer_id, "event_kind_code", rollout_count=rollout_count, horizon_months=horizon_months
        )
        results.append(
            _check_codes_allowed(
                event_kind_codes,
                allowed=frozenset(protocol_check.allowed_event_kind_codes),
                series_id=f"private-equity issuer {protocol_check.issuer_id!r} event_kind_code",
            )
        )
    return results


def _assert_finite(values: np.ndarray, *, series_id: str) -> None:
    """Hard invariant: every sampled value must be finite. A NaN/inf is a model bug, not a
    reasonableness question, so raise rather than emit a soft band."""
    if not bool(np.all(np.isfinite(values))):
        raise AssertionError(f"{series_id} produced non-finite value(s) — this is a model bug, not a band miss")


def _assert_positive(values: np.ndarray, *, series_id: str) -> None:
    """Hard invariant: every sampled level/mark must be strictly positive (these are USD prices /
    index levels). A non-positive value is a model bug, so raise rather than emit a soft band."""
    if bool(np.any(values <= 0.0)):
        raise AssertionError(f"{series_id} produced non-positive value(s) — this is a model bug, not a band miss")


def _check_anchor(
    values: np.ndarray, *, series_id: str, initial_value: float, atol: float, rtol: float, rollout_count: int
) -> CalibrationSanityBand:
    expected = np.full(rollout_count, float(initial_value), dtype=np.float64)
    close = bool(np.allclose(values[:, 0], expected, atol=atol, rtol=rtol))
    detail = (
        ""
        if close
        else f"{series_id} month-0 anchor mismatch: expected {float(initial_value):g} (atol={atol:g}, rtol={rtol:g})"
    )
    return CalibrationSanityBand(
        label=f"{series_id} m0 anchor",
        series_id=series_id,
        kind="anchor",
        month=0,
        expected_lower=float(initial_value),
        expected_upper=float(initial_value),
        observed=(float(values[:, 0].min()), float(values[:, 0].max())),
        observed_labels=("m0 min", "m0 max"),
        status=SanityStatus.PASS if close else SanityStatus.FAIL,
        detail=detail,
    )


def _check_codes_allowed(values: np.ndarray, *, allowed: frozenset[int], series_id: str) -> CalibrationSanityBand:
    observed = frozenset(int(value) for value in np.unique(values))
    unexpected = sorted(observed - allowed)
    return CalibrationSanityBand(
        label=f"{series_id} codes",
        series_id=series_id,
        kind="codes_allowed",
        status=SanityStatus.PASS if not unexpected else SanityStatus.FAIL,
        detail=""
        if not unexpected
        else f"{series_id} produced unexpected code(s): {unexpected}; allowed {sorted(allowed)}",
    )


def _check_percentile(
    values: np.ndarray, bound: PercentileBound | PercentileRangeBound, *, series_id: str, label: str, month: int | None
) -> CalibrationSanityBand:
    label = f"{label} {bound.label}"
    if isinstance(bound, PercentileBound):
        return _bound_result(
            float(np.percentile(values, bound.percentile)),
            lower=bound.lower,
            upper=bound.upper,
            kind="count_range" if month is None else "percentile_bound",
            series_id=series_id,
            month=month,
            label=label,
            observed_label=bound.label,
        )
    low = float(np.percentile(values, bound.lower_percentile))
    high = float(np.percentile(values, bound.upper_percentile))
    out_of_range = low < bound.lower or high > bound.upper
    return CalibrationSanityBand(
        label=label,
        series_id=series_id,
        kind="count_range" if month is None else "percentile_range",
        month=month,
        expected_lower=bound.lower,
        expected_upper=bound.upper,
        observed=(low, high),
        observed_labels=(f"p{bound.lower_percentile:g}", f"p{bound.upper_percentile:g}"),
        status=SanityStatus.FAIL if out_of_range else SanityStatus.PASS,
        detail=f"[{low:g}, {high:g}] is outside expected range [{bound.lower:g}, {bound.upper:g}]"
        if out_of_range
        else "",
    )


_LEVEL_COMPARATORS = {"lt": np.less, "le": np.less_equal, "gt": np.greater, "ge": np.greater_equal}


def _check_threshold_probability_bound(
    levels: np.ndarray,
    bound: LevelThresholdProbabilityBound,
    *,
    series_id: str,
    rollout_count: int,
    horizon_months: int,
) -> CalibrationSanityBand:
    label = (
        f"{series_id} P(level {bound.comparison} {bound.threshold:g}"
        f"{' * initial' if bound.threshold_kind == 'ratio_of_initial' else ''} at m{bound.month})"
    )
    if bound.month > horizon_months:
        return _skipped(
            series_id=series_id,
            label=label,
            kind="threshold_probability",
            month=bound.month,
            horizon_months=horizon_months,
            lower=bound.probability_lower,
            upper=bound.probability_upper,
        )
    if bound.threshold_kind == "absolute":
        threshold = np.full(rollout_count, bound.threshold, dtype=np.float64)
    else:
        threshold = bound.threshold * levels[:, 0]
    comparator = _LEVEL_COMPARATORS[bound.comparison]
    successes = comparator(levels[:, bound.month], threshold)
    probability = float(successes.mean())
    return _bound_result(
        probability,
        lower=bound.probability_lower,
        upper=bound.probability_upper,
        kind="threshold_probability",
        series_id=series_id,
        month=bound.month,
        label=label,
        observed_label="probability",
    )


def _evaluate_event_kind_check(
    bound: EventKindObservedCheck, sampled: SampledExogenousBundle, *, rollout_count: int, horizon_months: int
) -> CalibrationSanityBand:
    event_kind_codes = sampled.private_equity.issuer_int_matrix(
        bound.issuer_id, "event_kind_code", rollout_count=rollout_count, horizon_months=horizon_months
    )
    kind_names = ",".join(PrivateEquityEventKindCode(code).name for code in bound.event_kind_codes)
    series_id = f"private-equity issuer {bound.issuer_id!r} event_kind_code"
    event_phrase = f"no {kind_names}" if bound.count_op == "exactly_zero" else kind_names
    label = f"private-equity issuer {bound.issuer_id!r} P({event_phrase} by m{bound.by_month})"
    if bound.by_month > horizon_months:
        return _skipped(
            series_id=series_id,
            label=label,
            kind="event_kind_probability",
            month=bound.by_month,
            horizon_months=horizon_months,
            lower=bound.probability_lower,
            upper=bound.probability_upper,
        )
    window = event_kind_codes[:, : bound.by_month + 1]
    occurrence_mask = np.isin(window, np.asarray(bound.event_kind_codes, dtype=window.dtype))
    occurs_per_rollout = occurrence_mask.any(axis=1)
    successes = occurs_per_rollout if bound.count_op == "at_least_one" else ~occurs_per_rollout
    probability = float(successes.mean())
    return _bound_result(
        probability,
        lower=bound.probability_lower,
        upper=bound.probability_upper,
        kind="event_kind_probability",
        series_id=series_id,
        month=bound.by_month,
        label=label,
        observed_label="probability",
    )


def _bound_result(
    value: float,
    *,
    lower: float | None,
    upper: float | None,
    kind: str,
    series_id: str,
    month: int | None,
    label: str,
    observed_label: str,
) -> CalibrationSanityBand:
    if lower is not None and value < lower:
        detail = f"{value:g} is below lower bound {lower:g}"
    elif upper is not None and value > upper:
        detail = f"{value:g} is above upper bound {upper:g}"
    else:
        detail = ""
    return CalibrationSanityBand(
        label=label,
        series_id=series_id,
        kind=kind,
        month=month,
        expected_lower=lower,
        expected_upper=upper,
        observed=(value,),
        observed_labels=(observed_label,),
        status=SanityStatus.PASS if not detail else SanityStatus.FAIL,
        detail=detail,
    )


def _skipped(
    *, series_id: str, label: str, kind: str, month: int, horizon_months: int, lower: float | None, upper: float | None
) -> CalibrationSanityBand:
    return CalibrationSanityBand(
        label=label,
        series_id=series_id,
        kind=kind,
        month=month,
        expected_lower=lower,
        expected_upper=upper,
        status=SanityStatus.SKIPPED,
        detail=f"month {month} > sampled horizon {horizon_months}",
    )
