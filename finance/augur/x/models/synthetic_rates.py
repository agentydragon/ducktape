"""Synthetic monthly rate paths for fit tests: a generated Ornstein-Uhlenbeck process with known
parameters, which is the only way to test a rate estimator — real FRED data could only assert
that today's numbers equal today's numbers.
"""

from __future__ import annotations

import numpy as np

from finance.augur.synthetic_months import month_sequence
from finance.evidence.loading import MonthlyLevel

TRUE_REVERSION = 0.02
TRUE_MEAN = 0.035
TRUE_SIGMA = 0.004


def ou_path(
    count: int,
    *,
    reversion: float = TRUE_REVERSION,
    mean: float = TRUE_MEAN,
    sigma: float = TRUE_SIGMA,
    seed: int = 0,
    initial: float | None = None,
) -> list[MonthlyLevel]:
    rng = np.random.default_rng(seed)
    value = mean if initial is None else initial
    values = []
    for shock in rng.standard_normal(count):
        value = value + reversion * (mean - value) + sigma * shock
        values.append(value)
    return [MonthlyLevel(month=month, value=v) for month, v in zip(month_sequence(count), values, strict=True)]
