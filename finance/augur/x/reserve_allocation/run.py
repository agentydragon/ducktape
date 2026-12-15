"""Replay an annual spending and allocation policy on paired market histories."""

import argparse
import hashlib
import json
from collections.abc import Mapping
from fractions import Fraction
from pathlib import Path
from typing import Annotated, Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from finance.augur.policy.sleeves import quoted_value, sale_lots
from finance.augur.sim.actions import Action, Buy, Consume, Sell, Transfer
from finance.augur.sim.agent import EconomicAgent
from finance.augur.sim.books import AccountRef
from finance.augur.sim.fixed_point import quantity_for_value
from finance.augur.sim.ids import AssetId, LotId
from finance.augur.sim.market_path import INFLATION
from finance.augur.sim.observations import Observation
from finance.augur.study.guyton_klinger.panel import Sleeve, load_panel
from finance.augur.study.guyton_klinger.paths import (
    BROKERAGE,
    CHECKING,
    CURRENCY,
    MONTHS_PER_YEAR,
    RETIREE,
    WORLD,
    AnnualWindows,
    annual_windows,
    compose_world,
    eligible_start_years,
)

BPS = 10_000
QUANTA_PER_DOLLAR = int(1 / CURRENCY.quantum)
MODEL_ID = "paired_annual_replay_with_post_withdrawal_rebalancing"
BasisPoints = Annotated[int, Field(ge=0, le=BPS)]


class Allocation(BaseModel):
    model_config = ConfigDict(extra="forbid", strict=True)

    name: Annotated[str, Field(min_length=1)]
    stock_bps: BasisPoints
    bond_bps: BasisPoints
    bill_bps: BasisPoints

    def weights(self) -> dict[Sleeve, int]:
        return {Sleeve.EQUITY: self.stock_bps, Sleeve.BONDS: self.bond_bps, Sleeve.CASH: self.bill_bps}

    @model_validator(mode="after")
    def validate_weights(self) -> Self:
        if sum(self.weights().values()) != BPS:
            raise ValueError("allocation weights must sum to 10,000 basis points")
        return self


class Config(BaseModel):
    model_config = ConfigDict(extra="forbid", strict=True)

    years: Annotated[int, Field(gt=0)]
    annual_spending_usd: Annotated[int, Field(gt=0)]
    protected_spending_usd: Annotated[int, Field(gt=0)]
    initial_gross_draw_bps: Annotated[int, Field(gt=0, le=BPS)]
    spending_guardrail_bps: Annotated[int, Field(gt=0, le=BPS)]
    withdrawal_tax_bps: Annotated[int, Field(ge=0, lt=BPS)]
    allocations: Annotated[list[Allocation], Field(min_length=1)]
    panel_source: Annotated[str, Field(min_length=1)]

    @model_validator(mode="after")
    def validate_policy(self) -> Self:
        if self.protected_spending_usd > self.annual_spending_usd:
            raise ValueError("protected spending must not exceed target spending")
        if len({allocation.name for allocation in self.allocations}) != len(self.allocations):
            raise ValueError("allocation names must be unique")
        return self

    @property
    def starting_wealth(self) -> int:
        return (
            self.annual_spending_usd
            * QUANTA_PER_DOLLAR
            * BPS
            * BPS
            // ((BPS - self.withdrawal_tax_bps) * self.initial_gross_draw_bps)
        )


RETIREE_CHECKING = AccountRef(agent_id=RETIREE, account_id=CHECKING)
WORLD_CHECKING = AccountRef(agent_id=WORLD, account_id=CHECKING)


class ReserveHousehold(EconomicAgent):
    """Review once a year, fund spending, then restore the target sleeve weights."""

    def __init__(self, config: Config, weights: Mapping[Sleeve, int]) -> None:
        super().__init__(RETIREE)
        self.config = config
        self.weights = weights
        self.spending_target = 0
        self.spending_floor = 0
        self.spending_intent = 0

    def decide(self, observation: Observation) -> list[Action]:
        if observation.month % MONTHS_PER_YEAR:
            return []
        if observation.cpi is None:
            raise ValueError("the allocation replay requires a CPI path")
        current_cpi, base_cpi = observation.cpi
        policy = self.config
        self.spending_target = policy.annual_spending_usd * QUANTA_PER_DOLLAR * current_cpi // base_cpi
        self.spending_floor = policy.protected_spending_usd * QUANTA_PER_DOLLAR * current_cpi // base_cpi
        wealth = observation.cash + observation.public_holdings
        keep_bps = BPS - policy.withdrawal_tax_bps
        spending_cap = wealth * policy.spending_guardrail_bps * keep_bps // (BPS * BPS)
        self.spending_intent = max(self.spending_floor, min(self.spending_target, spending_cap))
        gross_needed = (self.spending_intent * BPS + keep_bps - 1) // keep_bps
        post_withdrawal = max(0, wealth - gross_needed)
        targets = {sleeve: post_withdrawal * self.weights[sleeve] // BPS for sleeve in Sleeve}
        marked = dict.fromkeys(Sleeve, 0)
        sales: list[Action] = []
        proceeds = observation.cash
        prefix = f"annual-review-{observation.month}"
        for sleeve in Sleeve:
            asset = AssetId(sleeve)
            lots = sorted(
                (lot for lot in observation.public_positions if lot.asset_id == asset),
                key=lambda lot: (lot.purchase_month, lot.lot_id),
            )
            value = sum(lot.value for lot in lots)
            to_sell = max(0, value - targets[sleeve])
            selected, raised = sale_lots(lots, to_sell, full_exit=targets[sleeve] == 0)
            if selected:
                sales.append(
                    Sell(
                        cause_id=f"{prefix}-sell-{sleeve}",
                        agent_id=RETIREE,
                        proceeds_account_id=CHECKING,
                        asset_id=asset,
                        lots=tuple(selected),
                    )
                )
            marked[sleeve] = max(0, value - raised)
            proceeds += raised

        gross = min(gross_needed, proceeds)
        spending = min(self.spending_intent, gross * keep_bps // BPS)
        tax = gross - spending
        actions = sales
        if spending:
            actions.append(
                Consume(
                    cause_id=f"{prefix}-spend",
                    request_id=0,
                    component_id="living",
                    from_account=RETIREE_CHECKING,
                    to_account=WORLD_CHECKING,
                    amount=spending,
                )
            )
        if tax:
            actions.append(
                Transfer(cause_id=f"{prefix}-tax", from_account=RETIREE_CHECKING, to_account=WORLD_CHECKING, amount=tax)
            )
        cash = proceeds - gross
        for pool in observation.holding_pools:
            sleeve = Sleeve(pool.asset_id)
            purchase = min(cash, max(0, targets[sleeve] - marked[sleeve]))
            units = quantity_for_value(purchase, pool.price, pool.quantity_scale, round_up=False)
            if not units:
                continue
            cash -= quoted_value(units, pool.price, pool.quantity_scale)
            actions.append(
                Buy(
                    cause_id=f"{prefix}-buy-{sleeve}",
                    agent_id=RETIREE,
                    cash_account_id=CHECKING,
                    holding_account_id=BROKERAGE,
                    asset_id=pool.asset_id,
                    lot_id=LotId(f"{prefix}-{sleeve}"),
                    quantity_scale=pool.quantity_scale,
                    units=units,
                )
            )
        return actions


class Year(BaseModel):
    """Spending and ending assets measured in start-of-path USD cents."""

    ending_assets: int
    spending_paid: int
    planned_cut: int
    protected_shortfall: int


class PathResult(BaseModel):
    start_year: int
    years: list[Year]


def run_path(config: Config, allocation: Allocation, windows: AnnualWindows, rollout_id: int) -> PathResult:
    weights = allocation.weights()
    wealth = config.starting_wealth * CURRENCY.quantum
    world = compose_world(windows, rollout_id, wealth=wealth, weights=weights)
    household = ReserveHousehold(config, weights)
    world.track(household)
    world.start()
    cpi = next(series for series in windows.series if series.series_id == INFLATION)
    offset = rollout_id * cpi.snapshots
    base_cpi = cpi.values[offset]
    years = []
    paid = 0
    while not world.finished:
        month = world.month
        world.step()
        if world.stop is not None:
            raise RuntimeError(f"unexpected action rejection in rollout {rollout_id} month {month}: {world.stop}")
        if month % MONTHS_PER_YEAR == 0:
            # This world has one payer and the household emits only one consumption payment.
            paid = sum(payment.receipt.amount_paid for payment in world.payments)
        if world.month % MONTHS_PER_YEAR == 0:
            cash = world.accounting.ledger.balance(RETIREE_CHECKING)
            assets = cash + world.holding_value(RETIREE, world.mark_month)
            cents_per_quantum = Fraction(base_cpi * 100, QUANTA_PER_DOLLAR)
            review_cpi = cpi.values[offset + world.month - MONTHS_PER_YEAR]
            end_cpi = cpi.values[offset + world.mark_month]
            years.append(
                Year(
                    ending_assets=round(assets * cents_per_quantum / end_cpi),
                    spending_paid=round(paid * cents_per_quantum / review_cpi),
                    planned_cut=round(
                        (household.spending_target - household.spending_intent) * cents_per_quantum / review_cpi
                    ),
                    protected_shortfall=round(max(0, household.spending_floor - paid) * cents_per_quantum / review_cpi),
                )
            )
    return PathResult(start_year=windows.start_years[rollout_id], years=years)


def run(config: Config, panel_path: Path, output_dir: Path) -> None:
    panel = load_panel(panel_path)
    start_years = eligible_start_years(panel, config.years)
    windows = annual_windows(panel, start_years=start_years, years=config.years, tax_law=None)
    cases = [
        {
            "allocation": allocation.model_dump(),
            "paths": [
                run_path(config, allocation, windows, rollout_id).model_dump() for rollout_id in range(len(start_years))
            ],
        }
        for allocation in config.allocations
    ]
    output_dir.mkdir(parents=True, exist_ok=False)
    (output_dir / "trajectories.json").write_text(
        json.dumps(
            {
                "model_id": MODEL_ID,
                "config": config.model_dump(),
                "panel_sha256": hashlib.sha256(panel_path.read_bytes()).hexdigest(),
                "panel_first_year": panel.first_year,
                "panel_last_year": panel.years[-1],
                "units": "start-of-path USD cents",
                "paths_dependence": "overlapping historical windows; descriptive cases, no inferred probabilities",
                "cases": cases,
            },
            indent=2,
        )
        + "\n"
    )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--panel", type=Path, required=True, help="Guyton-Klinger annual panel CSV")
    parser.add_argument("--output-dir", type=Path, required=True, help="New directory for trajectories.json")
    args = parser.parse_args()
    run(Config.model_validate_json(args.config.read_bytes()), args.panel, args.output_dir)


if __name__ == "__main__":
    main()
