from __future__ import annotations

from collections.abc import Collection
from dataclasses import dataclass

import numpy as np
import polars as pl

from finance.augur.model.conditioning import ExogenousObservedPoint, ObservationTreatment, ObservationUnits
from finance.augur.model.series import (
    SP500_KEY,
    HomeValueKey,
    InflationKey,
    LevelSeriesKey,
    LocationId,
    RentKey,
    SecurityKey,
    SecuritySymbol,
)
from finance.evidence import loading, sources
from finance.evidence.loading import MonthlyLevel

# The crypto symbols this fit models. Which securities get fitted is the fit's own choice;
# the series type does not distinguish them from any other symbol.
BTC_KEY = SecurityKey(symbol=SecuritySymbol("btc"))
ETH_KEY = SecurityKey(symbol=SecuritySymbol("eth"))

# ZHVI and ZORI use the same Zillow city rows. Mare Island follows Vallejo's rent path.
ZILLOW_REGIONS: dict[LocationId, tuple[str, str]] = {
    LocationId("san_francisco_ca"): ("San Francisco", "CA"),
    LocationId("vallejo_ca"): ("Vallejo", "CA"),
}

MINIMUM_ALIGNED_MONTHS = 36


@dataclass(frozen=True)
class ExogenousEvidence:
    """Observed monthly evidence, keyed by the typed series it describes.

    `LevelSeriesKey`, not wire-id strings: this layer BUILDS the typed keys
    (`HomeValueKey(location_id=…)`) and hands them to `fit/data.py` still typed, never flattened
    to strings and parsed back.
    """

    series_names: tuple[LevelSeriesKey, ...]
    monthly_level_values: np.ndarray
    monthly_level_months: tuple[str, ...]
    monthly_log_returns: np.ndarray
    monthly_return_months: tuple[str, ...]
    current_mortgage30_rate_pct: float
    latest_observations: dict[LevelSeriesKey, ExogenousObservedPoint]


def _one_month_returns_from_aligned_levels(
    months: tuple[str, ...], level_values: np.ndarray
) -> tuple[tuple[str, ...], np.ndarray]:
    """Derive returns only where adjacent observed level rows are adjacent calendar months."""
    if level_values.ndim != 2 or level_values.shape[0] != len(months):
        raise ValueError("aligned level values and their calendar labels have different shapes")
    if not np.all(np.isfinite(level_values)) or not np.all(level_values > 0):
        raise ValueError("aligned level values must contain only finite positive levels")
    month_indices = tuple(int(month[:4]) * 12 + int(month[5:7]) for month in months)
    adjacent = np.diff(np.asarray(month_indices, dtype=np.int64)) == 1
    if not np.any(adjacent):
        raise ValueError("aligned level evidence has no consecutive monthly transitions")
    returns = np.diff(np.log(level_values), axis=0)[adjacent]
    return tuple(month for month, keep in zip(months[1:], adjacent, strict=True) if keep), returns


@dataclass(frozen=True)
class _Level:
    """Keep each monthly frame with the source and units used for its latest observation."""

    monthly: pl.DataFrame
    source: sources.EvidenceSource
    units: ObservationUnits
    region_name: str | None = None
    region_state: str | None = None

    def latest(self) -> ExogenousObservedPoint:
        loading.require_positive_levels(self.monthly.tail(1), series_name=self.source.provenance_label)
        return ExogenousObservedPoint(
            observed_at=self.monthly["month"][-1],
            value=float(self.monthly["value"][-1]),
            units=self.units,
            source_id=f"public:{self.source.provenance_label}",
            treatment=ObservationTreatment.HARD_START,
            region_name=self.region_name,
            region_state=self.region_state,
        )


def _fred_levels(cache: loading.EvidenceFrameCache) -> dict[LevelSeriesKey, _Level]:
    """FRED-only approximation: price index without dividends and one SF housing index for all cities."""

    def index(source: sources.EvidenceSource) -> _Level:
        return _Level(cache.monthly_frame(source), source, ObservationUnits.INDEX_POINTS)

    home = index(sources.FRED_SFXRSA)
    return {
        SP500_KEY: index(sources.FRED_SP500),
        **{HomeValueKey(location_id=loc): home for loc in ZILLOW_REGIONS},
        RentKey(location_id=LocationId("san_francisco_ca")): index(sources.FRED_SF_RENT_CPI),
    }


def _market_levels(cache: loading.EvidenceFrameCache) -> dict[LevelSeriesKey, _Level]:
    # Count distinct trading days before monthly resampling. The common Yahoo parser
    # also rejects a coarse response, even if it clears this truncation check.
    spy = cache.frame(sources.YAHOO_SPY)
    if spy.height < 1000:
        raise ValueError(f"{sources.YAHOO_SPY.provenance_label} has only {spy.height} daily samples (minimum 1000)")

    levels: dict[LevelSeriesKey, _Level] = {
        SP500_KEY: _Level(cache.monthly_frame(sources.YAHOO_SPY), sources.YAHOO_SPY, ObservationUnits.USD_PER_UNIT),
        BTC_KEY: _Level(cache.monthly_frame(sources.YAHOO_BTC), sources.YAHOO_BTC, ObservationUnits.USD_PER_UNIT),
        ETH_KEY: _Level(cache.monthly_frame(sources.YAHOO_ETH), sources.YAHOO_ETH, ObservationUnits.USD_PER_UNIT),
    }
    for source, key, units in (
        (sources.ZILLOW_ZHVI, HomeValueKey, ObservationUnits.USD),
        (sources.ZILLOW_ZORI, RentKey, ObservationUnits.USD_PER_MONTH),
    ):
        table = cache.frame(source)
        for location, (city, state) in ZILLOW_REGIONS.items():
            monthly = loading.zillow_city_series_frame(table, source, region_name=city, state=state)
            levels[key(location_id=location)] = _Level(monthly, source, units, city, state)
    return levels


def load_exogenous_evidence(*, fred_only: bool = False) -> ExogenousEvidence:
    cache = loading.EvidenceFrameCache(loading.evidence_dir_from_env())
    levels = _fred_levels(cache) if fred_only else _market_levels(cache)
    levels[InflationKey()] = _Level(
        cache.monthly_frame(sources.FRED_CPI), sources.FRED_CPI, ObservationUnits.INDEX_POINTS
    )
    # A rate may be nonpositive and is never a log-return input.
    mortgage = cache.frame(sources.FRED_MORTGAGE30)
    aligned = loading.align_monthly_frames(
        {key.wire_id: level.monthly for key, level in levels.items()}, value_column="value"
    )
    if fred_only:
        # Name the failing index even when the bad value predates the latest anchor.
        for key in levels:
            loading.require_positive_levels(aligned.select(pl.col(key.wire_id).alias("value")), series_name=key.wire_id)
    level_months = tuple(aligned["month"].dt.strftime("%Y-%m").to_list())
    level_values = aligned.select([key.wire_id for key in levels]).to_numpy().astype("float64")
    return_months, returns = _one_month_returns_from_aligned_levels(level_months, level_values)
    # The FRED-only sample floor counts levels. Full fits require actual monthly transitions.
    if fred_only:
        if len(level_months) < MINIMUM_ALIGNED_MONTHS:
            raise ValueError(f"only {len(level_months)} aligned months across the FRED-only synthesized series")
    elif len(return_months) < MINIMUM_ALIGNED_MONTHS:
        raise ValueError(f"only {len(return_months)} aligned exogenous months were available")

    return ExogenousEvidence(
        series_names=tuple(levels),
        monthly_level_values=level_values,
        monthly_level_months=level_months,
        monthly_log_returns=returns,
        monthly_return_months=return_months,
        current_mortgage30_rate_pct=float(mortgage["value"][-1]),
        latest_observations={key: level.latest() for key, level in levels.items()},
    )


# Macro level series -> the absolute evidence source anchored against it. Home-value series are absent:
# they are not anchored against today.
_ABSOLUTE_LEVEL_SOURCES: dict[LevelSeriesKey, sources.EvidenceSource] = {
    SP500_KEY: sources.FRED_SP500,
    InflationKey(): sources.FRED_CPI,
    BTC_KEY: sources.YAHOO_BTC,
    ETH_KEY: sources.YAHOO_ETH,
    RentKey(location_id=LocationId("san_francisco_ca")): sources.FRED_SF_RENT_CPI,
}


def load_absolute_monthly_levels(keys: Collection[LevelSeriesKey]) -> dict[LevelSeriesKey, list[MonthlyLevel]]:
    """Absolute monthly level series (last observation per calendar month, oldest first) for
    each requested macro level series, on its real published scale.

    These read the same source files the exogenous evidence fits against, but at their
    absolute level rather than as log-returns, so calibration can anchor a sampled path's
    month 0 to the real spot. Raises `KeyError` for a series with no absolute source
    (e.g. home-value series, which are not anchored against today)."""
    out: dict[LevelSeriesKey, list[MonthlyLevel]] = {}
    for key in keys:
        if key not in _ABSOLUTE_LEVEL_SOURCES:
            raise KeyError(f"no absolute level series for {key.wire_id!r}")
        out[key] = loading.read_monthly_levels(loading.evidence_dir_from_env(), _ABSOLUTE_LEVEL_SOURCES[key])
    return out
