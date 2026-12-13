"""Test housing contracts in dollars and fractional rates, paid through checking accounts."""

from decimal import Decimal

from finance.augur.model.series import LocationId
from finance.augur.sim.fixed_point import rate_to_ppb
from finance.augur.sim.ids import CHECKING, AgentId, LiabilityId, PropertyId
from finance.augur.sim.money import USD
from finance.augur.sim.property import MortgageFinancing, Parcel, ScheduledPurchase


def financing(
    liability_id: LiabilityId,
    lender: AgentId,
    *,
    principal: Decimal | int,
    annual_rate: Decimal | int = Decimal("0.06"),
    term_months: int = 360,
) -> MortgageFinancing:
    return MortgageFinancing(
        liability_id=liability_id,
        lender_agent_id=lender,
        lender_account_id=CHECKING,
        principal=USD.quanta(principal),
        annual_interest_rate_ppb=rate_to_ppb(annual_rate),
        term_months=term_months,
    )


def purchase(
    cause_id: str,
    property_id: PropertyId,
    *,
    parcel: Parcel,
    market: LocationId,
    buyer: AgentId,
    seller: AgentId,
    price: Decimal | int,
    month: int = 0,
    closing: Decimal | int = 0,
    rented_fraction: Decimal | int = 0,
    land_value_fraction: Decimal | int = Decimal("0.20"),
    mortgage: MortgageFinancing | None = None,
) -> ScheduledPurchase:
    """The buyer pays the portion of the price the mortgage does not cover, plus closing costs."""
    amount = USD.quanta(price)
    financed = 0 if mortgage is None else mortgage.principal
    return ScheduledPurchase(
        month=month,
        cause_id=cause_id,
        property_id=property_id,
        parcel=parcel,
        market=market,
        buyer_agent_id=buyer,
        buyer_account_id=CHECKING,
        seller_agent_id=seller,
        seller_account_id=CHECKING,
        purchase_price=amount,
        down_payment=amount - financed,
        buyer_closing_cost=USD.quanta(closing),
        rented_fraction_ppb=rate_to_ppb(rented_fraction),
        land_value_fraction_ppb=rate_to_ppb(land_value_fraction),
        mortgage=mortgage,
    )
