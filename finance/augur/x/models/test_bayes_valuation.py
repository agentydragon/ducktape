"""One monthly step of the valuation process used in both private-equity fits."""

import math

import jax
import jax.numpy as jnp
import numpy as np
import pytest_bazel

from finance.augur.x.models.bayes_valuation import ValuationDraw


def test_drift_reverts_from_the_opening_value_before_the_shock() -> None:
    draw = ValuationDraw(
        log_v0=jnp.asarray(20.0),
        log_shares0=jnp.asarray(15.0),
        mu_mature=jnp.asarray(0.01),
        mu_young_excess=jnp.asarray(0.06),
        log_value_onset=jnp.asarray(20.0),
        log_value_scale=jnp.asarray(2.0),
        sigma_v=jnp.asarray(0.1),
    )
    # A shock can cross the onset. Only the next month's drift sees the new level.
    closing = jax.jit(ValuationDraw.advance)(draw, jnp.array([19.9, 20.0, 22.0]), jnp.array([0.3, -0.2, 0.0]))
    np.testing.assert_allclose(closing, [19.9 + 0.07 + 0.3, 20.0 + 0.07 - 0.2, 22.0 + 0.01 + 0.06 / math.e], rtol=1e-6)


if __name__ == "__main__":
    pytest_bazel.main()
