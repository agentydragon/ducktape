# Python financial execution

Augur has one canonical Python financial world, implemented in
[../world.py](../world.py). The common action session and a tracked household on `World.step()`
share that world; they retain their explicit policy and timing differences.
There is no native extension, backend selector, or alternate financial evaluator.

## Responsibilities

- [../money.py](../money.py) implements checked integer money, quantity arithmetic, and exact
  half-away-from-zero rounding. [../ledger.py](../ledger.py) owns balanced postings.
- [../accounting.py](../accounting.py), [../holdings.py](../holdings.py), [../payments.py](../payments.py), and [../claims.py](../claims.py) own
  income recording, lot basis, trade/payment settlement, and due claims.
- [../tax_year.py](../tax_year.py) holds each taxpayer's annual facts; [../tax_authority.py](../tax_authority.py) closes
  the year under the supplied rules ([../tax.py](../tax.py)), records liabilities, and resets
  annual state to its carryover.
- [../held_bonds.py](../held_bonds.py), [../property.py](../property.py), and [../private_equity.py](../private_equity.py) own contract
  cashflows and lifecycle mechanics.
- [../tlh.py](../tlh.py) owns private TLH cohorts and basis; [../mortgage.py](../mortgage.py) owns servicing
  state. Outstanding mortgage principal has one authority: the ledger.
- [../capture.py](../capture.py), [../books.py](../books.py), [../results.py](../results.py), and [../events.py](../events.py) project
  recorded financial facts, not a replayed or independently computed book.

## Preserved invariants

Every posted journal entry balances. Validation precedes compound mutation;
rejected investor requests do not partly change lots, cash, tax facts, or
component state. Earlier successful actions survive a later rejected action.
Lot disposals conserve units and consume exact residual basis at final liquidation.

Actor observations are account-scoped and use only the current mark. Independent
rollouts do not share mutable financial state. Stopped paths retain their actual
last observed books without reading future prices or receiving later actions.
Capture cannot execute an additional financial step.

The common action session accepts caller-ordered economic requests and stops a
path on rejection or unpaid due claims; a tracked household on `World.step()` does
the same one month at a time. Neither interface silently gains housing/PE or
multi-taxpayer capabilities beyond what a world declares.

## Evidence and entrypoints

Financial acceptance suites live beside the code in [../](../), over shared cases in
[../testing/](../testing/). Product and
experiment callers use the same Python world.

Use [../session.py](../session.py) for ordinary batch actions, a tracked `EconomicAgent` on
`World.step()` for a household that decides each month.
See [money_representation.md](money_representation.md) and [../../product/docs/metrics.md](../../product/docs/metrics.md).
