from __future__ import annotations

import threading
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import get_args

import numpy as np
import pytest
import pytest_bazel
from more_itertools import one

from finance.augur.api.config import Config
from finance.augur.model.exogenous import ExogenousSamplingRequest, SampledExogenousBundle, Sampler
from finance.augur.model.series import InflationKey, IssuerId, LevelSeriesKey, SecurityKey, SecuritySymbol
from finance.augur.model.testing import ConstantFrameModel, PrivateEquityChannels
from finance.augur.product import service
from finance.augur.product.conftest import MakeProductService, with_fixture_macro
from finance.augur.product.service_fixtures import (
    BTC,
    VOO,
    CountingModel,
    make_scenario_key,
    quanta_int,
    rollout_request,
)
from finance.augur.product.testing import TEST_CONFIG_LEVEL_PLACEHOLDERS
from finance.augur.product.wire import MetricName, ProductProjectionRequest, ScenarioKey
from finance.augur.testing.money import usd_quanta
from finance.augur.x.models.independent import IndependentProviderConfig

# Shared fixtures are registered per module rather than in conftest (STYLE.md Testing).
pytest_plugins = ("finance.augur.product.service_fixtures",)


@dataclass
class MissingRequiredExogenousModel:
    sample_requests: list[ExogenousSamplingRequest] = field(default_factory=list)

    def emittable_level_keys(self) -> frozenset[LevelSeriesKey]:
        # The whole point of this fixture is to fail validation by emitting nothing while the
        # request demands something — so it claims to emit "anything" (callers still drive the
        # request keys directly and `validate_sample_satisfies_request` catches the empty bundle).
        return frozenset()

    def emittable_private_equity_issuers(self) -> frozenset[IssuerId]:
        return frozenset()

    def sample(self, request: ExogenousSamplingRequest) -> SampledExogenousBundle:
        self.sample_requests.append(request)
        # Empty bundle (all roles default to typed-empty frames) — models the
        # provider that fails to satisfy the request's required level series.
        return SampledExogenousBundle()


def _projection_request(
    scenario: ScenarioKey,
    *,
    first_seed: int = 7,
    rollout_count: int = 2,
    metric: MetricName = "cash",
    fan_percentiles: tuple[float, ...] = (5, 50, 95),
    terminal_percentiles: tuple[float, ...] = (0, 50, 100),
) -> ProductProjectionRequest:
    """Build a product projection request while keeping seed/batch/metric/percentile overrides visible."""

    return ProductProjectionRequest(
        scenario=scenario,
        first_seed=first_seed,
        rollout_count=rollout_count,
        metric=metric,
        fan_percentiles=fan_percentiles,
        terminal_percentiles=terminal_percentiles,
    )


def test_projection_simulates_requested_horizon(product: service.ProductService, counting_model: CountingModel) -> None:
    """Product projections run at the requested horizon, not the server max horizon."""

    def fan_request(horizon_months: int) -> ProductProjectionRequest:
        return _projection_request(
            make_scenario_key(horizon_months=horizon_months),
            rollout_count=1,
            metric="net_worth",
            fan_percentiles=(50.0,),
        )

    short = product.projection_summary(fan_request(2)).metric_fan
    long = product.projection_summary(fan_request(5)).metric_fan

    assert [request.horizon_months for request in counting_model.sample_requests] == [2, 5]
    # horizon h → snapshots 0..h, i.e. h+1 monthly points.
    assert len(set(short.monthly_metric_fan["month_index"])) == 3
    assert len(set(long.monthly_metric_fan["month_index"])) == 6

    # `percentiles=(50.0,)` → exactly one value per month, so month_index keys are unique.
    short_by_month = dict(
        zip(short.monthly_metric_fan["month_index"], short.monthly_metric_fan["value_quanta"], strict=True)
    )
    # Terminal percentile is the metric at the requested horizon's last month.
    assert one(short.terminal_metric_percentiles["value_quanta"]) == pytest.approx(short_by_month[2])


def test_projection_rejects_horizon_above_server_max(product: service.ProductService, augur_config: Config) -> None:
    request = _projection_request(make_scenario_key(horizon_months=augur_config.max_horizon_months + 1))
    with pytest.raises(ValueError, match=f"exceeds server max {augur_config.max_horizon_months}"):
        product.projection_summary(request)


def test_product_fails_when_sample_is_missing_required_series(
    make_product_service: MakeProductService, scenario_key: ScenarioKey
) -> None:
    model = MissingRequiredExogenousModel()
    product = make_product_service(model)

    # The portfolio's index-proxy holding is VOO; that it tracks SPY is the model's mirror, so
    # the scenario's DEMAND is for VOO — the holding's own symbol.
    with pytest.raises(ValueError, match=SecurityKey(symbol=SecuritySymbol("VOO")).wire_id):
        product.rollout(rollout_request(scenario_key))

    assert model.sample_requests[0].required_level_series


def test_product_fails_when_crypto_holding_price_is_not_modeled(
    augur_config: Config, make_product_service: MakeProductService, scenario_key: ScenarioKey
) -> None:
    def without_btc(model: IndependentProviderConfig) -> IndependentProviderConfig:
        securities = {symbol: spec for symbol, spec in model.asset_prices.security.items() if symbol != "btc"}
        return model.model_copy(update={"asset_prices": model.asset_prices.model_copy(update={"security": securities})})

    provider = with_fixture_macro(augur_config.models[augur_config.default_model_id], without_btc)
    model = provider.realize_model()
    product = make_product_service(model, config=augur_config)

    with pytest.raises(ValueError, match="security:btc"):
        product.rollout(rollout_request(scenario_key))


def test_metric_fan_terminal_distribution_and_rollout_detail_behavior(
    product: service.ProductService, counting_model: CountingModel, scenario_key: ScenarioKey
) -> None:
    summary = product.projection_summary(
        _projection_request(
            scenario_key,
            first_seed=7,
            rollout_count=2,
            metric="cash",
            fan_percentiles=(0, 50, 100),
            terminal_percentiles=(0, 1, 2, 50, 100),
        )
    )
    fan = summary.metric_fan

    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8)]
    assert counting_model.sample_requests[0].required_level_series == frozenset(
        {
            SecurityKey(symbol=VOO),
            SecurityKey(symbol=BTC),
            SecurityKey(symbol=SecuritySymbol("eth")),
            # Demanded by the config's TIPS rung, not by anything priced: an inflation-indexed
            # bond's principal rides CPI, so it needs the path even though a bond has no price
            # series of its own.
            InflationKey(),
        }
    )
    assert counting_model.sample_requests[0].required_private_equity_issuers == frozenset({"private_holding_a"})
    assert fan.currency_code == "USD"
    assert fan.currency_quantum == "0.01"
    assert fan.metric == "cash"
    assert fan.failed_count == 0
    assert len(fan.monthly_metric_fan["month_index"]) == 12
    assert fan.monthly_metric_fan["month_index"] == [0, 0, 0, 1, 1, 1, 2, 2, 2, 3, 3, 3]
    assert fan.monthly_metric_fan["percentile"] == [0.0, 50.0, 100.0] * 4
    # Each month is -$1,000 of spend, offset once at month 0 by $1,875 of bond coupon: the TIPS
    # pays $1,000 (100k at 2%/yr, semiannual) and the muni $875 (50k at 3.5%/yr).
    assert fan.monthly_metric_fan["value_quanta"] == [
        usd_quanta(value)
        for value in [
            250_000.0,
            250_000.0,
            250_000.0,
            250_875.0,
            250_875.0,
            250_875.0,
            249_875.0,
            249_875.0,
            249_875.0,
            248_875.0,
            248_875.0,
            248_875.0,
        ]
    ]
    assert fan.terminal_metric_percentiles == {
        "percentile": [0.0, 50.0, 100.0],
        "value_quanta": [usd_quanta(248_875.0)] * 3,
    }

    terminal_distribution = summary.terminal_distribution

    assert terminal_distribution.currency_code == "USD"
    assert terminal_distribution.currency_quantum == "0.01"
    assert terminal_distribution.metric == "cash"
    assert terminal_distribution.failed_count == 0
    assert terminal_distribution.terminal_metric_percentiles == {
        "percentile": [0.0, 1.0, 2.0, 50.0, 100.0],
        "value_quanta": [usd_quanta(248_875.0)] * 5,
    }
    assert terminal_distribution.terminal_metric_samples == {
        "seed": [7, 8],
        "value_quanta": [usd_quanta(248_875.0), usd_quanta(248_875.0)],
        "failed": [False, False],
    }

    detail = product.rollout(rollout_request(scenario_key))

    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8), (7,)]
    assert detail.rollout.seed == 7
    assert detail.currency_code == "USD"
    assert detail.currency_quantum == "0.01"
    assert detail.rollout.monthly_metrics["cash_quanta"] == [
        usd_quanta(value) for value in [250_000.0, 250_875.0, 249_875.0, 248_875.0]
    ]
    assert detail.rollout.monthly_metrics["holding_value_quanta"][0] == usd_quanta(835_500.0)
    assert detail.rollout.monthly_metrics["liquid_net_worth_quanta"][0] == usd_quanta(1_085_500.0)
    # +$25k for the PHA private-equity position (1000 units at $25 anchor), +$150k for the two
    # bond rungs at face. Bonds are in net worth and deliberately NOT in liquid net worth above:
    # held to maturity, they are neither marked nor saleable.
    assert detail.rollout.monthly_metrics["net_worth_quanta"][0] == usd_quanta(1_260_500.0)
    assert [event.kind for event in detail.rollout.events] == ["monthly_expense"] * 3
    assert [event.amount_paid_quanta for event in detail.rollout.events if event.kind == "monthly_expense"] == [
        usd_quanta(1_000.0),
        usd_quanta(1_000.0),
        usd_quanta(1_000.0),
    ]

    holding_fan = product.projection_summary(
        _projection_request(scenario_key, first_seed=7, rollout_count=2, metric="holding_value", fan_percentiles=(50,))
    ).metric_fan

    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8), (7,), (7, 8)]
    assert holding_fan.monthly_metric_fan["value_quanta"][0] == usd_quanta(835_500.0)

    fan_with_one_new_seed = product.projection_summary(
        _projection_request(scenario_key, first_seed=7, rollout_count=3, metric="cash", fan_percentiles=(50,))
    ).metric_fan

    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8), (7,), (7, 8), (7, 8, 9)]
    assert fan_with_one_new_seed.monthly_metric_fan["percentile"] == [50.0] * 4


def test_a_single_rollout_fan_agrees_with_the_selected_rollout_for_every_metric(
    product: service.ProductService, scenario_key: ScenarioKey
) -> None:
    monthly_metrics = product.rollout(rollout_request(scenario_key, seed=7)).rollout.monthly_metrics

    for metric in get_args(MetricName):
        column = monthly_metrics[f"{metric}_quanta"]
        fan = product.projection_summary(
            _projection_request(scenario_key, first_seed=7, rollout_count=1, metric=metric, fan_percentiles=(50.0,))
        ).metric_fan
        assert fan.monthly_metric_fan["value_quanta"] == column, metric
        # Terminal shortfall is cumulative over the horizon; every other metric is the end snapshot.
        terminal = str(sum(quanta_int(value) for value in column)) if metric == "shortfall" else column[-1]
        assert one(fan.terminal_metric_percentiles["value_quanta"]) == terminal, metric


@dataclass
class OverlapRecordingSampler:
    """Holds each sampling until `release` is set and records how many were in flight at once."""

    inner: Sampler
    started: threading.Event = field(default_factory=threading.Event)
    release: threading.Event = field(default_factory=threading.Event)
    lock: threading.Lock = field(default_factory=threading.Lock)
    active: int = 0
    max_active: int = 0

    def emittable_level_keys(self) -> frozenset[LevelSeriesKey]:
        return self.inner.emittable_level_keys()

    def emittable_private_equity_issuers(self) -> frozenset[IssuerId]:
        return self.inner.emittable_private_equity_issuers()

    def sample(self, request: ExogenousSamplingRequest) -> SampledExogenousBundle:
        with self.lock:
            self.active += 1
            self.max_active = max(self.max_active, self.active)
            self.started.set()
        self.release.wait(timeout=5)
        try:
            return self.inner.sample(request)
        finally:
            with self.lock:
                self.active -= 1


def test_concurrent_projection_and_rollout_requests_run_serially(
    product: service.ProductService, counting_model: CountingModel, scenario_key: ScenarioKey
) -> None:
    overlap = OverlapRecordingSampler(counting_model.inner)
    counting_model.inner = overlap

    with ThreadPoolExecutor(max_workers=2) as executor:
        projection_future = executor.submit(product.projection_summary, _projection_request(scenario_key))
        assert overlap.started.wait(timeout=5)
        rollout_future = executor.submit(product.rollout, rollout_request(scenario_key))
        overlap.release.set()
        projection_future.result(timeout=10)
        rollout_future.result(timeout=10)

    assert overlap.max_active == 1
    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8), (7,)]


def test_terminal_distribution_samples_identify_rollout_terminal_values(
    make_product_service: MakeProductService,
) -> None:
    issuer_id = IssuerId("private_holding_a")

    def mark_by_rollout(request: ExogenousSamplingRequest) -> np.ndarray:
        marks = np.asarray([10.0, 20.0, 30.0], dtype=np.float64)[: request.rollout_count]
        matrix = np.repeat(marks[:, np.newaxis], request.horizon_months + 1, axis=1)
        matrix[:, 0] = 25.0
        return matrix

    model = ConstantFrameModel(
        levels=TEST_CONFIG_LEVEL_PLACEHOLDERS,
        private_equity={issuer_id: PrivateEquityChannels(mark_usd_per_unit=mark_by_rollout)},
    )
    product = make_product_service(model)
    scenario = make_scenario_key(horizon_months=2)

    distribution = product.projection_summary(
        _projection_request(
            scenario, first_seed=101, rollout_count=3, metric="private_equity_value", terminal_percentiles=(0, 50, 100)
        )
    ).terminal_distribution

    assert [request.rollout_seeds for request in model.sample_requests] == [(101, 102, 103)]
    assert distribution.terminal_metric_percentiles == {
        "percentile": [0.0, 50.0, 100.0],
        "value_quanta": [usd_quanta(value) for value in [10_000.0, 20_000.0, 30_000.0]],
    }
    assert distribution.terminal_metric_samples == {
        "seed": [101, 102, 103],
        "value_quanta": [usd_quanta(value) for value in [10_000.0, 20_000.0, 30_000.0]],
        "failed": [False, False, False],
    }


def _with_cache_entries(config: Config, entries: int) -> Config:
    return config.model_copy(update={"projection_cache_entries": entries})


def test_repeated_projection_and_rollout_requests_reuse_one_simulation(
    product: service.ProductService, counting_model: CountingModel, scenario_key: ScenarioKey
) -> None:
    """The frontend re-sends byte-identical bodies on reload and chart toggles."""

    projection, rollout = _projection_request(scenario_key), rollout_request(scenario_key)

    assert product.projection_summary(projection) == product.projection_summary(projection)
    assert product.rollout(rollout) == product.rollout(rollout)
    assert [request.rollout_seeds for request in counting_model.sample_requests] == [(7, 8), (7,)]


def test_a_request_differing_in_any_field_simulates_again(
    product: service.ProductService, counting_model: CountingModel, scenario_key: ScenarioKey
) -> None:
    product.projection_summary(_projection_request(scenario_key))
    product.projection_summary(_projection_request(scenario_key, metric="net_worth"))
    product.projection_summary(_projection_request(scenario_key, first_seed=11))
    product.projection_summary(_projection_request(make_scenario_key(horizon_months=4)))

    assert len(counting_model.sample_requests) == 4


def test_the_projection_cache_evicts_least_recently_used_entries(
    counting_model: CountingModel,
    augur_config: Config,
    make_product_service: MakeProductService,
    scenario_key: ScenarioKey,
) -> None:
    product = make_product_service(counting_model, config=_with_cache_entries(augur_config, 1))
    cash, net_worth = _projection_request(scenario_key), _projection_request(scenario_key, metric="net_worth")

    product.projection_summary(cash)
    product.projection_summary(net_worth)
    product.projection_summary(cash)

    # The one-entry bound dropped the cash projection when the net-worth one arrived.
    assert len(counting_model.sample_requests) == 3


def test_zero_cache_entries_simulates_every_request(
    counting_model: CountingModel,
    augur_config: Config,
    make_product_service: MakeProductService,
    scenario_key: ScenarioKey,
) -> None:
    product = make_product_service(counting_model, config=_with_cache_entries(augur_config, 0))
    request = _projection_request(scenario_key)

    product.projection_summary(request)
    product.projection_summary(request)

    assert len(counting_model.sample_requests) == 2


def test_a_caller_cannot_corrupt_a_cached_projection(
    product: service.ProductService, scenario_key: ScenarioKey
) -> None:
    """Responses are frozen models, but the `Frame` payloads inside them are mutable."""

    request = _projection_request(scenario_key)
    first = product.projection_summary(request)
    simulated = first.metric_fan.monthly_metric_fan["value_quanta"][0]
    first.metric_fan.monthly_metric_fan["value_quanta"][0] = "999"

    assert product.projection_summary(request).metric_fan.monthly_metric_fan["value_quanta"][0] == simulated


if __name__ == "__main__":
    pytest_bazel.main()
