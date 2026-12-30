"""Shared fixtures for the Bayesian private-equity fit tests."""

from __future__ import annotations

import datetime as dt

from finance.augur.model.series import IssuerId
from finance.augur.x.models.private_equity_fit import PriceObservation


def price_observation(observed_at: dt.date, price_usd_per_share: float, sigma: float = 0.08) -> PriceObservation:
    return PriceObservation(
        type="price_observation",
        issuer_id=IssuerId("synthetic"),
        observed_at=observed_at,
        kind="tender_price",
        price_usd_per_share=price_usd_per_share,
        uncertainty_log_sigma=sigma,
        source_id="test",
    )
