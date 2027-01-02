from __future__ import annotations

import numpy as np
import numpy.typing as npt
import polars as pl


def long_indices(*, rollout_count: int, horizon_months: int) -> tuple[np.ndarray, np.ndarray]:
    return (
        np.repeat(np.arange(rollout_count, dtype=np.int64), horizon_months + 1),
        np.tile(np.arange(horizon_months + 1, dtype=np.int64), rollout_count),
    )


def matrix_from_long_frame(
    frame: pl.DataFrame,
    *,
    value_column: str,
    rollout_count: int,
    horizon_months: int,
    dtype: type[np.generic],
    label: str,
) -> npt.NDArray:
    selected = frame.sort(["rollout_index", "month_index"])
    expected_rows = rollout_count * (horizon_months + 1)
    if selected.height != expected_rows:
        raise ValueError(f"{label} has {selected.height} rows; expected {expected_rows}")

    expected_rollouts, expected_months = long_indices(rollout_count=rollout_count, horizon_months=horizon_months)
    actual_rollouts = selected.get_column("rollout_index").to_numpy()
    actual_months = selected.get_column("month_index").to_numpy()
    if not np.array_equal(actual_rollouts, expected_rollouts) or not np.array_equal(actual_months, expected_months):
        raise ValueError(f"{label} does not cover every rollout/month exactly once")

    return selected.get_column(value_column).to_numpy().astype(dtype).reshape((rollout_count, horizon_months + 1))
