"""Load aligned monthly log-returns for the exogenous series.

`load_evidence(...)` returns a typed `(HistoricalSeries, ExogenousEvidence)`
tuple from the public Yahoo-SPY, Zillow, and FRED source data (paths are
constants in `evidence_data`). Source-data errors propagate by default.
Callers that intentionally want lower-fidelity FRED-only synthesised evidence
must opt in with `fred_only=True`.
"""

from __future__ import annotations

from datetime import date

import numpy as np

from finance.augur.fit.evidence_data import ExogenousEvidence, load_exogenous_evidence
from finance.augur.model.conditioning import ExogenousObservedPoint
from finance.augur.model.path_models.scenarios import DatedHistoricalSeries, HistoricalSeries
from finance.augur.model.series import LevelSeriesKey


def load_evidence(*, fred_only: bool = False) -> tuple[HistoricalSeries, ExogenousEvidence]:
    """Load the full `ExogenousEvidence` and a derived `HistoricalSeries`.

    The default path loads the public Yahoo+Zillow+FRED exogenous evidence and
    lets unreadable source data raise. `fred_only=True` is an explicit
    lower-fidelity fixture/degraded mode.
    """
    history, evidence = load_evidence_segments(fred_only=fred_only)
    if len(history.segments) != 1:
        gaps = ", ".join(f"{gap.before_month}→{gap.after_month}" for gap in history.gaps)
        raise ValueError(f"aligned exogenous level history has calendar gaps ({gaps}); use load_evidence_segments")
    segment = history.segments[0]
    if len(segment.months) < 2:
        raise ValueError("aligned exogenous history needs at least two monthly level observations")
    return HistoricalSeries(series_names=history.series_names, levels=segment.levels, months=segment.months), evidence


def load_evidence_segments(*, fred_only: bool = False) -> tuple[DatedHistoricalSeries, ExogenousEvidence]:
    """Load actual aligned level observations without implying continuity across gaps.

    This is the fit boundary for models that explicitly handle separate calendar segments.
    Callers that require one uninterrupted `HistoricalSeries` should keep using `load_evidence`.
    """
    evidence = load_exogenous_evidence(fred_only=fred_only)
    history = DatedHistoricalSeries(
        series_names=evidence.series_names, levels=evidence.monthly_level_values, months=evidence.monthly_level_months
    )
    return history, evidence


def aligned_as_of_observations(evidence: ExogenousEvidence) -> dict[LevelSeriesKey, ExogenousObservedPoint]:
    """Absolute factor anchors from the final common observed level month.

    Per-source latest observations can be newer than the common fitted history and can have
    different months. A fitted VECM must use one shared state date, so its runtime anchors are
    selected from the exact aligned level row that supplies the model terminal state.
    """
    if not evidence.monthly_level_months:
        raise ValueError("aligned exogenous level history is empty")
    as_of = date.fromisoformat(f"{evidence.monthly_level_months[-1]}-01")
    levels = np.asarray(evidence.monthly_level_values, dtype=np.float64)
    if levels.shape != (len(evidence.monthly_level_months), len(evidence.series_names)):
        raise ValueError("aligned exogenous levels do not match their calendar or factor dimensions")
    return {
        factor: evidence.latest_observations[factor].model_copy(
            update={"observed_at": as_of, "value": float(levels[-1, index])}
        )
        for index, factor in enumerate(evidence.series_names)
    }
