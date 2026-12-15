from __future__ import annotations

from dataclasses import dataclass, field
from decimal import ROUND_HALF_UP, Decimal
from functools import partial

import pytest

from finance.augur.api.config import Config
from finance.augur.model.exogenous import ExogenousSamplingRequest, SampledExogenousBundle, Sampler
from finance.augur.model.series import IssuerId, LevelSeriesKey, SecuritySymbol
from finance.augur.product import service
from finance.augur.product.conftest import MakeProductService
from finance.augur.product.wire import RolloutRequest, ScenarioKey, SpendIndex

VOO = SecuritySymbol("VOO")


BTC = SecuritySymbol("btc")


@dataclass
class CountingModel:
    inner: Sampler
    sample_requests: list[ExogenousSamplingRequest] = field(default_factory=list)

    def emittable_level_keys(self) -> frozenset[LevelSeriesKey]:
        return self.inner.emittable_level_keys()

    def emittable_private_equity_issuers(self) -> frozenset[IssuerId]:
        return self.inner.emittable_private_equity_issuers()

    def sample(self, request: ExogenousSamplingRequest) -> SampledExogenousBundle:
        self.sample_requests.append(request)
        return self.inner.sample(request)


@pytest.fixture
def counting_model(augur_config: Config) -> CountingModel:
    return CountingModel(inner=augur_config.models[augur_config.default_model_id].realize_model())


@pytest.fixture
def product(counting_model: CountingModel, make_product_service: MakeProductService) -> service.ProductService:
    """ProductService over the fixture deployment driven by the `counting_model`."""
    return make_product_service(counting_model)


def usd_quanta(value: float | int) -> str:
    """Expected USD values at the public integer-quantum boundary."""

    return str(int((Decimal(str(value)) / Decimal("0.01")).to_integral_value(rounding=ROUND_HALF_UP)))


def quanta_int(value: object) -> int:
    """Narrow dynamically indexed wire-frame values to an exact quantum count."""

    assert isinstance(value, str)
    return int(value)


make_scenario_key = partial(
    ScenarioKey, model_id="current_model", horizon_months=3, monthly_spend=Decimal(1_000), spend_index=SpendIndex.NONE
)


@pytest.fixture
def scenario_key() -> ScenarioKey:
    return make_scenario_key()


def rollout_request(scenario: ScenarioKey, *, seed: int = 7) -> RolloutRequest:
    """Build the ordinary selected-rollout request; tests override the seed when it matters."""

    return RolloutRequest(scenario=scenario, seed=seed)
