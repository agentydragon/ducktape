"""Behavioral coverage for the shared portfolio snapshot selectors."""

from datetime import UTC, datetime, timedelta
from decimal import Decimal

import pytest_bazel
from sqlalchemy.dialects import postgresql
from sqlalchemy.engine import Engine

from finance.plaid.spend.portfolio_queries import select_account_balances, select_holding_batches
from finance.plaid.spend.testing import portfolio_rows as rows


def test_selectors_use_latest_item_capture_coverage_and_balances(postgres_engine: Engine) -> None:
    now = datetime(2026, 1, 2, tzinfo=UTC)
    earlier = now - timedelta(hours=1)
    with postgres_engine.begin() as connection:
        rows.add_link(connection, "fake-active")
        rows.add_link(connection, "fake-inactive", status="inactive")
        rows.add_link(connection, "fake-empty")
        rows.add_account(connection, "fake-active", "fake-no-coverage")
        rows.add_account(connection, "fake-empty", "fake-empty")
        for account, item, detached in [
            ("fake-selected", "fake-active", None),
            ("fake-unselected", "fake-active", None),
            ("fake-detached", "fake-active", now),
            ("fake-inactive", "fake-inactive", None),
        ]:
            rows.add_account(connection, item, account, detached_at=detached)
            for captured, amount in [(earlier, 10), (now, 20), (now, 30)]:
                rows.add_balance(connection, item, account, captured_at=captured, current=amount)
        for security, ticker in [
            ("fake-sold", "SOLD"),
            ("fake-held", "HELD"),
            ("fake-uncovered", "UNCOVERED"),
            ("fake-sold-empty", "SOLD-EMPTY"),
        ]:
            rows.add_security(connection, security, ticker=ticker)

        rows.add_capture(
            connection,
            "fake-active",
            captured_at=earlier,
            balances={"fake-selected": 700, "fake-no-coverage": 50},
            holdings=[
                ("fake-selected", "fake-sold", 30),
                ("fake-selected", "fake-held", 30),
                ("fake-no-coverage", "fake-uncovered", 50),
            ],
        )
        latest_capture_id = rows.add_capture(
            connection,
            "fake-active",
            captured_at=now,
            balances={"fake-selected": 25},
            holdings=[("fake-selected", "fake-held", 25)],
            # The header supplies observation time even if the snapshot disagrees.
            snapshot_at=earlier,
        )
        rows.add_capture(
            connection,
            "fake-empty",
            captured_at=earlier,
            balances={"fake-empty": 10},
            holdings=[("fake-empty", "fake-sold-empty", 10)],
        )
        empty_capture_id = rows.add_capture(connection, "fake-empty", captured_at=now, balances={"fake-empty": 0})

        selected = ["fake-selected", "fake-no-coverage", "fake-detached", "fake-inactive"]
        balances = connection.execute(select_account_balances(selected)).mappings().all()
        holdings = connection.execute(select_holding_batches(selected)).mappings().all()
        capture_balances = (
            connection.execute(
                select_account_balances(selected, holding_account_ids=["fake-selected", "fake-no-coverage"])
            )
            .mappings()
            .all()
        )
        empty_balances = (
            connection.execute(select_account_balances(["fake-empty"], holding_account_ids=["fake-empty"]))
            .mappings()
            .all()
        )

        assert {row["account_id"]: row["current"] for row in balances} == {
            "fake-selected": 30,
            "fake-no-coverage": None,
        }
        assert [(row["account_id"], row["security_id"], row["ticker"]) for row in holdings] == [
            ("fake-selected", "fake-held", "HELD")
        ]
        assert holdings[0]["captured_at"] == now
        capture_rows = {row["account_id"]: row for row in capture_balances}
        assert capture_rows["fake-selected"]["current"] == Decimal(25)
        assert capture_rows["fake-selected"]["holding_capture_id"] == latest_capture_id
        assert capture_rows["fake-selected"]["holding_capture_covered"] is True
        assert capture_rows["fake-no-coverage"]["holding_capture_id"] == latest_capture_id
        assert capture_rows["fake-no-coverage"]["holding_capture_covered"] is False
        assert empty_balances[0]["current"] == Decimal(0)
        assert empty_balances[0]["holding_capture_id"] == empty_capture_id
        assert empty_balances[0]["holding_capture_covered"] is True
        assert connection.execute(select_holding_batches(["fake-empty"])).all() == []
        assert connection.execute(select_holding_batches(["fake-no-coverage"])).all() == []
        assert connection.execute(select_account_balances([])).all() == []
        assert connection.execute(select_holding_batches([])).all() == []


def test_holding_balance_selector_flags_unapplied_receipt_until_a_new_capture(postgres_engine: Engine) -> None:
    now = datetime(2026, 1, 2, tzinfo=UTC)
    with postgres_engine.begin() as connection:
        rows.add_link(connection, "fake-active")
        rows.add_account(connection, "fake-active", "fake-selected")
        rows.add_capture(connection, "fake-active", captured_at=now, balances={"fake-selected": 25})
        rows.add_holdings_receipt(connection, "fake-active", created_at=now + timedelta(minutes=1))
        statement = select_account_balances(["fake-selected"], holding_account_ids=["fake-selected"])
        stale = connection.execute(statement).mappings().one()
        assert stale["holding_capture_has_unapplied_observations"] is True

        rows.add_capture(
            connection, "fake-active", captured_at=now + timedelta(minutes=2), balances={"fake-selected": 25}
        )
        fresh = connection.execute(statement).mappings().one()
        assert fresh["holding_capture_has_unapplied_observations"] is False


def test_selectors_bind_hostile_values() -> None:
    selector = "fake-account'); DROP TABLE accounts; --"
    for statement in [select_account_balances([selector]), select_holding_batches([selector])]:
        compiled = statement.compile(dialect=postgresql.dialect(), compile_kwargs={"render_postcompile": True})
        assert selector not in str(compiled)
        assert selector in compiled.params.values()


if __name__ == "__main__":
    pytest_bazel.main()
