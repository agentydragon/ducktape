"""Test housing contracts in dollars and fractional rates, paid through checking accounts."""

from decimal import Decimal

from finance.augur.sim.fixed_point import rate_to_ppb
from finance.augur.sim.ids import CHECKING, AgentId, LiabilityId
from finance.augur.sim.money import USD
from finance.augur.sim.property import MortgageFinancing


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
