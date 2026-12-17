"""USD portfolio rows for Spend tests that vary balance, receipt and capture times independently."""

from collections.abc import Mapping, Sequence
from datetime import datetime

from sqlalchemy import insert
from sqlalchemy.engine import Connection

from finance.plaid.db.models import (
    AccountRow,
    BalanceSnapshotRow,
    HoldingCaptureAccountRow,
    HoldingCaptureRow,
    HoldingSnapshotRow,
    LinkRow,
    PlaidApiEventRow,
    SecurityRow,
)


def add_link(connection: Connection, item_id: str, *, status: str = "active") -> None:
    connection.execute(
        insert(LinkRow).values(
            item_id=item_id,
            institution_name="Synthetic institution",
            products_requested=[],
            products_authorized=[],
            products_billed=[],
            status=status,
            access_token_secret="synthetic-secret-reference",
        )
    )


def add_account(
    connection: Connection,
    item_id: str,
    account_id: str,
    *,
    account_type: str = "investment",
    detached_at: datetime | None = None,
) -> None:
    connection.execute(
        insert(AccountRow).values(
            item_id=item_id,
            account_id=account_id,
            name="Synthetic account",
            type=account_type,
            iso_currency_code="USD",
            raw_json={},
            detached_at=detached_at,
        )
    )


def add_balance(connection: Connection, item_id: str, account_id: str, *, captured_at: datetime, current: int) -> None:
    connection.execute(
        insert(BalanceSnapshotRow).values(
            item_id=item_id, account_id=account_id, captured_at=captured_at, current=current, iso_currency_code="USD"
        )
    )


def add_security(connection: Connection, security_id: str, *, ticker: str | None = None) -> None:
    connection.execute(
        insert(SecurityRow).values(
            security_id=security_id,
            name=security_id,
            ticker_symbol=ticker,
            type="equity",
            iso_currency_code="USD",
            raw_json={},
        )
    )


def add_holdings_receipt(connection: Connection, item_id: str, *, created_at: datetime) -> int:
    return connection.execute(
        insert(PlaidApiEventRow)
        .values(
            endpoint="investments/holdings/get",
            item_id=item_id,
            status="ok",
            request_json={},
            response_json={},
            created_at=created_at,
        )
        .returning(PlaidApiEventRow.id)
    ).scalar_one()


def add_capture(
    connection: Connection,
    item_id: str,
    *,
    captured_at: datetime,
    balances: Mapping[str, int],
    holdings: Sequence[tuple[str, str, int]] = (),
    snapshot_at: datetime | None = None,
) -> int:
    """Balances determine account coverage, even for accounts holding no securities."""
    api_event_id = add_holdings_receipt(connection, item_id, created_at=captured_at)
    capture_id = connection.execute(
        insert(HoldingCaptureRow)
        .values(item_id=item_id, captured_at=captured_at, api_event_id=api_event_id)
        .returning(HoldingCaptureRow.id)
    ).scalar_one()
    for account_id, current in balances.items():
        connection.execute(
            insert(HoldingCaptureAccountRow).values(
                capture_id=capture_id, account_id=account_id, item_id=item_id, current=current, iso_currency_code="USD"
            )
        )
    for account_id, security_id, value in holdings:
        connection.execute(
            insert(HoldingSnapshotRow).values(
                capture_id=capture_id,
                account_id=account_id,
                item_id=item_id,
                security_id=security_id,
                captured_at=snapshot_at or captured_at,
                institution_value=value,
                iso_currency_code="USD",
                raw_json={},
            )
        )
    return capture_id
