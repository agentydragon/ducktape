"""Synthetic net worth history with a missing day."""

from datetime import UTC, date, datetime, time, timedelta

from finance.plaid.spend.net_worth import NetWorthDay, NetWorthHistory, NetWorthTotals

# Assets and debt in dollars, then each account's change since the day before.
_FIRST_DAY = ((172000, 15000), None)
_UNCHANGED_DAY = ((172000, 15000), (0, 0, 0))
_DAYS: list[tuple[tuple[int, int] | None, tuple[int, int, int] | None]] = [
    _FIRST_DAY,
    *[_UNCHANGED_DAY] * 28,
    ((175000, 18000), (3500, -500, -3000)),
    ((173000, 15000), (-1500, -500, 3000)),
    (None, None),
    ((189000, 12500), None),
    ((192000, 12000), (3500, -500, 500)),
]


def _day(day: date, balances: tuple[int, int] | None, account_changes: tuple[int, int, int] | None) -> NetWorthDay:
    totals = None
    if balances is not None:
        assets, debt = balances
        totals = NetWorthTotals(
            assets_minor_units=assets * 100,
            debt_minor_units=debt * 100,
            net_minor_units=(assets - debt) * 100,
            observed_from=datetime.combine(day, time(1, 10), UTC),
            observed_through=datetime.combine(day, time(1, 25), UTC),
        )
    return NetWorthDay(
        date=day,
        totals=totals,
        account_changes_minor_units=[change * 100 for change in account_changes] if account_changes else None,
    )


def history() -> NetWorthHistory:
    return NetWorthHistory(
        account_labels=["Example Brokerage", "Example Bank", "Example Credit Card"],
        days=[
            _day(date(2026, 9, 10) + timedelta(days=index), balances, changes)
            for index, (balances, changes) in enumerate(_DAYS)
        ],
    )
