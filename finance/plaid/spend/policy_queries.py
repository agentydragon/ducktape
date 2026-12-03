"""Plaid account and transaction queries for spending and account history."""

from collections.abc import Sequence
from enum import Enum, auto
from typing import Any

from sqlalchemy import Select, Text, and_, case, cast, func, select
from sqlalchemy.sql.elements import ColumnElement

from finance.plaid.db.models import AccountRow, LinkRow, TransactionRow


class AccountScope(Enum):
    CURRENT = auto()
    ATTACHED = auto()
    RETAINED = auto()


def _account_scope(scope: AccountScope) -> tuple[ColumnElement[bool], ...]:
    match scope:
        case AccountScope.CURRENT:
            return (AccountRow.detached_at.is_(None), LinkRow.status == "active")
        case AccountScope.ATTACHED:
            return (AccountRow.detached_at.is_(None), LinkRow.status != "revoked")
        case AccountScope.RETAINED:
            return (LinkRow.status != "revoked",)


def select_policy_accounts(
    account_ids: Sequence[str], *, scope: AccountScope = AccountScope.CURRENT
) -> Select[*tuple[Any, ...]]:
    """Read configured accounts and their inventory and sync status."""
    return (
        select(
            AccountRow.account_id,
            AccountRow.name,
            AccountRow.type,
            AccountRow.detached_at,
            LinkRow.institution_name,
            LinkRow.last_synced_at,
            LinkRow.status.label("link_status"),
        )
        .join(LinkRow, LinkRow.item_id == AccountRow.item_id)
        .where(AccountRow.account_id.in_(account_ids), *_account_scope(scope))
    )


def select_policy_transactions(
    account_ids: Sequence[str], *, include_raw_json: bool, scope: AccountScope = AccountScope.CURRENT
) -> Select[*tuple[Any, ...]]:
    """Select unbounded, nonremoved history for configured accounts in scope."""
    return (
        select(
            TransactionRow.account_id,
            TransactionRow.transaction_id,
            TransactionRow.pending_transaction_id,
            TransactionRow.date,
            TransactionRow.amount,
            TransactionRow.pending,
            TransactionRow.name,
            TransactionRow.merchant_name,
            TransactionRow.pfc_primary,
            TransactionRow.pfc_detailed,
            TransactionRow.raw_json["authorized_date"].as_string().label("authorized_date"),
            TransactionRow.raw_json["authorized_datetime"].as_string().label("authorized_datetime"),
            TransactionRow.raw_json["datetime"].as_string().label("posted_datetime"),
            AccountRow.type.label("account_type"),
            TransactionRow.raw_json["merchant_category_code"].as_string().label("merchant_category_code"),
            case(
                (
                    func.jsonb_typeof(TransactionRow.raw_json["counterparties"]) == "array",
                    cast(TransactionRow.raw_json["counterparties"], Text),
                ),
                else_="[]",
            ).label("counterparties"),
            func.coalesce(
                TransactionRow.iso_currency_code, TransactionRow.raw_json["unofficial_currency_code"].as_string()
            ).label("currency"),
            *((TransactionRow.raw_json.label("raw_json"),) if include_raw_json else ()),
        )
        .join(
            AccountRow,
            and_(AccountRow.account_id == TransactionRow.account_id, AccountRow.item_id == TransactionRow.item_id),
        )
        .join(LinkRow, LinkRow.item_id == AccountRow.item_id)
        .where(TransactionRow.account_id.in_(account_ids), TransactionRow.removed.is_(False), *_account_scope(scope))
    )
