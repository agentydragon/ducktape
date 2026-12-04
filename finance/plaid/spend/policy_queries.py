"""Plaid account and transaction queries for spending and account history."""

from collections.abc import Sequence
from enum import Enum, auto
from typing import Any

from sqlalchemy import Select, SQLColumnExpression, Text, and_, case, cast, false, func, or_, select
from sqlalchemy.sql.elements import ColumnElement, Label

from finance.plaid.db.models import AccountRow, LinkRow, TransactionRow
from finance.plaid.spend.account_mappings import TransactionSource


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


def logical_account_id(column: SQLColumnExpression[str], sources: Sequence[TransactionSource]) -> Label[str]:
    ids = {
        source.plaid_account_id: source.account_id for source in sources if source.plaid_account_id != source.account_id
    }
    return (case(ids, value=column, else_=column) if ids else column).label("account_id")


def transaction_source_filter(sources: Sequence[TransactionSource], scope: AccountScope) -> ColumnElement[bool]:
    """Select exactly one posting-date source per logical account, keeping pending on the current source."""
    conditions = []
    unrestricted = [source.plaid_account_id for source in sources if source.start is None and source.before is None]
    if unrestricted:
        conditions.append(and_(TransactionRow.account_id.in_(unrestricted), *_account_scope(scope)))
    for source in sources:
        if source.start is None and source.before is None:
            continue
        bounds = []
        if source.start is not None:
            bounds.append(TransactionRow.date >= source.start)
        if source.before is not None:
            bounds.extend((TransactionRow.date < source.before, TransactionRow.pending.is_(False)))
        source_scope = AccountScope.RETAINED if source.before is not None else scope
        conditions.append(
            and_(TransactionRow.account_id == source.plaid_account_id, *bounds, *_account_scope(source_scope))
        )
    return or_(false(), *conditions)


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
    sources: Sequence[TransactionSource], *, include_raw_json: bool, scope: AccountScope = AccountScope.CURRENT
) -> Select[*tuple[Any, ...]]:
    """Select unbounded, nonremoved history for configured accounts in scope."""
    return (
        select(
            logical_account_id(TransactionRow.account_id, sources),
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
        .where(transaction_source_filter(sources, scope), TransactionRow.removed.is_(False))
    )
