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
    """Monthly log units. See finance/augur/docs/calibration.md for the limits of a single-issuer fit."""

    # --- Level at the observation-window origin (IDENTIFIABLE; weak anchor) -------------------
    # Generic ~$28B starting value; `sigma=1.0` is ~1 order of magnitude (e^1 ~ 2.7x) either way,
    # so the valuation observations -- not this prior -- pin the level. Override per issuer (the
    # openai deploy anchors near its current round, ~$850B).
    log_v0_usd: float = float(np.log(2.8e10))
    log_v0_sigma: float = 1.0

    # --- Scale-dependent drift SHAPE (FIXED in default mode) ----------------------------------
    # mu(s) = mu_mature + (mu_young - mu_mature) * exp(-max(0, s - onset) / scale), s = log value.
    # mu_mature: the long-run asymptotic drift once the company is large. 0.008/mo = 10.0%/yr,
    # the S&P 100-year nominal CAGR -- the conservative "mature mega-cap grows with the market"
    # anchor. THIS is the key regularizer: it caps where the boom can extrapolate to. sigma=0.004
    # (~+-5%/yr at 1 sigma, range ~5-15%/yr) when the shape IS fit; ignored when fixed.
    mu_mature_mu: float = 0.008
    mu_mature_sigma: float = 0.004
    # mu_young_excess = mu_young - mu_mature >= 0: how much hotter a SMALL company runs. HalfNormal
    # scale 0.06 has mean ~0.048/mo (~78%/yr excess) and reaches ~0.12/mo (~290%/yr young drift)
    # in the tail -- wide enough to cover observed hypergrowth (~100-150%/yr) when the shape is
    # fit, without dragging the mature asymptote up with it. Fixed-mode value = the prior mean.
    mu_young_excess_sigma: float = 0.06
    # onset: enterprise value at which reversion young->mature begins. ~$20B = "low tens of $B",
    # roughly where hypergrowth startups hit large-cap dynamics. sigma=0.7 (~2x either way,
    # ~$10-40B). A company already far above onset (openai at ~$850B) is fully in the mature
    # regime, so its forward drift is essentially mu_mature regardless of the young excess.
    log_value_onset_mu: float = float(np.log(2.0e10))
    log_value_onset_sigma: float = 0.7
    # scale: e-folding length of the excess in log-value. 2.0 means the young excess decays by 1/e
    # per e^2 ~ 7.4x of value growth (~1.15 e-foldings per order of magnitude). sigma=0.5 LogNormal
    # (~1.65x either way) when fit.
    log_value_scale_mu: float = 2.0
    log_value_scale_sigma: float = 0.5

    # --- Company-value volatility (IDENTIFIABLE, but FORWARD-anchored) -------------------------
    # Informative LogNormal centered at 0.10/mo (~35%/yr). This is the de-smoothed late-stage-VC
    # figure (Anson ~38%/yr), comparable to a single large-cap tech name (NVDA ~36%/yr) and well
    # above a diversified index (~19%/yr). It is deliberately NOT the raw in-sample scatter of the
    # boom years: fit unconstrained, sigma_v runs to ~73%/yr and the 10-year mark p99 blows past
    # the sample_sanity 100x ceiling (~260x). Same forward-vs-in-sample logic as the drift, applied
    # to the second moment. log_sigma=0.10 keeps the prior tight (1 sigma ~ x[0.90,1.11] = ~31-38%/yr)
    # so the boom-era likelihood can only nudge the posterior to ~43%/yr -- which lands the openai
    # deploy inside ALL FOUR sample_sanity mark bands (m12 p50~1.0, m120 p50~0.45, both p1..p99 in
    # band). Loosen it (toward the in-sample ~50-70%/yr) only for an issuer you truly believe stays
    # that volatile forward.
    sigma_v_mu: float = 0.10
    sigma_v_log_sigma: float = 0.10

    # --- Share/unit count at window origin (IDENTIFIABLE; weak anchor) ------------------------
    # ~400M fully-diluted units, order-of-magnitude guess. sigma=0.5 (~1.65x). The price channel
    # (price = V / shares) pins this against the valuation channel, so the posterior moves freely
    # (openai lands ~190M).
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
