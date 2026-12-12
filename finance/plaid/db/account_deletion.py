"""Preview and delete the locally mirrored data of an account Plaid no longer lists."""

from __future__ import annotations

from sqlalchemy import Date as SQLDate, and_, delete, exists, func, literal, select, union_all
from sqlalchemy.ext.asyncio import AsyncSession

from finance.plaid.db.errors import (
    AccountDeletionPreviewChangedError,
    AccountNotDetachedError,
    AccountNotFoundError,
    ItemSyncQueuedError,
    SyncAlreadyRunningError,
)
from finance.plaid.db.models import (
    AccountRow,
    BalanceSnapshotRow,
    HoldingCaptureAccountRow,
    HoldingSnapshotRow,
    InvestmentTransactionRow,
    ItemSyncQueueRow,
    LiabilityCreditSnapshotRow,
    LiabilityMortgageSnapshotRow,
    LiabilityStudentSnapshotRow,
    LinkRow,
    SyncRunRow,
    TransactionRow,
)
from finance.plaid.db.read_model import BALANCE_NEWEST_FIRST, account_inventory
from finance.plaid.models import AccountDeletionPreview


async def preview_account_deletion(session: AsyncSession, *, item_id: str, account_id: str) -> AccountDeletionPreview:
    row = (
        await session.execute(
            select(LinkRow, AccountRow)
            .join(AccountRow, AccountRow.item_id == LinkRow.item_id)
            .where(LinkRow.item_id == item_id, AccountRow.account_id == account_id)
        )
    ).one_or_none()
    if row is None or row[0].status == "revoked":
        raise AccountNotFoundError(account_id)
    return await _checked_preview(session, row[0], row[1])


async def delete_detached_account(
    session: AsyncSession, *, item_id: str, account_id: str, expected_preview: AccountDeletionPreview
) -> None:
    """Delete in the caller's transaction; the caller notifies and commits."""
    if expected_preview.item_id != item_id or expected_preview.account.account_id != account_id:
        raise AccountDeletionPreviewChangedError

    link = await session.scalar(select(LinkRow).where(LinkRow.item_id == item_id).with_for_update())
    if link is None or link.status == "revoked":
        raise AccountNotFoundError(account_id)
    account = await session.scalar(
        select(AccountRow).where(AccountRow.account_id == account_id, AccountRow.item_id == item_id).with_for_update()
    )
    if account is None:
        raise AccountNotFoundError(account_id)
    current_preview = await _checked_preview(session, link, account)
    if current_preview != expected_preview:
        raise AccountDeletionPreviewChangedError

    for row_type in (
        LiabilityCreditSnapshotRow,
        LiabilityMortgageSnapshotRow,
        LiabilityStudentSnapshotRow,
        HoldingSnapshotRow,
        InvestmentTransactionRow,
        TransactionRow,
        BalanceSnapshotRow,
    ):
        await session.execute(delete(row_type).where(row_type.account_id == account_id))
    await session.execute(
        delete(HoldingCaptureAccountRow).where(
            HoldingCaptureAccountRow.item_id == item_id, HoldingCaptureAccountRow.account_id == account_id
        )
    )
    await session.execute(delete(AccountRow).where(AccountRow.account_id == account_id, AccountRow.item_id == item_id))


async def _checked_preview(session: AsyncSession, link: LinkRow, account: AccountRow) -> AccountDeletionPreview:
    if (
        link.accounts_observed_at is None
        or account.detached_at is None
        or account.detached_at > link.accounts_observed_at
    ):
        raise AccountNotDetachedError(account.account_id)
    if await session.scalar(select(exists().where(SyncRunRow.item_id == link.item_id, SyncRunRow.status == "running"))):
        raise SyncAlreadyRunningError(link.item_id)
    if await session.scalar(select(exists().where(ItemSyncQueueRow.item_id == link.item_id))):
        raise ItemSyncQueuedError(link.item_id)

    records = union_all(
        select(
            literal("transaction").label("record_type"),
            TransactionRow.date.label("history_date"),
            TransactionRow.removed.label("removed"),
        ).where(TransactionRow.account_id == account.account_id),
        select(
            literal("investment_transaction").label("record_type"),
            InvestmentTransactionRow.date.label("history_date"),
            InvestmentTransactionRow.removed.label("removed"),
        ).where(InvestmentTransactionRow.account_id == account.account_id),
        select(
            literal("balance").label("record_type"),
            literal(None, type_=SQLDate).label("history_date"),
            literal(False).label("removed"),
        ).where(BalanceSnapshotRow.account_id == account.account_id),
        select(
            literal("holding").label("record_type"),
            literal(None, type_=SQLDate).label("history_date"),
            literal(False).label("removed"),
        ).where(HoldingSnapshotRow.account_id == account.account_id),
        select(
            literal("liability_credit").label("record_type"),
            literal(None, type_=SQLDate).label("history_date"),
            literal(False).label("removed"),
        ).where(LiabilityCreditSnapshotRow.account_id == account.account_id),
        select(
            literal("liability_mortgage").label("record_type"),
            literal(None, type_=SQLDate).label("history_date"),
            literal(False).label("removed"),
        ).where(LiabilityMortgageSnapshotRow.account_id == account.account_id),
        select(
            literal("liability_student").label("record_type"),
            literal(None, type_=SQLDate).label("history_date"),
            literal(False).label("removed"),
        ).where(LiabilityStudentSnapshotRow.account_id == account.account_id),
    ).subquery()
    transaction_history = records.c.record_type.in_(("transaction", "investment_transaction"))
    stats = (
        (
            await session.execute(
                select(
                    func.count().filter(records.c.record_type == "transaction").label("transaction_records"),
                    func.count()
                    .filter(records.c.record_type == "investment_transaction")
                    .label("investment_transaction_records"),
                    func.count().filter(records.c.record_type == "balance").label("balance_snapshot_records"),
                    func.count().filter(records.c.record_type == "holding").label("holding_snapshot_records"),
                    func.count()
                    .filter(records.c.record_type.in_(("liability_credit", "liability_mortgage", "liability_student")))
                    .label("liability_snapshot_records"),
                    func.count()
                    .filter(and_(records.c.record_type == "transaction", records.c.removed.is_(False)))
                    .label("active_transactions"),
                    func.count()
                    .filter(and_(records.c.record_type == "investment_transaction", records.c.removed.is_(False)))
                    .label("active_investment_transactions"),
                    func.min(records.c.history_date)
                    .filter(and_(transaction_history, records.c.removed.is_(False)))
                    .label("active_earliest_history_date"),
                    func.max(records.c.history_date)
                    .filter(and_(transaction_history, records.c.removed.is_(False)))
                    .label("active_latest_history_date"),
                    func.min(records.c.history_date).filter(transaction_history).label("earliest_history_date"),
                    func.max(records.c.history_date).filter(transaction_history).label("latest_history_date"),
                ).select_from(records)
            )
        )
        .mappings()
        .one()
    )
    balance = await session.scalar(
        select(BalanceSnapshotRow)
        .where(BalanceSnapshotRow.account_id == account.account_id)
        .order_by(*BALANCE_NEWEST_FIRST)
        .limit(1)
    )
    latest_sync_run_id = await session.scalar(
        select(SyncRunRow.run_id)
        .where(SyncRunRow.item_id == link.item_id)
        .order_by(SyncRunRow.started_at.desc(), SyncRunRow.run_id.desc())
        .limit(1)
    )
    inventory = account_inventory(
        account,
        balance,
        transaction_count=stats["active_transactions"],
        investment_transaction_count=stats["active_investment_transactions"],
        earliest_transaction_date=stats["active_earliest_history_date"],
        latest_transaction_date=stats["active_latest_history_date"],
    )
    return AccountDeletionPreview(
        item_id=link.item_id,
        accounts_observed_at=link.accounts_observed_at,
        latest_sync_run_id=latest_sync_run_id,
        account=inventory,
        transaction_records=stats["transaction_records"],
        investment_transaction_records=stats["investment_transaction_records"],
        balance_snapshot_records=stats["balance_snapshot_records"],
        holding_snapshot_records=stats["holding_snapshot_records"],
        liability_snapshot_records=stats["liability_snapshot_records"],
        earliest_history_date=stats["earliest_history_date"],
        latest_history_date=stats["latest_history_date"],
    )
