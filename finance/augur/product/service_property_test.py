from __future__ import annotations

from decimal import Decimal
from functools import partial

import pytest
import pytest_bazel
from more_itertools import one

from finance.augur.api.config import Config
from finance.augur.api.finance import FinanceSnapshot
from finance.augur.api.portfolio import PortfolioConfig
from finance.augur.api.wire import CatalogResponse
from finance.augur.model.series import HomeValueKey, InflationKey, LocationId, RentKey
from finance.augur.product import service
from finance.augur.product.conftest import MakeProductService
from finance.augur.product.holdings import opening_holdings
from finance.augur.product.scenarios import (
    PRIMARY_ACCOUNT_ID,
    Home,
    PropertyCashflow,
    Situation,
    build_situation,
    locations_by_id,
    resolve_primary_agent_id,
)
from finance.augur.product.service_fixtures import (
    CountingModel,
    make_scenario_key,
    quanta_int,
    rollout_request,
    usd_quanta,
)
from finance.augur.product.wire import (
    DEFAULT_ANNUAL_INSURANCE_PCT,
    DEFAULT_ANNUAL_MAINTENANCE_PCT,
    CashFinancing,
    ClosingCostPaymentEvent,
    HoaDuesPaymentEvent,
    HomeownersInsurancePaymentEvent,
    MortgageFinancing,
    MortgagePaymentEvent,
    OutsideRentPaymentEvent,
    PropertyMaintenancePaymentEvent,
    PropertyPurchase,
    PropertyPurchaseEvent,
    PropertyTaxPaymentEvent,
    RentalIncomePlan,
    RentalManagement,
    ScenarioKey,
    SetPrimaryResidenceEventWire,
    SetPrimaryResidenceMarkerEvent,
    SetRentedFractionEventWire,
)
from finance.augur.sim.ids import PropertyId
from finance.augur.sim.market_path import IndexedAmount
from finance.augur.sim.schedule import Once, Recurring

# Shared fixtures are registered per module rather than in conftest (STYLE.md Testing).
pytest_plugins = ("finance.augur.product.service_fixtures",)


LOCATION_A = LocationId("location_a")


LOCATION_A_PROPERTY = PropertyId("location_a_property")


def _usd_from_quanta(value: str) -> float:
    """Test-only USD view for an approximate assertion over dynamic calculations."""

    return float(Decimal(value) * Decimal("0.01"))


def _situation(
    scenario: ScenarioKey, augur_config: Config, catalog: CatalogResponse, *, initial_cash: Decimal = Decimal(1_200_000)
) -> Situation:
    """`scenario` over the fixture deployment with no portfolio holdings."""

    primary_agent_id = resolve_primary_agent_id(augur_config)
    return build_situation(
        scenario,
        primary_agent_id=primary_agent_id,
        initial_cash=initial_cash,
        holdings=opening_holdings(
            PortfolioConfig(),
            (),
            tlh_portfolios=(),
            primary_agent_id=primary_agent_id,
            payout_account_id=PRIMARY_ACCOUNT_ID,
        ),
        properties_by_id=catalog.properties_by_id,
        locations=locations_by_id(augur_config.locations),
    )


def _home(situation: Situation) -> Home:
    assert situation.home is not None
    return situation.home


def _cashflows(home: Home, schedule: type[Once | Recurring], cause_id: str) -> list[PropertyCashflow]:
    return [
        transfer
        for transfer in home.cashflows
        if isinstance(transfer.schedule, schedule) and transfer.cause_id == cause_id
    ]


def _with_fixed_cash(config: Config, cash: Decimal | int | str) -> Config:
    fixed = config.portfolio_sources.fixed
    snapshot = fixed.snapshot or FinanceSnapshot(as_of_date="1970-01-01")
    return config.model_copy(
        update={
            "portfolio_sources": config.portfolio_sources.model_copy(
                update={"fixed": fixed.model_copy(update={"snapshot": snapshot.model_copy(update={"cash": cash})})}
            )
        }
    )


_cash_purchase = partial(
    PropertyPurchase, property_id=LOCATION_A_PROPERTY, financing=CashFinancing(), is_primary_residence=True
)


def test_outside_rent_emits_yearly_re_pegged_obligation(
    product: service.ProductService, counting_model: CountingModel
) -> None:
    scenario = make_scenario_key(horizon_months=14, monthly_rent=Decimal(3_000), rental_location_id=LOCATION_A)

    detail = product.rollout(rollout_request(scenario))

    rent_events = [event for event in detail.rollout.events if event.kind == "outside_rent"]
    # 14 monthly rent payments — one per event month.
    assert len(rent_events) == 14
    assert all(isinstance(event, OutsideRentPaymentEvent) for event in rent_events)
    # Year 0 (months 0..11) all peg at the base amount: rent_series[0]/rent_series[0] = 1.
    year_zero = [event for event in rent_events if event.month_index < 12]
    assert {event.amount_paid_quanta for event in year_zero} == {usd_quanta(3_000.0)}
    # Year 1 (months 12..) rescales by rent_series[12]/rent_series[0] — stochastic, so non-3000.
    year_one = [event for event in rent_events if event.month_index >= 12]
    assert year_one
    assert all(event.amount_paid_quanta != usd_quanta(3_000.0) for event in year_one)
    # Within year 1 the amount stays flat.
    assert len({event.amount_paid_quanta for event in year_one}) == 1
    # Required-level-series for the request should include the location-keyed rent series.
    assert RentKey(location_id=LOCATION_A) in counting_model.sample_requests[0].required_level_series

    # Year-0 cash drops by spend + rent = 4000 each month deterministically. Asserted as a
    # per-month DELTA rather than a 12-month total: the fixture's bond rungs pay coupons in
    # months 0 and 6, and the TIPS coupon rides a stochastic CPI, so a cumulative figure would
    # depend on the sampled inflation path and this test is about rent.
    cash = detail.rollout.monthly_metrics["cash_quanta"]
    assert cash[0] == usd_quanta(250_000.0)
    for month in (2, 3, 4, 5):
        drop = quanta_int(cash[month]) - quanta_int(cash[month - 1])
        assert drop == int(usd_quanta(-4_000.0)), month
    # Monthly_expense events are still emitted alongside, distinctly from outside_rent.
    expense_events = [event for event in detail.rollout.events if event.kind == "monthly_expense"]
    assert len(expense_events) == 14
    assert all(event.amount_paid_quanta == usd_quanta(1_000.0) for event in expense_events)


def test_outside_rent_zero_omits_rent_series_requirement(
    product: service.ProductService, counting_model: CountingModel, scenario_key: ScenarioKey
) -> None:
    # scenario_key carries no rent.
    product.rollout(rollout_request(scenario_key))

    assert not any(isinstance(key, RentKey) for key in counting_model.sample_requests[0].required_level_series)


def test_outside_rent_rejects_unknown_location(product: service.ProductService, counting_model: CountingModel) -> None:
    scenario = make_scenario_key(monthly_rent=Decimal(3_000), rental_location_id=LocationId("not_a_real_location"))

    with pytest.raises(ValueError, match="not_a_real_location"):
        product.rollout(rollout_request(scenario))

    # Refused before anything is sampled; otherwise it would fail later, on the rent series it demands.
    assert counting_model.sample_requests == []


def test_scenario_key_rejects_rent_without_location() -> None:
    with pytest.raises(ValueError, match=r"rental_location_id is required"):
        make_scenario_key(monthly_rent=Decimal(3_000))


def test_scenario_key_rejects_location_without_rent() -> None:
    with pytest.raises(ValueError, match=r"rental_location_id must be unset"):
        make_scenario_key(rental_location_id=LOCATION_A)


@pytest.fixture
def mortgage_purchase_scenario() -> ScenarioKey:
    return make_scenario_key(
        horizon_months=2,
        property_purchase=PropertyPurchase(
            property_id=LOCATION_A_PROPERTY,
            financing=MortgageFinancing(term_months=360, down_payment_pct=20.0, annual_rate_pct=7.0),
            is_primary_residence=True,
        ),
    )


def test_property_purchase_emits_purchase_mortgage_and_property_tax_events(
    product: service.ProductService, mortgage_purchase_scenario: ScenarioKey
) -> None:
    detail = product.rollout(rollout_request(mortgage_purchase_scenario))

    [purchase] = [event for event in detail.rollout.events if event.kind == "property_purchase"]
    assert isinstance(purchase, PropertyPurchaseEvent)
    assert purchase.property_id == "location_a_property"
    assert purchase.month_index == 0
    assert purchase.purchase_price_quanta == usd_quanta(900_000.0)
    assert purchase.down_payment_quanta == usd_quanta(180_000.0)
    assert purchase.mortgage_principal_quanta == usd_quanta(720_000.0)

    [closing] = [event for event in detail.rollout.events if event.kind == "closing_cost_payment"]
    assert isinstance(closing, ClosingCostPaymentEvent)
    assert closing.property_id == "location_a_property"
    assert closing.month_index == 0
    assert closing.amount_quanta == usd_quanta(900_000.0 * 0.015)

    mortgage_payments = [event for event in detail.rollout.events if event.kind == "mortgage_payment"]
    monthly_payment = 720_000.0 * (0.07 / 12) / (1.0 - (1.0 + 0.07 / 12) ** -360)
    assert mortgage_payments
    for event in mortgage_payments:
        assert isinstance(event, MortgagePaymentEvent)
        assert _usd_from_quanta(event.amount_quanta) == pytest.approx(monthly_payment)
        assert int(event.interest_quanta) + int(event.principal_quanta) == int(event.amount_quanta)

    # Location A's situs is San Francisco, and the app's month 0 is January 2024. February is the
    # eighth month of FY 2023-24, billed on the $900,000 price at 1.17769382% with no exemption (the
    # owner was not there on its lien date): $10,599.24 a year, of which February pays the eighth
    # cumulative twelfth, $7,066.16 - $6,182.89 = $883.27.
    [tax_event] = [event for event in detail.rollout.events if event.kind == "property_tax_payment"]
    assert isinstance(tax_event, PropertyTaxPaymentEvent)
    assert tax_event.month_index == 1
    assert tax_event.amount_due_quanta == usd_quanta(883.27)
    assert tax_event.amount_paid_quanta == tax_event.amount_due_quanta
    assert tax_event.shortfall_quanta == usd_quanta(0.0)


def test_product_lowers_primary_residence_assignments_to_housing(
    augur_config: Config, catalog: CatalogResponse
) -> None:
    primary_agent_id = resolve_primary_agent_id(augur_config)
    scenario = make_scenario_key(
        horizon_months=36,
        property_purchase=_cash_purchase(
            lifecycle_events=(
                SetPrimaryResidenceEventWire(month=12, is_primary_residence=False),
                SetPrimaryResidenceEventWire(month=24, is_primary_residence=True),
            )
        ),
    )

    home = _home(_situation(scenario, augur_config, catalog))

    assert [(row.agent_id, row.property_id) for row in home.housing.initial_residences] == [
        (primary_agent_id, "location_a_property")
    ]
    assert [(row.month, row.agent_id, row.property_id) for row in home.housing.residence_events] == [
        (12, primary_agent_id, None),
        (24, primary_agent_id, "location_a_property"),
    ]


def test_product_full_property_rent_scales_by_fraction_vacancy_and_rent_denominated_fees(
    augur_config: Config, catalog: CatalogResponse
) -> None:
    scenario = make_scenario_key(
        horizon_months=12,
        property_purchase=_cash_purchase(
            initial_rental=RentalIncomePlan(
                full_property_monthly_rent=Decimal("6000.02"), fraction_rented=0.5, vacancy_pct=0.10
            ),
            rental_management=RentalManagement(management_fee_pct=50.0, leasing_fee_months=1.0, avg_tenancy_months=24),
        ),
    )

    situation = _situation(scenario, augur_config, catalog)
    home = _home(situation)
    owner = resolve_primary_agent_id(augur_config)
    agency = "property_management_agency"
    balances = dict(situation.accounts)
    payments = []
    for flow in home.cashflows:
        assert flow.property_id == LOCATION_A_PROPERTY
        assert isinstance(flow.amount, IndexedAmount)
        assert flow.amount.series_id == RentKey(location_id=LOCATION_A).wire_id
        for account in (flow.from_account, flow.to_account):
            if account.agent_id != owner:
                assert balances[account] == 0
        payments.append(
            (
                flow.cause_id,
                flow.schedule,
                flow.from_account.agent_id,
                flow.to_account.agent_id,
                flow.amount.base_amount,
            )
        )

    # Half the property rents for $3000.01. After vacancy, $2700.009 rounds to $2700.01.
    # Charging 50% before rounding would miss a cent. Leasing uses rent before vacancy.
    assert payments == [
        ("leasing_fee:location_a_property:m0", Once(month=0), owner, agency, 300_001),
        ("rental_income:location_a_property", Recurring(start_month=0, end_month=11), "tenant", owner, 270_001),
        ("management_fee:location_a_property", Recurring(start_month=0, end_month=11), owner, agency, 135_001),
    ]


def test_product_rental_lifecycle_resizes_tenant_rent_and_management_fees(
    augur_config: Config, catalog: CatalogResponse
) -> None:
    scenario = make_scenario_key(
        horizon_months=12,
        property_purchase=_cash_purchase(
            initial_rental=RentalIncomePlan(
                full_property_monthly_rent=Decimal(6_000), fraction_rented=0.25, vacancy_pct=0.10
            ),
            rental_management=RentalManagement(management_fee_pct=8.0, leasing_fee_months=1.0, avg_tenancy_months=24),
            lifecycle_events=(
                SetRentedFractionEventWire(month=3, rented_fraction=0.75),
                SetRentedFractionEventWire(month=6, rented_fraction=0.0),
                SetRentedFractionEventWire(month=8, rented_fraction=0.5),
            ),
        ),
    )

    home = _home(_situation(scenario, augur_config, catalog))

    rent_transfers = _cashflows(home, Recurring, "rental_income:location_a_property")
    assert {transfer.property_id for transfer in rent_transfers} == {"location_a_property"}
    assert [transfer.schedule for transfer in rent_transfers] == [
        Recurring(start_month=start, end_month=end) for start, end in ((0, 2), (3, 5), (8, 11))
    ]
    rent_amounts = []
    for rent_transfer in rent_transfers:
        assert isinstance(rent_transfer.amount, IndexedAmount)
        rent_amounts.append(rent_transfer.amount.base_amount)
        assert rent_transfer.amount.series_id == RentKey(location_id=LOCATION_A).wire_id
    assert rent_amounts == [
        quanta_int(usd_quanta(amount))
        for amount in (6_000.0 * 0.25 * 0.90, 6_000.0 * 0.75 * 0.90, 6_000.0 * 0.5 * 0.90)
    ]

    management_fees = _cashflows(home, Recurring, "management_fee:location_a_property")
    assert {transfer.property_id for transfer in management_fees} == {"location_a_property"}
    assert [transfer.schedule for transfer in management_fees] == [
        Recurring(start_month=start, end_month=end) for start, end in ((0, 2), (3, 5), (8, 11))
    ]
    fee_amounts = []
    for management_fee in management_fees:
        assert isinstance(management_fee.amount, IndexedAmount)
        fee_amounts.append(management_fee.amount.base_amount)
    assert fee_amounts == [
        quanta_int(usd_quanta(amount))
        for amount in (6_000.0 * 0.25 * 0.90 * 0.08, 6_000.0 * 0.75 * 0.90 * 0.08, 6_000.0 * 0.5 * 0.90 * 0.08)
    ]

    leasing_fees = [
        transfer
        for _, transfer in sorted(
            (
                (transfer.schedule.month, transfer)
                for transfer in home.cashflows
                if isinstance(transfer.schedule, Once)
                and transfer.cause_id.startswith("leasing_fee:location_a_property:")
            ),
            key=lambda fee: fee[0],
        )
    ]
    assert {transfer.property_id for transfer in leasing_fees} == {"location_a_property"}
    assert [transfer.schedule for transfer in leasing_fees] == [Once(month=month) for month in (0, 3, 8)]
    leasing_amounts = []
    for leasing_fee in leasing_fees:
        assert isinstance(leasing_fee.amount, IndexedAmount)
        leasing_amounts.append(leasing_fee.amount.base_amount)
    assert leasing_amounts == [
        quanta_int(usd_quanta(amount)) for amount in (6_000.0 * 0.25, 6_000.0 * 0.75, 6_000.0 * 0.5)
    ]


def test_future_rental_lifecycle_uses_property_rent_estimate_without_initial_rental(
    augur_config: Config, catalog: CatalogResponse
) -> None:
    scenario = make_scenario_key(
        horizon_months=6,
        property_purchase=_cash_purchase(lifecycle_events=(SetRentedFractionEventWire(month=3, rented_fraction=0.5),)),
    )

    home = _home(_situation(scenario, augur_config, catalog))

    rent_transfer = one(_cashflows(home, Recurring, "rental_income:location_a_property"))
    assert rent_transfer.property_id == "location_a_property"
    assert rent_transfer.schedule == Recurring(start_month=3, end_month=5)
    assert isinstance(rent_transfer.amount, IndexedAmount)
    assert rent_transfer.amount.base_amount == quanta_int(usd_quanta(4_200.0 * 0.5 * 0.95))
    assert rent_transfer.amount.series_id == RentKey(location_id=LOCATION_A).wire_id


def test_future_rental_lifecycle_requires_rent_series_at_product_api(
    counting_model: CountingModel, augur_config: Config, make_product_service: MakeProductService
) -> None:
    config = _with_fixed_cash(augur_config, 1_200_000)
    product = make_product_service(counting_model, config=config)
    scenario = make_scenario_key(
        horizon_months=6,
        property_purchase=_cash_purchase(lifecycle_events=(SetRentedFractionEventWire(month=3, rented_fraction=0.5),)),
    )

    detail = product.rollout(rollout_request(scenario))

    assert detail.rollout.failed is False
    assert RentKey(location_id=LOCATION_A) in counting_model.sample_requests[0].required_level_series


def test_primary_residence_event_emits_rollout_marker(
    counting_model: CountingModel, augur_config: Config, make_product_service: MakeProductService
) -> None:
    config = _with_fixed_cash(augur_config, 1_200_000)
    product = make_product_service(counting_model, config=config)
    scenario = make_scenario_key(
        property_purchase=_cash_purchase(
            lifecycle_events=(SetPrimaryResidenceEventWire(month=1, is_primary_residence=False),)
        )
    )

    detail = product.rollout(rollout_request(scenario))

    [event] = [event for event in detail.rollout.events if event.kind == "set_primary_residence"]
    assert isinstance(event, SetPrimaryResidenceMarkerEvent)
    assert event.month_index == 1
    assert event.agent_id == resolve_primary_agent_id(config)
    assert event.property_id is None
    assert event.is_primary_residence is False


def test_property_purchase_metrics_track_value_balance_and_equity(
    product: service.ProductService, counting_model: CountingModel, mortgage_purchase_scenario: ScenarioKey
) -> None:
    detail = product.rollout(rollout_request(mortgage_purchase_scenario))

    # month_index=0 is the pre-purchase opening snapshot; the property activates at index 1
    # (end of purchase month). Values mark-to-market against the home_value series so the index-1
    # value may deviate from the $900k purchase price, but it must be positive and obey the
    # accounting identities below.
    metrics = detail.rollout.monthly_metrics
    assert metrics["property_value_quanta"][0] == usd_quanta(0.0)
    assert metrics["mortgage_balance_quanta"][0] == usd_quanta(0.0)
    property_value_quanta = quanta_int(metrics["property_value_quanta"][1])
    mortgage_balance_quanta = quanta_int(metrics["mortgage_balance_quanta"][1])
    home_equity_quanta = quanta_int(metrics["home_equity_quanta"][1])
    liquid_net_worth_quanta = quanta_int(metrics["liquid_net_worth_quanta"][1])
    private_equity_value_quanta = quanta_int(metrics["private_equity_value_quanta"][1])
    bond_value_quanta = quanta_int(metrics["bond_value_quanta"][1])
    net_worth_quanta = quanta_int(metrics["net_worth_quanta"][1])

    assert property_value_quanta > 0
    assert mortgage_balance_quanta == int(usd_quanta(720_000.0))
    assert home_equity_quanta == property_value_quanta - mortgage_balance_quanta
    assert (
        net_worth_quanta
        == liquid_net_worth_quanta + home_equity_quanta + private_equity_value_quanta + bond_value_quanta
    )
    # Required-level-series should include the location's home-value series.
    assert HomeValueKey(location_id=LOCATION_A) in counting_model.sample_requests[0].required_level_series


def test_cash_property_purchase_omits_mortgage_payments(
    counting_model: CountingModel, augur_config: Config, make_product_service: MakeProductService
) -> None:
    config = _with_fixed_cash(augur_config, 1_200_000)
    product = make_product_service(counting_model, config=config)
    scenario = make_scenario_key(horizon_months=2, property_purchase=_cash_purchase())

    detail = product.rollout(rollout_request(scenario))

    [purchase] = [event for event in detail.rollout.events if event.kind == "property_purchase"]
    assert isinstance(purchase, PropertyPurchaseEvent)
    assert purchase.down_payment_quanta == usd_quanta(900_000.0)
    assert purchase.mortgage_principal_quanta == usd_quanta(0.0)
    [closing] = [event for event in detail.rollout.events if event.kind == "closing_cost_payment"]
    assert isinstance(closing, ClosingCostPaymentEvent)
    assert closing.amount_quanta == usd_quanta(900_000.0 * 0.015)
    assert [event for event in detail.rollout.events if event.kind == "mortgage_payment"] == []
    assert detail.rollout.monthly_metrics["mortgage_balance_quanta"][0] == usd_quanta(0.0)


def _property_expense_scenario(
    property_id: PropertyId,
    *,
    annual_insurance_pct: float = DEFAULT_ANNUAL_INSURANCE_PCT,
    annual_maintenance_pct: float = DEFAULT_ANNUAL_MAINTENANCE_PCT,
) -> ScenarioKey:
    return make_scenario_key(
        property_purchase=PropertyPurchase(
            property_id=property_id,
            financing=MortgageFinancing(term_months=360, down_payment_pct=20.0, annual_rate_pct=7.0),
            is_primary_residence=True,
        ),
        annual_insurance_pct=annual_insurance_pct,
        annual_maintenance_pct=annual_maintenance_pct,
    )


@pytest.mark.parametrize(
    ("property_id", "event_type", "monthly_usd"),
    [
        # location_b_property has hoa_monthly=150 in the public fixture.
        pytest.param(PropertyId("location_b_property"), HoaDuesPaymentEvent, 150.0, id="hoa"),
        # location_a_property is $900k. Default annual_insurance_pct=0.4 -> $300/mo at month 0.
        pytest.param(LOCATION_A_PROPERTY, HomeownersInsurancePaymentEvent, 300.0, id="insurance"),
        # Default annual_maintenance_pct=1.0 -> $750/mo at month 0.
        pytest.param(LOCATION_A_PROPERTY, PropertyMaintenancePaymentEvent, 750.0, id="maintenance"),
    ],
)
def test_property_purchase_pays_each_expense_at_its_base_amount(
    product: service.ProductService,
    counting_model: CountingModel,
    property_id: PropertyId,
    event_type: type[HoaDuesPaymentEvent | HomeownersInsurancePaymentEvent | PropertyMaintenancePaymentEvent],
    monthly_usd: float,
) -> None:
    detail = product.rollout(rollout_request(_property_expense_scenario(property_id)))

    payments = [event for event in detail.rollout.events if isinstance(event, event_type)]
    assert payments
    for payment in payments:
        # Inflation-indexed, so the realized amount drifts each month, but it must stay near base on a
        # short horizon.
        assert _usd_from_quanta(payment.amount_due_quanta) == pytest.approx(monthly_usd, rel=0.1)
        assert payment.amount_paid_quanta == payment.amount_due_quanta
        assert payment.shortfall_quanta == usd_quanta(0.0)
    assert InflationKey() in counting_model.sample_requests[0].required_level_series


@pytest.mark.parametrize(
    ("annual_insurance_pct", "annual_maintenance_pct", "event_type"),
    [
        # location_a_property has hoa_monthly=0 in the public fixture.
        pytest.param(
            DEFAULT_ANNUAL_INSURANCE_PCT, DEFAULT_ANNUAL_MAINTENANCE_PCT, HoaDuesPaymentEvent, id="no_monthly_hoa"
        ),
        pytest.param(0.0, DEFAULT_ANNUAL_MAINTENANCE_PCT, HomeownersInsurancePaymentEvent, id="zero_insurance_pct"),
        pytest.param(DEFAULT_ANNUAL_INSURANCE_PCT, 0.0, PropertyMaintenancePaymentEvent, id="zero_maintenance_pct"),
    ],
)
def test_property_purchase_omits_an_expense_that_is_zero(
    product: service.ProductService, annual_insurance_pct: float, annual_maintenance_pct: float, event_type: type
) -> None:
    scenario = _property_expense_scenario(
        LOCATION_A_PROPERTY, annual_insurance_pct=annual_insurance_pct, annual_maintenance_pct=annual_maintenance_pct
    )

    detail = product.rollout(rollout_request(scenario))

    assert [event for event in detail.rollout.events if isinstance(event, event_type)] == []


@pytest.mark.parametrize(
    ("primary", "fraction", "insurance", "maintenance"),
    [
        pytest.param(True, 0.0, 173.33, 433.33, id="owner"),
        pytest.param(False, 0.0, 173.33, 433.33, id="vacant"),
        pytest.param(True, 0.25, 182.00, 487.50, id="quarter"),
        pytest.param(True, 0.5, 190.67, 541.67, id="half"),
        pytest.param(False, 1.0, 208.00, 650.00, id="landlord"),
    ],
)
def test_build_situation_wires_property_expenses_to_payees(
    augur_config: Config, catalog: CatalogResponse, primary: bool, fraction: float, insurance: float, maintenance: float
) -> None:
    primary_agent_id = resolve_primary_agent_id(augur_config)
    scenario = make_scenario_key(
        horizon_months=12,
        property_purchase=PropertyPurchase(
            property_id=PropertyId("location_b_property"),
            financing=CashFinancing(),
            is_primary_residence=primary,
            initial_rental=RentalIncomePlan(full_property_monthly_rent=Decimal(3_100), fraction_rented=fraction)
            if fraction
            else None,
        ),
    )

    situation = _situation(scenario, augur_config, catalog, initial_cash=Decimal(600_000))

    expense_obligations = [
        obligation
        for obligation in situation.obligations
        if obligation.obligation_id in {"hoa_dues", "homeowners_insurance", "property_maintenance"}
    ]
    assert [obligation.obligation_id for obligation in expense_obligations] == [
        "hoa_dues",
        "homeowners_insurance",
        "property_maintenance",
    ]
    assert [
        (obligation.to_account.agent_id, obligation.to_account.account_id) for obligation in expense_obligations
    ] == [("hoa", "checking"), ("insurer", "checking"), ("maintenance_vendor", "checking")]
    assert all(obligation.from_account.agent_id == primary_agent_id for obligation in expense_obligations)
    assert all(obligation.property_id == "location_b_property" for obligation in expense_obligations)
    for obligation in expense_obligations:
        assert obligation.deductible_fraction_ppb == int(fraction * 1_000_000_000)
        assert obligation.deduction_category == ("ordinary" if fraction else None)
    expense_amounts: list[int] = []
    for obligation in expense_obligations:
        assert isinstance(obligation.amount_due, IndexedAmount)
        expense_amounts.append(obligation.amount_due.base_amount)
    assert expense_amounts == [quanta_int(usd_quanta(amount)) for amount in (150, insurance, maintenance)]
    assert {account.agent_id for account, _ in situation.accounts} >= {"hoa", "insurer", "maintenance_vendor"}


def test_property_purchase_rejects_unknown_property(product: service.ProductService) -> None:
    scenario = make_scenario_key(
        horizon_months=2,
        property_purchase=PropertyPurchase(
            property_id=PropertyId("ghost_property"), financing=CashFinancing(), is_primary_residence=True
        ),
    )

    with pytest.raises(ValueError, match="ghost_property"):
        product.rollout(rollout_request(scenario))


def test_primary_residence_mortgage_emits_mortgage_interest_deduction_policy(
    counting_model: CountingModel, augur_config: Config, make_product_service: MakeProductService
) -> None:
    """A mortgaged primary residence declares one mortgage interest deduction on each world;
    tax_accrual events surface a non-zero mortgage_interest_deduction."""
    config = _with_fixed_cash(augur_config, 400_000)
    product = make_product_service(counting_model, config=config)
    scenario = make_scenario_key(
        horizon_months=13,
        property_purchase=PropertyPurchase(
            property_id=LOCATION_A_PROPERTY,
            financing=MortgageFinancing(term_months=360, down_payment_pct=20.0, annual_rate_pct=7.0),
            is_primary_residence=True,
        ),
    )

    detail = product.rollout(rollout_request(scenario))

    accruals = [event for event in detail.rollout.events if event.kind == "tax_accrual"]
    federal_accrual = one(event for event in accruals if event.jurisdiction_id == "federal_us")
    assert int(federal_accrual.mortgage_interest_deduction_quanta) > 0
    assert federal_accrual.standard_deduction_quanta == usd_quanta(14_600.0)
    # MID on a $900k * 80% = $720k mortgage is comfortably above the standard deduction.
    assert int(federal_accrual.itemized_deduction_quanta) > int(federal_accrual.standard_deduction_quanta)


def test_secondary_residence_mortgage_omits_mortgage_interest_deduction(
    counting_model: CountingModel, augur_config: Config, make_product_service: MakeProductService
) -> None:
    """`is_primary_residence=False` should produce zero MID even with a mortgage."""
    config = _with_fixed_cash(augur_config, 400_000)
    product = make_product_service(counting_model, config=config)
    scenario = make_scenario_key(
        horizon_months=13,
        property_purchase=PropertyPurchase(
            property_id=LOCATION_A_PROPERTY,
            financing=MortgageFinancing(term_months=360, down_payment_pct=20.0, annual_rate_pct=7.0),
            is_primary_residence=False,
        ),
    )

    detail = product.rollout(rollout_request(scenario))

    federal_accrual = one(
        event
        for event in detail.rollout.events
        if event.kind == "tax_accrual" and event.jurisdiction_id == "federal_us"
    )
    assert federal_accrual.mortgage_interest_deduction_quanta == usd_quanta(0.0)
    assert federal_accrual.itemized_deduction_quanta == usd_quanta(0.0)
    assert federal_accrual.standard_deduction_quanta == usd_quanta(14_600.0)


if __name__ == "__main__":
    pytest_bazel.main()
