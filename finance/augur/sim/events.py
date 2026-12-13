"""Event log for the simulation.

Recorded financial events grouped by kind. Original rollout IDs accompany the
frames even when a trajectory has no events; an ID is not a selected array column.
"""

from __future__ import annotations

from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from enum import StrEnum
from typing import Any

import polars as pl

from finance.augur.frames import FrameSpec

TRANSFER_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "from_agent_id": pl.Utf8(),
        "from_account_id": pl.Utf8(),
        "to_agent_id": pl.Utf8(),
        "to_account_id": pl.Utf8(),
        "amount_quanta": pl.Int64(),
        # Tax classification: when set (e.g. "ordinary" for W-2 wages), the transfer
        # accrues to the recipient's income for that source in the open tax year.
        # Null for non-income transfers (e.g. expense payments).
        "income_category": pl.Utf8(),
    }
)

# `TaxAccrual` records a year-end tax computation: a single
# year's ordinary income for one agent under one jurisdiction has
# been bracket-walked, and the resulting tax `amount_quanta` is now
# owed. `TaxAuthority.close_month` appends a row to `accounting.tax_liabilities` and
# resets the agent's tax-year facts for the next year.
TAX_ACCRUAL_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "jurisdiction_id": pl.Utf8(),
        "tax_year_end_month": pl.Int64(),
        "amount_quanta": pl.Int64(),
    }
)

# The inputs and component tax amounts behind each `TaxAccrual` row.
TAX_BREAKDOWN_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "jurisdiction_id": pl.Utf8(),
        "tax_year_end_month": pl.Int64(),
        "ordinary_income_quanta": pl.Int64(),
        "ltcg_quanta": pl.Int64(),
        "stcg_quanta": pl.Int64(),
        "standard_deduction_quanta": pl.Int64(),
        # MID under this jurisdiction's principal cap, summed across the profile's qualifying
        # mortgages. Zero when no MortgageInterestDeduction applies (e.g. cash buy, owner
        # doesn't live in the property, or jurisdiction excluded from the policy's cap map).
        "mortgage_interest_deduction_quanta": pl.Int64(),
        # Federal SALT deduction allowed this year: property tax paid this calendar year + state
        # income tax accrued this year for the profile's non-federal jurisdictions, capped per
        # the federal SALT schedule. Zero on state-jurisdiction links (SALT is a federal-only
        # Schedule A concept) and on federal links with no SALT deduction declared.
        "salt_deduction_quanta": pl.Int64(),
        # Itemized deductions before comparing against the standard: MID plus, federally, SALT, and
        # in a jurisdiction that itemizes real property tax without a cap, the owner's ad-valorem
        # tax paid.
        "itemized_deduction_quanta": pl.Int64(),
        "ordinary_taxable_quanta": pl.Int64(),
        "capital_gain_taxable_quanta": pl.Int64(),
        "ordinary_tax_quanta": pl.Int64(),
        "capital_gain_tax_quanta": pl.Int64(),
        # Additional taxes over a threshold, included in `total_tax_quanta`; zero where the
        # jurisdiction levies none.
        "net_investment_income_tax_quanta": pl.Int64(),
        "taxable_income_surtax_quanta": pl.Int64(),
        "total_tax_quanta": pl.Int64(),
    }
)

# A `TaxSettlementOutcome`: paid tax dollars applied against already-accrued liabilities for an
# agent and tax year. Cash still moves through `transfers`; this frame is the liability-side settlement.
TAX_SETTLEMENT_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "tax_year_end_month": pl.Int64(),
        "amount_quanta": pl.Int64(),
    }
)

OBLIGATION_ACCRUAL_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "obligation_id": pl.Utf8(),
        "obligation_type": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "from_account_id": pl.Utf8(),
        "to_agent_id": pl.Utf8(),
        "to_account_id": pl.Utf8(),
        "amount_due_quanta": pl.Int64(),
    }
)

OBLIGATION_SETTLEMENT_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "obligation_id": pl.Utf8(),
        "obligation_type": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "from_account_id": pl.Utf8(),
        "amount_due_quanta": pl.Int64(),
        "amount_paid_quanta": pl.Int64(),
        "shortfall_quanta": pl.Int64(),
    }
)

PROPERTY_PURCHASE_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "property_id": pl.Utf8(),
        "market": pl.Utf8(),
        "buyer_agent_id": pl.Utf8(),
        "purchase_price_quanta": pl.Int64(),
        "closing_cost_quanta": pl.Int64(),
        "transfer_tax_quanta": pl.Int64(),
        "adjusted_basis_quanta": pl.Int64(),
        "stake_contribution_quanta": pl.Int64(),
        "equity_ledger_quanta": pl.Int64(),
    }
)

MORTGAGE_ORIGINATION_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "liability_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "payment_account_id": pl.Utf8(),
        "counterparty_agent_id": pl.Utf8(),
        "counterparty_account_id": pl.Utf8(),
        "property_id": pl.Utf8(),
        "principal_quanta": pl.Int64(),
        "annual_interest_rate": pl.Float64(),
        "term_months": pl.Int64(),
        "monthly_payment_quanta": pl.Int64(),
    }
)

MORTGAGE_PAYMENT_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "liability_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "counterparty_agent_id": pl.Utf8(),
        "property_id": pl.Utf8(),
        "from_account_id": pl.Utf8(),
        "to_account_id": pl.Utf8(),
        "interest_quanta": pl.Int64(),
        "principal_quanta": pl.Int64(),
        "total_payment_quanta": pl.Int64(),
    }
)

# The obligations a rollout failed to pay in full (`ObligationOutcome.failure_active`). A failed
# rollout stays failed; its actual stopped book is retained and later months are unobserved.
ROLLOUT_FAILURE_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "obligation_id": pl.Utf8(),
        "obligation_type": pl.Utf8(),
        "amount_due_quanta": pl.Int64(),
        "amount_paid_quanta": pl.Int64(),
        "shortfall_quanta": pl.Int64(),
    }
)

# One row per lot a `Sell` consumed from, in part or whole (`holdings.Disposition`); `cause_id` groups
# the rows of one sale. The LTCG/STCG holding period is `month_index - purchase_month_index`.
LOT_DISPOSITION_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "source_account_id": pl.Utf8(),
        "asset_id": pl.Utf8(),
        "lot_id": pl.Utf8(),
        "purchase_month_index": pl.Int64(),
        "units_sold": pl.Float64(),
        "cost_basis_consumed_quanta": pl.Int64(),
        "proceeds_quanta": pl.Int64(),
        "realized_gain_quanta": pl.Int64(),
        "proceeds_account_id": pl.Utf8(),
    }
)


class TlhOperation(StrEnum):
    CONTRIBUTION = "contribution"
    REDEMPTION = "redemption"
    MODELED_REALIZATION = "modeled_realization"
    DISTRIBUTION = "distribution"


# Signed settled amounts, with no public-security units or constituent lot identity.
TLH_FINANCIAL_EFFECT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "portfolio_id": pl.Utf8(),
        "agent_id": pl.Utf8(),
        "account_id": pl.Utf8(),
        "cash_account_id": pl.Utf8(),
        "operation": pl.Enum(TlhOperation),
        "cash_amount_quanta": pl.Int64(),
        "short_term_gain_quanta": pl.Int64(),
        "long_term_gain_quanta": pl.Int64(),
        "basis_change_quanta": pl.Int64(),
        "income_quanta": pl.Int64(),
    }
)


SET_RENTED_FRACTION_EVENT_SCHEMA = pl.Schema(
    {"rollout_id": pl.Int64(), "month_index": pl.Int64(), "property_id": pl.Utf8(), "rented_fraction": pl.Float64()}
)

SET_PRIMARY_RESIDENCE_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "agent_id": pl.Utf8(),
        "property_id": pl.Utf8(),
        "is_primary_residence": pl.Boolean(),
    }
)

CAPITAL_IMPROVEMENT_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "property_id": pl.Utf8(),
        "amount_quanta": pl.Int64(),
        "description": pl.Utf8(),
    }
)

PROPERTY_SALE_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "property_id": pl.Utf8(),
        "gross_proceeds_quanta": pl.Int64(),
        "commission_quanta": pl.Int64(),
        "escrow_title_quanta": pl.Int64(),
        "transfer_tax_quanta": pl.Int64(),
        "mortgage_payoff_quanta": pl.Int64(),
        "net_cash_to_owner_quanta": pl.Int64(),
        "realized_gain_quanta": pl.Int64(),
        "depreciation_recapture_quanta": pl.Int64(),
        "section_121_exclusion_quanta": pl.Int64(),
        "long_term_capital_gain_quanta": pl.Int64(),
    }
)

PRIVATE_EQUITY_EVENT_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "issuer_id": pl.Utf8(),
        "asset_id": pl.Utf8(),
        "event_kind": pl.Utf8(),
        "regime": pl.Utf8(),
        "mark_quanta": pl.Int64(),
        "sale_capacity_fraction": pl.Float64(),
        "eligible_fraction": pl.Float64(),
        "forced_sale_fraction": pl.Float64(),
        "liquidity_blocked": pl.Boolean(),
        "forced_recovery_cashout_quanta": pl.Int64(),
    }
)

PRIVATE_EQUITY_OPPORTUNITY_SCHEMA = pl.Schema(
    {
        "rollout_id": pl.Int64(),
        "month_index": pl.Int64(),
        "cause_id": pl.Utf8(),
        "issuer_id": pl.Utf8(),
        "asset_id": pl.Utf8(),
        "event_kind": pl.Utf8(),
        "regime": pl.Utf8(),
        "outcome": pl.Utf8(),
        "mark_quanta": pl.Int64(),
        "sale_capacity_fraction": pl.Float64(),
        "eligible_fraction": pl.Float64(),
        "liquidity_blocked": pl.Boolean(),
        "floor_quanta": pl.Int64(),
        "liquid_net_worth_quanta": pl.Int64(),
        "shortfall_quanta": pl.Int64(),
        "units_held": pl.Float64(),
        "sellable_units": pl.Float64(),
        "target_units": pl.Float64(),
        "proceeds_quanta": pl.Int64(),
    }
)


@dataclass(frozen=True)
class _EventFrames[T]:
    """Named event relations, shared by the schema catalog and each recorded log."""

    transfers: T
    lot_dispositions: T
    tlh_financial_effects: T
    tax_accruals: T
    tax_breakdowns: T
    tax_settlements: T
    obligation_accruals: T
    obligation_settlements: T
    property_purchases: T
    mortgage_originations: T
    mortgage_payments: T
    rollout_failures: T
    set_rented_fraction_events: T
    set_primary_residence_events: T
    capital_improvement_events: T
    property_sale_events: T
    private_equity_events: T
    private_equity_opportunities: T


EVENT_FRAME_SPECS = (
    FrameSpec("transfers", TRANSFER_EVENT_SCHEMA),
    FrameSpec("lot_dispositions", LOT_DISPOSITION_EVENT_SCHEMA),
    FrameSpec("tlh_financial_effects", TLH_FINANCIAL_EFFECT_SCHEMA),
    FrameSpec("tax_accruals", TAX_ACCRUAL_EVENT_SCHEMA),
    FrameSpec("tax_breakdowns", TAX_BREAKDOWN_EVENT_SCHEMA),
    FrameSpec("tax_settlements", TAX_SETTLEMENT_EVENT_SCHEMA),
    FrameSpec("obligation_accruals", OBLIGATION_ACCRUAL_EVENT_SCHEMA),
    FrameSpec("obligation_settlements", OBLIGATION_SETTLEMENT_EVENT_SCHEMA),
    FrameSpec("property_purchases", PROPERTY_PURCHASE_EVENT_SCHEMA),
    FrameSpec("mortgage_originations", MORTGAGE_ORIGINATION_EVENT_SCHEMA),
    FrameSpec("mortgage_payments", MORTGAGE_PAYMENT_EVENT_SCHEMA),
    FrameSpec("rollout_failures", ROLLOUT_FAILURE_EVENT_SCHEMA),
    FrameSpec("set_rented_fraction_events", SET_RENTED_FRACTION_EVENT_SCHEMA),
    FrameSpec("set_primary_residence_events", SET_PRIMARY_RESIDENCE_EVENT_SCHEMA),
    FrameSpec("capital_improvement_events", CAPITAL_IMPROVEMENT_EVENT_SCHEMA),
    FrameSpec("property_sale_events", PROPERTY_SALE_EVENT_SCHEMA),
    FrameSpec("private_equity_events", PRIVATE_EQUITY_EVENT_SCHEMA),
    FrameSpec("private_equity_opportunities", PRIVATE_EQUITY_OPPORTUNITY_SCHEMA),
)
EVENT_FRAMES = _EventFrames[FrameSpec](**{spec.name: spec for spec in EVENT_FRAME_SPECS})


@dataclass(frozen=True)
class EventLog(_EventFrames[pl.DataFrame]):
    """Events and their owning original paths, including eventless trajectories."""

    rollout_ids: tuple[int, ...]

    def __hash__(self) -> int:
        raise TypeError("EventLog contains unhashable dataframe values")

    def __eq__(self, other: object) -> bool:
        if not isinstance(other, EventLog):
            return NotImplemented
        return self.rollout_ids == other.rollout_ids and all(
            self.frame(spec).equals(other.frame(spec)) for spec in EVENT_FRAME_SPECS
        )

    @classmethod
    def from_frames(cls, frames: Mapping[str, pl.DataFrame], *, rollout_ids: Sequence[int]) -> EventLog:
        ids = tuple(rollout_ids)
        declared = set(ids)
        if len(declared) != len(ids) or any(id_ < 0 for id_ in ids):
            raise ValueError("event rollout IDs must be unique and nonnegative")
        unknown = set(frames) - {spec.name for spec in EVENT_FRAME_SPECS}
        if unknown:
            unknown_list = ", ".join(sorted(unknown))
            msg = f"Unknown event frame(s): {unknown_list}"
            raise ValueError(msg)
        by_name = {
            spec.name: spec.normalize(frames[spec.name]) if spec.name in frames else spec.empty()
            for spec in EVENT_FRAME_SPECS
        }
        for name, frame in by_name.items():
            actual = frame.get_column("rollout_id")
            if actual.null_count() or set(actual) - declared:
                raise ValueError(f"event frame {name!r} contains an undeclared rollout ID")
        return cls(rollout_ids=ids, **by_name)

    @classmethod
    def from_serialized(cls, frames: Mapping[str, list[dict[str, Any]]], *, rollout_ids: Sequence[int]) -> EventLog:
        """Strict frame/column decoding at the result serialization boundary."""
        expected = {spec.name for spec in EVENT_FRAME_SPECS}
        if set(frames) != expected:
            raise ValueError(
                f"serialized event frames added {sorted(set(frames) - expected)} "
                f"and omitted {sorted(expected - set(frames))}"
            )
        return cls.from_frames(
            {spec.name: _decode_frame(spec, frames[spec.name]) for spec in EVENT_FRAME_SPECS}, rollout_ids=rollout_ids
        )

    @classmethod
    def concat(cls, logs: Iterable[EventLog]) -> EventLog:
        logs_tuple = tuple(logs)
        return cls.from_frames(
            {spec.name: spec.concat(log.frame(spec) for log in logs_tuple) for spec in EVENT_FRAME_SPECS},
            rollout_ids=tuple(dict.fromkeys(id_ for log in logs_tuple for id_ in log.rollout_ids)),
        )

    def at_month(self, month: int) -> EventLog:
        return self.from_frames(
            {spec.name: self.frame(spec).filter(pl.col("month_index") == month) for spec in EVENT_FRAME_SPECS},
            rollout_ids=self.rollout_ids,
        )

    def frame(self, spec: FrameSpec) -> pl.DataFrame:
        # The catalog constructor checks every spec name against the same required fields.
        frame = vars(self)[spec.name]
        if not isinstance(frame, pl.DataFrame):
            raise KeyError(spec.name)
        return frame


def _decode_frame(spec: FrameSpec, rows: list[dict[str, Any]]) -> pl.DataFrame:
    # Polars otherwise silently ignores extra columns or fills omitted columns with nulls.
    if not rows:
        return spec.empty()
    declared = set(spec.schema.names())
    for row in rows:
        present = set(row)
        if present != declared:
            raise ValueError(
                f"event frame {spec.name!r}: serialized row added {sorted(present - declared)} "
                f"and omitted {sorted(declared - present)}"
            )
    return pl.DataFrame(rows, schema=spec.schema)
