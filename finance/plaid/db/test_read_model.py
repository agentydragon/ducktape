from __future__ import annotations

from collections.abc import Awaitable, Callable, Sequence
from datetime import UTC, datetime, timedelta
from decimal import Decimal

import pytest
import pytest_bazel
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from finance.plaid.db.link_store import ApiEvent, PlaidLinkStorage
from finance.plaid.db.read_model import read_current_cash_balances, read_current_holdings
from finance.plaid.db.testing import ensure_test_sync_run, record_holdings_event
from finance.plaid.payloads import PlaidAccount, PlaidBalance, PlaidHolding, PlaidSecurity


def _deposit(account_id: str, *, current: str, available: str, currency: str = "USD") -> PlaidAccount:
    return PlaidAccount(
        account_id=account_id,
        name=account_id.title(),
        type="depository",
        balances=PlaidBalance(current=Decimal(current), available=Decimal(available), iso_currency_code=currency),
    )


async def test_read_current_cash_balances_returns_latest_selected_usd_snapshot(
    storage: PlaidLinkStorage,
    add_link: Callable[[str], Awaitable[None]],
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await add_link("item-cash")
    await storage.apply_accounts(
        run_id=await ensure_test_sync_run(storage, item_id="item-cash"),
        item_id="item-cash",
        accounts=[
            _deposit("checking", available="100.0", current="110.0"),
            _deposit("detached", available="3.0", current="4.0"),
            _deposit("cad", available="1.0", current="2.0"),
        ],
        captured_at=datetime(2026, 5, 31, 12, 0, tzinfo=UTC),
    )
    # The latest snapshot determines the currency. Never fall back to an older USD balance.
    await storage.apply_accounts(
        run_id=await ensure_test_sync_run(storage, item_id="item-cash"),
        item_id="item-cash",
        accounts=[
            _deposit("checking", available="150.0", current="9007199254740993.01"),
            _deposit("cad", available="5.0", current="6.0", currency="CAD"),
            _deposit("unselected", available="7.0", current="8.0"),
        ],
        captured_at=datetime(2026, 6, 1, 12, 0, tzinfo=UTC),
    )

    selected = ("checking", "cad", "detached", "missing")
    balances = await read_current_cash_balances(session_factory=session_factory, account_ids=selected)
    assert [balance.account_id for balance in balances] == ["checking"]
    assert balances[0].current == Decimal("9007199254740993.01")
    assert balances[0].available == Decimal("150.0")
    assert balances[0].institution_name == "Investment Test"

    cad = await read_current_cash_balances(
        session_factory=session_factory, account_ids=selected, iso_currency_code="CAD"
    )
    assert [(balance.account_id, balance.current) for balance in cad] == [("cad", Decimal("6.0"))]


def _brokerage(current: str) -> PlaidAccount:
    return PlaidAccount(
        account_id="brokerage",
        name="Brokerage",
        type="investment",
        balances=PlaidBalance(current=Decimal(current), iso_currency_code="USD"),
    )


@pytest.fixture
async def brokerage(storage: PlaidLinkStorage, add_link: Callable[[str], Awaitable[None]]) -> PlaidLinkStorage:
    await add_link("item-investments")
    await storage.apply_accounts(
        run_id=await ensure_test_sync_run(storage, item_id="item-investments"),
        item_id="item-investments",
        accounts=[_brokerage("1000.0")],
        captured_at=datetime(2026, 5, 31, 12, 0, tzinfo=UTC),
    )
    return storage


async def _capture_holdings(
    storage: PlaidLinkStorage,
    *,
    accounts: Sequence[PlaidAccount],
    securities: Sequence[PlaidSecurity],
    holdings: Sequence[PlaidHolding],
    captured_at: datetime,
) -> None:
    api_event_id = await record_holdings_event(storage, "item-investments")
    await storage.apply_holdings(
        run_id=await ensure_test_sync_run(storage, item_id="item-investments"),
        item_id="item-investments",
        securities=securities,
        holdings=holdings,
        accounts=accounts,
        api_event_id=api_event_id,
        captured_at=captured_at,
    )


async def test_read_current_holdings_returns_latest_selected_usd_holdings(
    brokerage: PlaidLinkStorage, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    voo = PlaidSecurity(security_id="sec-voo", name="Vanguard 500", ticker_symbol="VOO", type="etf")
    cad = PlaidSecurity(security_id="sec-cad", name="CAD Fund", ticker_symbol="CADF", type="etf")
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("1000.0")],
        securities=[voo],
        holdings=[
            PlaidHolding(
                account_id="brokerage",
                security_id=voo.security_id,
                quantity=Decimal("2.0"),
                cost_basis=Decimal("700.0"),
                institution_price=Decimal("400.0"),
                institution_value=Decimal("800.0"),
                iso_currency_code="USD",
            )
        ],
        captured_at=datetime(2026, 5, 31, 12, 0, tzinfo=UTC),
    )
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("1000.0")],
        securities=[voo, cad],
        holdings=[
            PlaidHolding(
                account_id="brokerage",
                security_id=voo.security_id,
                quantity=Decimal("3.0"),
                cost_basis=Decimal("900.0"),
                institution_price=Decimal("450.0"),
                institution_value=Decimal("1350.0"),
                iso_currency_code="USD",
            ),
            PlaidHolding(
                account_id="brokerage",
                security_id=cad.security_id,
                institution_value=Decimal("11.0"),
                iso_currency_code="CAD",
            ),
        ],
        captured_at=datetime(2026, 6, 1, 12, 0, tzinfo=UTC),
    )

    selected = ("brokerage", "missing")
    holdings = await read_current_holdings(session_factory=session_factory, account_ids=selected)
    assert [holding.security_id for holding in holdings] == ["sec-voo"]
    assert holdings[0].ticker_symbol == "VOO"
    assert holdings[0].quantity == Decimal("3.0")
    assert holdings[0].institution_value == Decimal("1350.0")
    assert holdings[0].cost_basis == Decimal("900.0")

    canadian = await read_current_holdings(
        session_factory=session_factory, account_ids=selected, iso_currency_code="CAD"
    )
    assert [(holding.security_id, holding.institution_value) for holding in canadian] == [("sec-cad", Decimal("11.0"))]


async def test_read_current_holdings_uses_latest_capture_and_preserves_empty_coverage(
    brokerage: PlaidLinkStorage, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    a = PlaidSecurity(security_id="security-a", name="Security A")
    b = PlaidSecurity(security_id="security-b", name="Security B")
    first = PlaidHolding(account_id="brokerage", security_id=a.security_id, institution_value=Decimal("10.01"))
    second = PlaidHolding(
        account_id="brokerage", security_id=b.security_id, institution_value=Decimal("9007199254740993.01")
    )
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("10.01")],
        securities=[a],
        holdings=[first],
        captured_at=datetime(2026, 5, 30, 12, 0, tzinfo=UTC),
    )
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("9007199254741003.02")],
        securities=[a, b],
        holdings=[first, second],
        captured_at=datetime(2026, 6, 1, 12, 0, tzinfo=UTC),
    )
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("9007199254740993.01")],
        securities=[b],
        holdings=[second],
        captured_at=datetime(2026, 6, 2, 12, 0, tzinfo=UTC),
    )
    holdings = await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",))
    assert [holding.security_id for holding in holdings] == ["security-b"]
    assert holdings[0].institution_value == Decimal("9007199254740993.01")

    # Omitting this active account cannot prove its positions are gone.
    await _capture_holdings(
        brokerage, accounts=[], securities=[], holdings=[], captured_at=datetime(2026, 6, 3, 12, 0, tzinfo=UTC)
    )
    with pytest.raises(RuntimeError, match="No latest holding capture covers active Plaid account 'brokerage'"):
        await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",))

    # At the same timestamp, the newer capture explicitly covers the empty account.
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("9007199254740993.01")],
        securities=[],
        holdings=[],
        captured_at=datetime(2026, 6, 3, 12, 0, tzinfo=UTC),
    )
    assert await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",)) == ()


async def test_read_current_holdings_fails_closed_on_unapplied_successful_api_event(
    brokerage: PlaidLinkStorage, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    security = PlaidSecurity(security_id="security-a", name="Security A")
    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("10.01")],
        securities=[security],
        holdings=[
            PlaidHolding(account_id="brokerage", security_id=security.security_id, institution_value=Decimal("10.01"))
        ],
        captured_at=datetime(2026, 6, 1, 12, 0, tzinfo=UTC),
    )
    await record_holdings_event(brokerage, "item-investments")
    with pytest.raises(
        RuntimeError, match="Unapplied holding observations make Item 'item-investments' unsafe to read"
    ):
        await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",))

    await _capture_holdings(
        brokerage,
        accounts=[_brokerage("11.02")],
        securities=[security],
        holdings=[
            PlaidHolding(account_id="brokerage", security_id=security.security_id, institution_value=Decimal("11.02"))
        ],
        captured_at=datetime(2026, 6, 2, 12, 0, tzinfo=UTC),
    )
    holdings = await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",))
    assert [holding.security_id for holding in holdings] == ["security-a"]
    assert holdings[0].institution_value == Decimal("11.02")


async def test_superseded_run_receipt_does_not_hide_successor_holdings(
    storage: PlaidLinkStorage,
    add_link: Callable[[str], Awaitable[None]],
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await add_link("item-investments")
    stale_run_id = await storage.begin_sync_run(trigger="cron", item_id="item-investments", configured_windows={})
    async with session_factory() as session:
        await session.execute(
            text("UPDATE sync_runs SET started_at = :started_at WHERE run_id = :run_id"),
            {"started_at": datetime.now(UTC) - timedelta(hours=3), "run_id": stale_run_id},
        )
        await session.commit()
    successor_run_id = await storage.begin_sync_run(
        trigger="webhook", item_id="item-investments", configured_windows={}
    )
    await storage.apply_accounts(
        run_id=successor_run_id,
        item_id="item-investments",
        accounts=[{"account_id": "brokerage", "name": "Brokerage", "type": "investment"}],
        captured_at=datetime.now(UTC),
    )
    event_id = await storage.record_api_event(
        ApiEvent(
            sync_run_id=successor_run_id,
            endpoint="investments/holdings/get",
            status="ok",
            item_id="item-investments",
            request_json={},
            response_json={},
        )
    )
    await storage.apply_holdings(
        run_id=successor_run_id,
        item_id="item-investments",
        api_event_id=event_id,
        securities=[{"security_id": "security-current", "name": "Current Security"}],
        holdings=[
            {"account_id": "brokerage", "security_id": "security-current", "institution_value": Decimal("12.34")}
        ],
        accounts=[
            {
                "account_id": "brokerage",
                "name": "Brokerage",
                "type": "investment",
                "balances": {"current": Decimal("12.34"), "iso_currency_code": "USD"},
            }
        ],
        captured_at=datetime.now(UTC),
    )
    stale_event_id = await storage.record_api_event(
        ApiEvent(
            sync_run_id=stale_run_id,
            endpoint="investments/holdings/get",
            status="ok",
            item_id="item-investments",
            request_json={},
            response_json={},
        )
    )

    holdings = await read_current_holdings(session_factory=session_factory, account_ids=("brokerage",))
    assert [holding.security_id for holding in holdings] == ["security-current"]
    async with session_factory() as session:
        assert (
            await session.execute(text("SELECT status FROM plaid_api_events WHERE id = :id"), {"id": stale_event_id})
        ).scalar_one() == "ok_superseded"


if __name__ == "__main__":
    pytest_bazel.main()
