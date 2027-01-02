from __future__ import annotations

from decimal import Decimal

import pytest
import pytest_bazel
from more_itertools import one

from finance.augur.api.config import Config
from finance.augur.api.portfolio import (
    HoldingTaxLotConfig,
    PortfolioAccountConfig,
    PortfolioConfig,
    SecurityHoldingConfig,
    TlhCohort,
    TlhPortfolioSpec,
)
from finance.augur.api.wire import CatalogResponse
from finance.augur.model.asset_key import PrivateEquityAssetKey
from finance.augur.model.series import (
    IssuerId,
    PrivateEquityEventKindCode,
    PrivateEquityRegimeCode,
    SecurityKey,
    SecuritySymbol,
)
from finance.augur.model.testing import (
    ConstantFrameModel,
    PrivateEquityChannels,
    event_matrix_with_month_override,
    event_matrix_with_step,
    int_matrix_with_month_override,
    int_matrix_with_step,
    level_matrix_with_step,
)
from finance.augur.policy.cash_band_household import CashBandHousehold, ManagedSleeve, SecuritySleeve
from finance.augur.policy.funding import ClaimPayer
from finance.augur.product import service
from finance.augur.product.conftest import MakeProductService
from finance.augur.product.holdings import opening_holdings
from finance.augur.product.scenarios import (
    PRIMARY_ACCOUNT_ID,
    Situation,
    build_situation,
    locations_by_id,
    resolve_primary_agent_id,
)
from finance.augur.product.service_fixtures import BTC, VOO, make_scenario_key, rollout_request
from finance.augur.product.testing import TEST_CONFIG_LEVEL_PLACEHOLDERS
from finance.augur.product.wire import (
    FundingPolicy,
    HoldingSaleEvent,
    ManagedSleeveWeight,
    MonthlyExpenseEvent,
    PrivateEquityMarkerEvent,
    PrivateEquityOpportunityEvent,
    SecuritySleeveWeight,
    SleeveWeight,
)
from finance.augur.sim.ids import AccountId, LotId, PortfolioId
from finance.augur.sim.testing.tlh import NO_HARVEST
from finance.augur.testing.money import usd_quanta

# Shared fixtures are registered per module rather than in conftest (STYLE.md Testing).
pytest_plugins = ("finance.augur.product.service_fixtures",)


TEST_MANAGED = PortfolioId("test-managed")


def test_a_scenario_with_no_target_allocation_never_sells_and_fails_the_month(product: service.ProductService) -> None:
    """Omitting the funding policy means no target, and no target means no sales.

    The wire has no "derive it for me" sentinel, so a caller that forgets to send weights is
    NOT quietly granted permission to liquidate the portfolio: the month it cannot cover is
    ruin, loudly. Worth pinning, because the previous shape defaulted the other way — an absent
    sell order meant "sell any holding" — and that difference is invisible until a request that
    used to work starts failing.
    """

    scenario = make_scenario_key(horizon_months=1, monthly_spend=Decimal(300_000))

    detail = product.rollout(rollout_request(scenario))

    assert detail.rollout.failed is True
    assert [event.kind for event in detail.rollout.events] == ["monthly_expense", "failure"]
    expense, _failure = detail.rollout.events
    assert isinstance(expense, MonthlyExpenseEvent)
    assert expense.amount_paid_quanta == usd_quanta(0.0)
    assert expense.shortfall_quanta == usd_quanta(300_000.0)


@pytest.mark.parametrize("btc_weight", [0, 1])
def test_product_zero_weight_excludes_a_holding_instead_of_requesting_its_exit(
    product: service.ProductService, btc_weight: int
) -> None:
    scenario = make_scenario_key(
        horizon_months=1,
        monthly_spend=Decimal(300_000),
        funding_policy=FundingPolicy(
            sleeve_weights=(
                SecuritySleeveWeight(symbol=VOO, weight=0),
                SecuritySleeveWeight(symbol=BTC, weight=btc_weight),
            )
        ),
    )
    detail = product.rollout(rollout_request(scenario))
    sales = [event for event in detail.rollout.events if isinstance(event, HoldingSaleEvent)]
    if btc_weight:
        sale = one(sales)
        assert sale.asset == SecurityKey(symbol=BTC)
        assert sale.proceeds_quanta == usd_quanta(48_125)
        assert not detail.rollout.failed
    else:
        assert not sales
        assert detail.rollout.failed


def test_product_rollout_collapse_revalues_unsold_private_equity(make_product_service: MakeProductService) -> None:
    issuer_id = IssuerId("private_holding_a")
    product = make_product_service(
        ConstantFrameModel(
            levels=TEST_CONFIG_LEVEL_PLACEHOLDERS,
            private_equity={
                issuer_id: PrivateEquityChannels(
                    mark_usd_per_unit=level_matrix_with_step(default=25.0, override=0.5, month=1),
                    event_kind_code=int_matrix_with_month_override(
                        default=int(PrivateEquityEventKindCode.NONE),
                        override=int(PrivateEquityEventKindCode.COLLAPSE),
                        month=1,
                    ),
                    regime_code=int_matrix_with_step(
                        default=int(PrivateEquityRegimeCode.PRIVATE_OPERATING),
                        override=int(PrivateEquityRegimeCode.COLLAPSED),
                        month=1,
                    ),
                    liquidity_blocked=event_matrix_with_step(default=False, override=True, month=1),
                )
            },
        )
    )

    detail = product.rollout(rollout_request(make_scenario_key(horizon_months=2)))

    metrics = detail.rollout.monthly_metrics
    assert metrics["private_equity_value_quanta"] == [usd_quanta(value) for value in [25_000.0, 500.0, 500.0]]
    assert detail.rollout.ending_metrics.private_equity_value_quanta == usd_quanta(500.0)
    assert [
        event
        for event in detail.rollout.events
        if event.kind == "holding_sale"
        and event.asset == PrivateEquityAssetKey(issuer_id=IssuerId("private_holding_a"))
    ] == []
    [pe_event] = [event for event in detail.rollout.events if event.kind == "private_equity_event"]
    assert isinstance(pe_event, PrivateEquityMarkerEvent)
    assert pe_event.event_kind == "collapse"
    assert pe_event.regime == "collapsed"
    assert pe_event.mark_quanta == usd_quanta(0.5)
    assert pe_event.liquidity_blocked is True


def test_product_rollout_includes_private_equity_opportunity_trace(make_product_service: MakeProductService) -> None:
    issuer_id = IssuerId("private_holding_a")
    product = make_product_service(
        ConstantFrameModel(
            levels=TEST_CONFIG_LEVEL_PLACEHOLDERS,
            private_equity={
                issuer_id: PrivateEquityChannels(
                    mark_usd_per_unit=1.0,
                    sale_opportunity_active=event_matrix_with_month_override(default=False, override=True, month=1),
                    event_kind_code=int_matrix_with_month_override(
                        default=int(PrivateEquityEventKindCode.NONE),
                        override=int(PrivateEquityEventKindCode.TENDER),
                        month=1,
                    ),
                )
            },
        )
    )

    detail = product.rollout(rollout_request(make_scenario_key(horizon_months=2)))

    [opportunity] = [event for event in detail.rollout.events if event.kind == "private_equity_opportunity"]
    assert isinstance(opportunity, PrivateEquityOpportunityEvent)
    assert opportunity.month_index == 1
    assert opportunity.asset == PrivateEquityAssetKey(issuer_id=issuer_id)
    assert opportunity.asset_label is not None
    assert opportunity.event_kind == "tender"
    assert opportunity.outcome == "floor_satisfied"
    assert opportunity.shortfall_quanta == usd_quanta(0.0)
    assert opportunity.target_units == pytest.approx(0.0)
    assert opportunity.proceeds_quanta == usd_quanta(0.0)


def test_product_cash_band_sells_nothing_while_cash_sits_inside_it(product: service.ProductService) -> None:
    """Drift alone never trades. The fixture is ~90/10 VOO/BTC against a 1:1 target — as far from
    target as this portfolio gets — and nothing is sold while cash stays above the floor.
    Rebalancing rides cashflow, so a target allocation is not a rebalancing schedule."""

    scenario = make_scenario_key(
        horizon_months=1,
        funding_policy=FundingPolicy(
            cash_floor=Decimal(100_000),
            cash_ceiling=Decimal(300_000),
            cash_band_index_to_inflation=False,
            sleeve_weights=(SecuritySleeveWeight(symbol=VOO, weight=1), SecuritySleeveWeight(symbol=BTC, weight=1)),
        ),
    )

    detail = product.rollout(rollout_request(scenario))

    assert [event.kind for event in detail.rollout.events] == ["monthly_expense"]
    assert detail.rollout.monthly_metrics["cash_quanta"] == [usd_quanta(value) for value in [250_000.0, 250_875.0]]


def test_a_managed_sleeve_weight_lowers_to_its_portfolio_and_draws_on_its_account(
    augur_config: Config, catalog: CatalogResponse
) -> None:
    """A managed weight names the TLH portfolio by id; a security weight on its index names nothing held.

    The portfolio's account joins the ordinary lots' accounts as a source, the opening book
    holds no lot of the index, and the index symbol alone does not reach the portfolio.
    """

    owner = resolve_primary_agent_id(augur_config)
    ordinary = SecurityHoldingConfig(
        position_id="test-ordinary",
        account_id=AccountId("test_ordinary_brokerage"),
        symbol=SecuritySymbol("test-other"),
        unit_value=Decimal(100),
        lots=(
            HoldingTaxLotConfig(
                lot_id=LotId("test-ordinary"),
                holding_period_months_at_start=12,
                quantity=10.0,
                cost_basis=Decimal(1_000),
            ),
        ),
    )
    managed = TlhPortfolioSpec(
        portfolio_id=TEST_MANAGED,
        owner_agent_id=owner,
        account_id=AccountId("test_managed_brokerage"),
        asset=SecurityKey(symbol=SecuritySymbol("test-index")),
        initial_cohorts=[TlhCohort(value=Decimal(3_000), cost_basis=Decimal(3_000), purchase_month_index=-24)],
        assumptions=NO_HARVEST,
    )

    def lowered(*sleeves: SleeveWeight) -> Situation:
        return build_situation(
            make_scenario_key(horizon_months=1, funding_policy=FundingPolicy(sleeve_weights=sleeves)),
            primary_agent_id=owner,
            initial_cash=Decimal(1_000),
            holdings=opening_holdings(
                PortfolioConfig(
                    accounts=(PortfolioAccountConfig(account_id=ordinary.account_id, owner_agent_id=owner),),
                    holdings=(ordinary,),
                ),
                (),
                tlh_portfolios=(managed,),
                primary_agent_id=owner,
                payout_account_id=PRIMARY_ACCOUNT_ID,
            ),
            properties_by_id=catalog.properties_by_id,
            locations=locations_by_id(augur_config.locations),
        )

    situation = lowered(
        ManagedSleeveWeight(portfolio_id=TEST_MANAGED, weight=3),
        SecuritySleeveWeight(symbol=SecuritySymbol("test-other"), weight=1),
    )
    household = situation.household()
    lot = one(situation.lots)
    assert lot.lot_id == "test-ordinary"
    assert isinstance(household, CashBandHousehold)
    assert household.sleeves == (
        ManagedSleeve(portfolio_id=TEST_MANAGED, weight=3),
        SecuritySleeve(asset_id=lot.asset_id, weight=1),
    )
    assert household.source_account_ids == ("test_ordinary_brokerage", "test_managed_brokerage")
    assert isinstance(
        lowered(SecuritySleeveWeight(symbol=SecuritySymbol("test-index"), weight=1)).household(), ClaimPayer
    )


if __name__ == "__main__":
    pytest_bazel.main()
