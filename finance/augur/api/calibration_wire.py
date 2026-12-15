"""Request/response wire types for the model-only calibration endpoints.

These mirror `augur.product.wire`: Pydantic models at the HTTP boundary, snake_case
on the wire (consumed directly by the frontend), exported to the frontend Zod schema via
`augur.api.export_schema`. The run response embeds the calibration library's
`CalibrationResult` (clean/surfaced rows) plus issuer fan charts.
"""

from __future__ import annotations

from pydantic import Field, PositiveInt

from finance.augur.api.schemas import ApiModel
from finance.augur.calibration.calibration import CalibrationResult, MarkFan
from finance.augur.product.wire import MAX_HORIZON_MONTHS
from finance.augur.x.models.sample_sanity import CalibrationSanityBand

# Default percentile bands for the issuer mark fan (5/25/50/75/95).
CALIBRATION_FAN_PERCENTILES: tuple[float, ...] = (5.0, 25.0, 50.0, 75.0, 95.0)


class CalibrationRunRequest(ApiModel):
    preset_id: str | None = Field(
        default=None,
        description=(
            "Exogenous preset id (a key of `models`) whose model includes the catalog's "
            "issuer; defaults to the deployment's `default_model_id`."
        ),
    )
    horizon_months: PositiveInt = Field(default=120, le=MAX_HORIZON_MONTHS)
    rollouts: PositiveInt = Field(default=2000, description="Number of rollout paths (one seed each).")
    seed: int = Field(default=1701, ge=0, description="First rollout seed; seeds run [seed, seed + rollouts).")


class CalibrationRunResponse(ApiModel):
    """`CalibrationResult` (clean/surfaced/categorical rows) plus a per-issuer fan chart for each
    PE issuer the catalog scores.

    `mark_fans` / `valuation_fans` carry one `MarkFan` per emitted referenced issuer (each fan
    names its `issuer`); `valuation_fans` only includes issuers whose opt-in valuation channel is
    on. `sanity_bands` carries the deployment's `sample_sanity` reasonableness bands evaluated
    against this run's rollouts; empty when the deployment configures no `sample_sanity_path`.
    """

    preset_id: str
    result: CalibrationResult
    mark_fans: list[MarkFan] = Field(default_factory=list)
    valuation_fans: list[MarkFan] = Field(default_factory=list)
    sanity_bands: list[CalibrationSanityBand] = Field(default_factory=list)
