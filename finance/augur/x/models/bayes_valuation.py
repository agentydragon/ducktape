"""Valuation and initial share-count priors shared by the private-equity fits."""

from __future__ import annotations

import math
from dataclasses import dataclass
from typing import NamedTuple

import jax
import jax.numpy as jnp
import numpy as np
import numpyro
import numpyro.distributions as dist


@dataclass(frozen=True)
class ValuationPriors:
    """Assumptions for a maturing private issuer, in monthly log units.

    A single growth episode offers little evidence for how fast drift should fall
    as the company matures. Fix that shape unless the observations span enough
    sizes to estimate it. See finance/augur/docs/calibration.md.

    Annualize drift with exp(12 * mu) - 1 and volatility with sigma * sqrt(12).
    """

    # Weak initial level. One log unit allows a factor of e in either direction.
    # Override the center for an issuer with a known valuation near the start.
    log_v0_usd: float = float(np.log(2.8e10))
    log_v0_sigma: float = 1.0

    # Mature drift anchors long-run projections. The HalfNormal excess allows
    # faster early growth without raising the mature rate.
    mu_mature_mu: float = 0.008
    mu_mature_sigma: float = 0.004
    mu_young_excess_sigma: float = 0.06
    # Above the onset, each increase of one scale in log value divides the
    # excess drift by e. The default scale corresponds to exp(2) growth in value.
    log_value_onset_mu: float = float(np.log(2.0e10))
    log_value_onset_sigma: float = 0.7
    log_value_scale_mu: float = 2.0
    log_value_scale_sigma: float = 0.5

    # Tight LogNormal prior on forward volatility. Extrapolating the scatter of
    # a boom inflated long-horizon marks beyond the sample_sanity bands in the
    # original dilution fit. Recheck those bands before widening this prior.
    sigma_v_mu: float = 0.10
    sigma_v_log_sigma: float = 0.10

    # Prices and valuations jointly identify the initial fully diluted share count.
    log_shares0: float = float(np.log(4.0e8))
    log_shares0_sigma: float = 0.5


class ValuationDraw(NamedTuple):
    """One draw of the initial levels and the monthly valuation process."""

    log_v0: jax.Array
    log_shares0: jax.Array
    mu_mature: jax.Array
    mu_young_excess: jax.Array
    log_value_onset: jax.Array
    log_value_scale: jax.Array
    sigma_v: jax.Array

    def shocks(self, n_months: int) -> jax.Array:
        z = numpyro.sample("z", dist.Normal(jnp.zeros(n_months), 1.0).to_event(1))
        return self.sigma_v * z

    def advance(self, log_v: jax.Array, shock: jax.Array) -> jax.Array:
        """Advance one month from its opening value, before any primary round."""
        over_onset = jnp.maximum(0.0, log_v - self.log_value_onset)
        drift = self.mu_mature + self.mu_young_excess * jnp.exp(-over_onset / self.log_value_scale)
        return log_v + drift + shock


def sample_valuation(priors: ValuationPriors, *, fit_shape: bool) -> ValuationDraw:
    """Draw the shared NumPyro sites. Each fit draws shocks after its issuance parameters."""
    log_v0 = numpyro.sample("log_v0", dist.Normal(priors.log_v0_usd, priors.log_v0_sigma))
    if fit_shape:
        mu_mature = numpyro.sample("mu_mature", dist.Normal(priors.mu_mature_mu, priors.mu_mature_sigma))
        mu_young_excess = numpyro.sample("mu_young_excess", dist.HalfNormal(priors.mu_young_excess_sigma))
        log_value_onset = numpyro.sample(
            "log_value_onset", dist.Normal(priors.log_value_onset_mu, priors.log_value_onset_sigma)
        )
        log_value_scale = numpyro.sample(
            "log_value_scale", dist.LogNormal(jnp.log(priors.log_value_scale_mu), priors.log_value_scale_sigma)
        )
    else:
        # Use the HalfNormal mean for the young excess. Deterministic sites keep the
        # same posterior keys in the fixed and fitted versions.
        mu_mature = numpyro.deterministic("mu_mature", jnp.asarray(priors.mu_mature_mu))
        mu_young_excess = numpyro.deterministic(
            "mu_young_excess", jnp.asarray(priors.mu_young_excess_sigma * math.sqrt(2.0 / math.pi))
        )
        log_value_onset = numpyro.deterministic("log_value_onset", jnp.asarray(priors.log_value_onset_mu))
        log_value_scale = numpyro.deterministic("log_value_scale", jnp.asarray(priors.log_value_scale_mu))
    sigma_v = numpyro.sample("sigma_v", dist.LogNormal(jnp.log(priors.sigma_v_mu), priors.sigma_v_log_sigma))
    log_shares0 = numpyro.sample("log_shares0", dist.Normal(priors.log_shares0, priors.log_shares0_sigma))
    return ValuationDraw(
        log_v0=jnp.asarray(log_v0),
        log_shares0=jnp.asarray(log_shares0),
        mu_mature=jnp.asarray(mu_mature),
        mu_young_excess=jnp.asarray(mu_young_excess),
        log_value_onset=jnp.asarray(log_value_onset),
        log_value_scale=jnp.asarray(log_value_scale),
        sigma_v=jnp.asarray(sigma_v),
    )
