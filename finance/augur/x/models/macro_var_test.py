"""Tests for the joint macro VAR(1) fit.

Recovery from a SYNTHETIC path with known parameters, which is the only way to test an
estimator: a test against real FRED data could only assert that today's numbers equal today's
numbers, and would break on every evidence refresh while catching nothing.
"""

from __future__ import annotations

import math
from datetime import date

import numpy as np
import pytest
import pytest_bazel

from finance.augur.synthetic_months import month_sequence
from finance.augur.x.models.macro_var import (
    MacroVarFit,
    fit_macro_var,
    fit_macro_var_path,
    is_next_month,
    macro_state_path,
)
from finance.augur.x.models.structural_macro import PERCENT_TO_DECIMAL
from finance.evidence.loading import MonthlyLevel

TRUE_MACRO_INTERCEPT = (0.00012, 0.00006, 0.00006)
TRUE_MACRO_TRANSITION = ((0.97, 0.02, 0.02), (0.0, 0.9, 0.0), (0.0, 0.0, 0.98))
TRUE_MACRO_SHOCK_CHOLESKY = ((0.003, 0.0, 0.0), (0.001, 0.002, 0.0), (0.0005, 0.0003, 0.0015))


def _macro_var_path(
    n_months: int,
    *,
    intercept: tuple[float, float, float] = TRUE_MACRO_INTERCEPT,
    transition: tuple[tuple[float, float, float], ...] = TRUE_MACRO_TRANSITION,
    shock_cholesky: tuple[tuple[float, float, float], ...] = TRUE_MACRO_SHOCK_CHOLESKY,
    seed: int = 0,
    start_year: int = 1900,
) -> tuple[list[MonthlyLevel], list[MonthlyLevel], list[MonthlyLevel]]:
    """Simulate a synthetic `(short_rate, term_spread, inflation_rate)` VAR(1) path and invert
    it into the `(short_rate_percent, long_rate_percent, cpi_level)` inputs `fit_macro_var`
    actually takes: short/long rate as FRED-style percent, and a CPI level series whose
    12-month log difference reproduces the simulated inflation_rate exactly — `fit_macro_var`
    reads inflation as trailing-year log CPI growth, not a rate observed directly."""

    rng = np.random.default_rng(seed)
    all_months = month_sequence(n_months, start_year=start_year)
    transition_matrix = np.array(transition)
    chol = np.array(shock_cholesky)

    state = np.empty((n_months, 3))
    previous = np.zeros(3)
    for t in range(n_months):
        previous = np.array(intercept) + transition_matrix @ previous + chol @ rng.standard_normal(3)
        state[t] = previous
    short_rate, spread, inflation_rate = state[:, 0], state[:, 1], state[:, 2]
    long_rate = short_rate + spread

    # cpi[t] = cpi[t-12] * exp(inflation_rate[t]); the first year never appears in a "usable"
    # state (fit_macro_var trims the first inflation_lookback_months), so its seed is arbitrary.
    cpi = np.empty(n_months)
    cpi[:12] = 100.0
    for t in range(12, n_months):
        cpi[t] = cpi[t - 12] * math.exp(inflation_rate[t])

    short_rate_percent = [
        MonthlyLevel(month=m, value=v / PERCENT_TO_DECIMAL) for m, v in zip(all_months, short_rate, strict=True)
    ]
    long_rate_percent = [
        MonthlyLevel(month=m, value=v / PERCENT_TO_DECIMAL) for m, v in zip(all_months, long_rate, strict=True)
    ]
    cpi_level = [MonthlyLevel(month=m, value=v) for m, v in zip(all_months, cpi, strict=True)]
    return short_rate_percent, long_rate_percent, cpi_level


def test_macro_var_recovers_the_parameters_it_was_generated_from() -> None:
    """The joint estimator works, on a synthetic path with known intercept/transition/
    shock_cholesky — the only way to test it, per the module docstring. A long sample (1000
    years of synthetic months) puts OLS well past the finite-sample bias of a near-unit-root rate
    fit (`structural_macro.md`, "The rate means are barely identified"); `transition`'s true
    off-diagonal zeros are why these use `abs`, not `rel`.
    """

    n_months = 12_000
    short_rate_percent, long_rate_percent, cpi_level = _macro_var_path(n_months)
    fit = fit_macro_var(short_rate_percent=short_rate_percent, long_rate_percent=long_rate_percent, cpi_level=cpi_level)

    assert fit.intercept == pytest.approx(TRUE_MACRO_INTERCEPT, abs=1e-4)
    assert np.array(fit.transition) == pytest.approx(np.array(TRUE_MACRO_TRANSITION), abs=0.03)
    assert np.array(fit.shock_cholesky) == pytest.approx(np.array(TRUE_MACRO_SHOCK_CHOLESKY), abs=1e-4)

    all_months = month_sequence(n_months)
    assert fit.first_month == all_months[12]
    assert fit.latest_month == all_months[-1]
    assert fit.sample_months == n_months - 12


# `macro_state_path`'s own default; named here so the assertions below read as "a lookback"
# rather than as the number 12 appearing twice for unrelated reasons.
INFLATION_LOOKBACK_MONTHS = 12


def test_forecast_is_the_distribution_the_process_actually_produces() -> None:
    """The closed-form h-step predictive against a Monte-Carlo unroll of the same VAR.

    This is what makes the held-out window comparison trustworthy: it scores 10-year-ahead
    forecasts analytically, so a transposed transition or a covariance that accumulated the
    wrong number of steps would silently favour one arm instead of failing.
    """

    fit = MacroVarFit(
        intercept=TRUE_MACRO_INTERCEPT,
        transition=TRUE_MACRO_TRANSITION,
        shock_cholesky=TRUE_MACRO_SHOCK_CHOLESKY,
        latest_state=(0.05, 0.01, 0.03),
        first_month=date(1900, 1, 1),
        latest_month=date(1950, 1, 1),
        sample_months=600,
    )
    horizon = 24
    mean, covariance = fit.forecast(fit.latest_state, horizon=horizon)

    rng = np.random.default_rng(0)
    transition, cholesky = np.array(TRUE_MACRO_TRANSITION), np.array(TRUE_MACRO_SHOCK_CHOLESKY)
    draws = np.tile(np.array(fit.latest_state), (200_000, 1))
    for _ in range(horizon):
        draws = (
            np.array(TRUE_MACRO_INTERCEPT)
            + draws @ transition.T
            + rng.standard_normal((len(draws), len(cholesky))) @ cholesky.T
        )

    assert draws.mean(axis=0) == pytest.approx(mean, abs=2e-4)
    sampled_covariance = np.cov(draws, rowvar=False)
    assert np.diag(sampled_covariance) == pytest.approx(np.diag(covariance), rel=0.03)
    assert sampled_covariance == pytest.approx(covariance, abs=0.03 * float(np.max(np.diag(covariance))))


def test_slicing_a_state_path_keeps_the_year_re_deriving_would_drop() -> None:
    """`between` slices STATES, so a window begins where it was asked to.

    Truncating the SERIES to the same start instead spends the first lookback year rebuilding
    trailing-year inflation, so the window silently begins a year late. That matters wherever
    two windows are compared: the shorter arm would lose a year the longer one keeps, and the
    difference would be read as evidence about the window.
    """

    short_rate_percent, long_rate_percent, cpi_level = _macro_var_path(600)
    path = macro_state_path(
        short_rate_percent=short_rate_percent, long_rate_percent=long_rate_percent, cpi_level=cpi_level
    )

    start = path.months[120]
    sliced = path.between(start, path.months[-1])
    assert sliced.months[0] == start

    def since_start(series: list[MonthlyLevel]) -> list[MonthlyLevel]:
        return [level for level in series if level.month >= start]

    rebuilt = macro_state_path(
        short_rate_percent=since_start(short_rate_percent),
        long_rate_percent=since_start(long_rate_percent),
        cpi_level=since_start(cpi_level),
    )
    assert rebuilt.months[0] == sliced.months[INFLATION_LOOKBACK_MONTHS]
    # Where they do overlap the states agree: the transform is the same, only the reachable
    # span differs. That is what makes slicing a pure gain rather than a different estimate.
    assert sliced.states[INFLATION_LOOKBACK_MONTHS:] == pytest.approx(rebuilt.states)


def test_gapped_cpi_uses_exact_year_lag_and_skips_nonmonthly_var_transitions() -> None:
    """A missing October CPI print must not shift later trailing-year lags or create a
    September-to-November one-step transition. The estimator still uses all consecutive pairs
    on either side of the gap.
    """

    short, long_rate, cpi = _macro_var_path(12 * 31, start_year=2000)
    cpi_by_month = {level.month: level.value for level in cpi}
    missing_month = date(2025, 10, 1)
    cpi = [level for level in cpi if level.month != missing_month]

    path = macro_state_path(short_rate_percent=short, long_rate_percent=long_rate, cpi_level=cpi)
    november_2025 = date(2025, 11, 1)
    november_index = path.months.index(november_2025)
    assert path.states[november_index, 2] == pytest.approx(
        math.log(cpi_by_month[november_2025] / cpi_by_month[date(2024, 11, 1)])
    )
    assert date(2025, 10, 1) not in path.months
    assert date(2026, 10, 1) not in path.months  # its exact year-ago CPI observation is unavailable

    previous, current = path.transition_pairs()
    expected_pairs = [
        (index - 1, index)
        for index in range(1, len(path.months))
        if is_next_month(path.months[index - 1], path.months[index])
    ]
    assert len(previous) == len(expected_pairs)
    transition_dates = {(path.months[first], path.months[later]) for first, later in expected_pairs}
    assert (date(2025, 9, 1), date(2025, 11, 1)) not in transition_dates
    assert (date(2025, 8, 1), date(2025, 9, 1)) in transition_dates
    assert (date(2025, 11, 1), date(2025, 12, 1)) in transition_dates

    design = np.column_stack([np.ones(len(previous)), previous])
    coefficients, *_ = np.linalg.lstsq(design, current, rcond=None)
    residuals = current - design @ coefficients
    expected_covariance = residuals.T @ residuals / (len(residuals) - design.shape[1])
    fit = fit_macro_var_path(path)
    np.testing.assert_allclose(fit.intercept, coefficients[0])
    np.testing.assert_allclose(fit.transition, coefficients[1:].T)
    np.testing.assert_allclose(np.asarray(fit.shock_cholesky) @ np.asarray(fit.shock_cholesky).T, expected_covariance)


if __name__ == "__main__":
    pytest_bazel.main()
