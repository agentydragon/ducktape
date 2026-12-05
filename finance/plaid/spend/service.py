"""Read the shared card configuration and compute statement-cycle spend from Plaid's mirror."""

from __future__ import annotations

import asyncio
import contextlib
import json
import logging
from collections import defaultdict
from collections.abc import AsyncIterator, Sequence
from dataclasses import dataclass, field
from datetime import UTC, date, datetime, timedelta
from decimal import Decimal

import anyio
import asyncpg
from babel.numbers import get_currency_precision
from sqlalchemy import text
from sqlalchemy.engine import RowMapping
from sqlalchemy.exc import SQLAlchemyError
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from finance.plaid.db.models import async_session_factory
from finance.plaid.spend.account_history import CoverageGap
from finance.plaid.spend.account_mappings import transaction_sources
from finance.plaid.spend.allowance import (
    AccountingPolicy,
    AccountingPreparationCache,
    AllowancePolicy,
    CreditTreatment,
    Disposition,
    EstimatePeriodId,
    PeriodId,
    Status,
    Transaction,
    TransactionDecision,
    TransactionPeriodId,
    accounting_disposition,
    allowance_activity,
    calculate,
    daily_reference,
    prepare_accounting,
    round_minor_units,
)
from finance.plaid.spend.configuration import SpendConfiguration, configuration_view
from finance.plaid.spend.models import (
    AlertState,
    CardView,
    CompleteSpending,
    PartialSpending,
    PendingAllowance,
    PlaidTransactionDetails,
    ProvisionalCardPeriod,
    RecentSpending,
    SpendConfigurationView,
    SpendingView,
    SpendTransactionsView,
    SpendView,
    StatementCycle,
    StatementReason,
    TransactionCoverageIssue,
    TransactionCoverageReason,
    UnavailableCardPeriod,
    UnavailableSpending,
    UnconfiguredSpending,
)
from finance.plaid.spend.net_worth import NetWorthHistory, read_net_worth
from finance.plaid.spend.pace_history import pace_history
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.plaid_valuation import unavailable_source
from finance.plaid.spend.policy_queries import AccountScope, select_policy_accounts, select_policy_transactions
from finance.plaid.spend.portfolio import CoinbaseClient, read_portfolio
from finance.plaid.spend.portfolio_models import PortfolioView
from finance.plaid.spend.reconciliation_views import allowance_view, sustainability_view
from finance.plaid.spend.rules import Kind
from finance.plaid.spend.statement_queries import (
    select_card_accounts,
    select_card_transactions,
    select_first_card_transactions,
    select_statement_snapshots,
)
from finance.plaid.spend.sustainability import (
    SustainabilityDashboard,
    SustainabilityView,
    calculate_sustainability,
    disabled_view,
)
from finance.plaid.spend.transaction_views import project_transactions

logger = logging.getLogger(__name__)

_CHANNEL = "plaid_spend_changed"


@dataclass
class _TransactionHistory:
    allowance_decisions: list[TransactionDecision] = field(default_factory=list)
    account_labels: dict[str, str] = field(default_factory=dict)
    card_transactions: list[Transaction] = field(default_factory=list)
    statement_decisions: dict[tuple[str, str], tuple[StatementReason, int]] = field(default_factory=dict)
    details: dict[tuple[str, str], PlaidTransactionDetails] = field(default_factory=dict)


@dataclass(frozen=True)
class _SpendingLedger:
    rows: Sequence[RowMapping]
    account_issues: list[TransactionCoverageIssue]
    coverage_gaps: dict[str, list[CoverageGap]]
    last_synced_at: datetime | None
    account_labels: dict[str, str]


class SpendService:
    """Postgres reader and reconnecting NOTIFY subscriber for one shared card view."""

    def __init__(
        self,
        database_url: str,
        configuration: SpendConfiguration,
        *,
        dashboard_url: str,
        coinbase_client: CoinbaseClient | None = None,
    ) -> None:
        self._database_url = database_url
        self._configuration = configuration
        self._dashboard_url = dashboard_url
        self._coinbase_client = coinbase_client
        self._portfolio_lock = asyncio.Lock()
        self._portfolio_cache: tuple[datetime, PortfolioView] | None = None
        self._accounting_cache = AccountingPreparationCache()
        self._read_sessions: async_sessionmaker[AsyncSession] | None = None
        self._listening = asyncio.Event()
        self._revision = 0
        self._subscribers: set[asyncio.Queue[None]] = set()

    @property
    def listening(self) -> asyncio.Event:
        return self._listening

    @property
    def revision(self) -> int:
        return self._revision

    @property
    def is_running(self) -> bool:
        return self._read_sessions is not None

    @contextlib.asynccontextmanager
    async def lifespan(self) -> AsyncIterator[None]:
        async with contextlib.AsyncExitStack() as resources:
            read_engine, read_sessions = async_session_factory(self._database_url, pool_size=1, max_overflow=7)
            resources.push_async_callback(read_engine.dispose)
            async with read_engine.connect() as connection:
                await connection.execute(text("SELECT 1"))
            self._read_sessions = read_sessions
            try:
                async with anyio.create_task_group() as task_group:
                    task_group.start_soon(self._listen_forever, name="plaid-spend-listener")
                    try:
                        yield
                    finally:
                        task_group.cancel_scope.cancel()
            finally:
                self._read_sessions = None

    def report_day(self, instant: datetime) -> date:
        return instant.astimezone(self._configuration.time_zone).date()

    def subscribe(self) -> asyncio.Queue[None]:
        queue: asyncio.Queue[None] = asyncio.Queue(maxsize=1)
        self._subscribers.add(queue)
        return queue

    def read_configuration(self) -> SpendConfigurationView:
        return configuration_view(self._configuration)

    def unsubscribe(self, queue: asyncio.Queue[None]) -> None:
        self._subscribers.discard(queue)

    async def read_view(
        self, *, estimate_period_id: EstimatePeriodId | None = None, history: _TransactionHistory | None = None
    ) -> SpendView:
        generated_at = datetime.now(UTC)
        today = self.report_day(generated_at)
        card_configs = {card.account_id: card for card in self._configuration.cards if card.enabled}
        if not card_configs:
            return SpendView(
                generated_at=generated_at,
                cards=[],
                spending=await self._read_spending(generated_at, estimate_period_id, history),
                dashboard_url=self._dashboard_url,
            )

        card_sources = transaction_sources(card_configs, self._configuration.account_mappings)
        current_card_sources = [source for source in card_sources if source.before is None]
        missing_card_history: dict[str, list[CoverageGap]] = defaultdict(list)
        async with self._require_read_sessions()() as session:
            account_rows = (await session.execute(select_card_accounts(current_card_sources))).mappings().all()
            if account_rows:
                account_ids = {row["account_id"] for row in account_rows}
                prior_sources = [
                    source for source in card_sources if source.account_id in account_ids and source.before is not None
                ]
                if prior_sources:
                    prior_accounts = await session.execute(
                        select_policy_accounts(
                            [source.plaid_account_id for source in prior_sources], scope=AccountScope.RETAINED
                        )
                    )
                    prior_ids = {row["account_id"] for row in prior_accounts.mappings() if row["type"] == "credit"}
                    for source in prior_sources:
                        if source.plaid_account_id not in prior_ids:
                            missing_card_history[source.account_id].append(
                                CoverageGap(source.start or date.min, source.before)
                            )
                    card_sources = [
                        source
                        for source in card_sources
                        if source.before is None or source.plaid_account_id in prior_ids
                    ]
                liability_rows = (
                    (
                        await session.execute(
                            select_statement_snapshots(
                                [source for source in current_card_sources if source.account_id in account_ids]
                            )
                        )
                    )
                    .mappings()
                    .all()
                )
                cycle_starts: dict[str, date] = {}
                for row in liability_rows:
                    if (cycle_start := _cycle_start(row["last_statement_issue_date"])) is not None:
                        cycle_starts[row["account_id"]] = cycle_start
                statement_account_ids = set(cycle_starts)
                missing_statement_ids = [
                    row["account_id"] for row in account_rows if row["account_id"] not in cycle_starts
                ]
                if missing_statement_ids:
                    first_transactions = (
                        (
                            await session.execute(
                                select_first_card_transactions(
                                    [source for source in card_sources if source.account_id in missing_statement_ids],
                                    today,
                                )
                            )
                        )
                        .mappings()
                        .all()
                    )
                    cycle_starts.update({row["account_id"]: row["first_date"] for row in first_transactions})
                counted_accounts = [row for row in account_rows if row["account_id"] in cycle_starts]
                transaction_rows: Sequence[RowMapping] = ()
                if counted_accounts:
                    first_cycle_start = min(cycle_starts[row["account_id"]] for row in counted_accounts)
                    transaction_rows = (
                        (
                            await session.execute(
                                select_card_transactions(
                                    [source for source in card_sources if source.account_id in cycle_starts],
                                    start_date=min(first_cycle_start, today - timedelta(days=29))
                                    if history is not None
                                    else first_cycle_start,
                                    through=today,
                                    include_history=history is not None,
                                    include_raw_json=history is not None,
                                )
                            )
                        )
                        .mappings()
                        .all()
                    )

        if not account_rows:
            return SpendView(
                generated_at=generated_at,
                cards=[],
                spending=await self._read_spending(generated_at, estimate_period_id, history),
                dashboard_url=self._dashboard_url,
            )

        transactions = [Transaction.model_validate(dict(row)) for row in transaction_rows]
        if history is not None:
            history.card_transactions.extend(transactions)
            history.details.update(
                {
                    (row["account_id"], row["transaction_id"]): _plaid_details(row["raw_json"])
                    for row in transaction_rows
                }
            )
            history.account_labels.update(
                {row["account_id"]: card_configs[row["account_id"]].label for row in account_rows}
            )

        transactions_by_account: defaultdict[str, list[Transaction]] = defaultdict(list)
        for transaction in transactions:
            transactions_by_account[transaction.account_id].append(transaction)

        cards = []
        for account in account_rows:
            account_id = account["account_id"]
            card_config = card_configs[account_id]
            cycle_start = cycle_starts.get(account_id)
            if cycle_start is None or any(
                gap.intersects(cycle_start, today) for gap in missing_card_history.get(account_id, ())
            ):
                cards.append(
                    CardView(
                        account_id=account_id,
                        label=card_config.label,
                        account_name=account["account_name"],
                        institution_name=account["institution_name"],
                        mask=account["mask"],
                        currency=account["currency"],
                        statement_period=UnavailableCardPeriod(),
                        spend_minor_units=None,
                        posted_minor_units=None,
                        pending_minor_units=None,
                        limit_minor_units=card_config.limit_minor_units,
                        alert_threshold_percent=card_config.alert_threshold_percent,
                        spend_percent=None,
                        alert_state=AlertState.UNAVAILABLE,
                        last_synced_at=_as_utc(account["last_synced_at"]),
                    )
                )
                continue

            posted_minor_units = 0
            pending_minor_units = 0
            prepared = prepare_accounting(
                transactions_by_account.get(account_id, []),
                time_zone=self._configuration.time_zone,
                today=today,
                minor_unit_precision=get_currency_precision(account["currency"]),
            )
            accounting_policy = AccountingPolicy(
                currency=account["currency"],
                counted_kinds=frozenset(Kind),
                credits=CreditTreatment.ALL,
                honor_reversals=False,
                exclude_card_payments=True,
            )
            for entry in prepared.entries:
                transaction = entry.transaction
                key = (account_id, transaction.transaction_id)
                # Statements intentionally use posting dates, not purchase days.
                if not cycle_start <= transaction.date <= today:
                    if history is not None:
                        history.statement_decisions[key] = (StatementReason.OUTSIDE_CYCLE, 0)
                    continue
                disposition = accounting_disposition(entry, accounting_policy)
                amount_minor_units = entry.amount_minor_units if disposition == Disposition.COUNTED else 0
                if history is not None:
                    history.statement_decisions[key] = (StatementReason(disposition), amount_minor_units)
                if transaction.pending:
                    pending_minor_units += amount_minor_units
                else:
                    posted_minor_units += amount_minor_units

            spend_minor_units = posted_minor_units + pending_minor_units
            limit_minor_units = card_config.limit_minor_units
            statement_available = account_id in statement_account_ids
            spend_percent = (
                Decimal(spend_minor_units) * Decimal(100) / Decimal(limit_minor_units)
                if limit_minor_units is not None and statement_available
                else None
            )
            if not statement_available:
                alert_state = AlertState.UNAVAILABLE
            elif spend_percent is not None and spend_percent >= 100:
                alert_state = AlertState.EXCEEDED
            elif (
                spend_percent is not None
                and card_config.alert_threshold_percent is not None
                and spend_percent >= card_config.alert_threshold_percent
            ):
                alert_state = AlertState.WARNING
            else:
                alert_state = AlertState.NORMAL
            cards.append(
                CardView(
                    account_id=account_id,
                    label=card_config.label,
                    account_name=account["account_name"],
                    institution_name=account["institution_name"],
                    mask=account["mask"],
                    currency=account["currency"],
                    statement_period=StatementCycle(start=cycle_start, through=today)
                    if statement_available
                    else ProvisionalCardPeriod(start=cycle_start, through=today),
                    spend_minor_units=spend_minor_units,
                    posted_minor_units=posted_minor_units,
                    pending_minor_units=pending_minor_units,
                    limit_minor_units=limit_minor_units,
                    alert_threshold_percent=card_config.alert_threshold_percent,
                    spend_percent=spend_percent,
                    alert_state=alert_state,
                    last_synced_at=_as_utc(account["last_synced_at"]),
                )
            )
        return SpendView(
            generated_at=generated_at,
            cards=cards,
            spending=await self._read_spending(generated_at, estimate_period_id, history),
            dashboard_url=self._dashboard_url,
        )

    async def read_transactions(self, period: TransactionPeriodId = PeriodId.ROLLING_30D) -> SpendTransactionsView:
        history = _TransactionHistory()
        view = await self.read_view(history=history)
        return project_transactions(
            configuration=self._configuration,
            view=view,
            period=period,
            decisions=history.allowance_decisions,
            account_labels=history.account_labels,
            card_transactions=history.card_transactions,
            statement_decisions=history.statement_decisions,
            transaction_details=history.details,
        )

    async def _read_spending_ledger(
        self,
        policy: AllowancePolicy,
        now: datetime,
        history: _TransactionHistory | None = None,
        *,
        retain_unavailable_current: bool = True,
    ) -> _SpendingLedger:
        mappings = self._configuration.account_mappings
        sources = transaction_sources(sorted(policy.spending_account_ids), mappings)
        coverage_issues: list[TransactionCoverageIssue] = []
        coverage_gaps: dict[str, list[CoverageGap]] = defaultdict(list)
        account_labels = self._configuration.spending_labels()
        eligible_sources = []
        today = self.report_day(now)
        async with self._require_read_sessions()() as session, session.begin():
            await session.execute(text("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"))
            accounts = (
                (
                    await session.execute(
                        select_policy_accounts(
                            [source.plaid_account_id for source in sources], scope=AccountScope.RETAINED
                        )
                    )
                )
                .mappings()
                .all()
            )
            healthy_syncs: list[datetime] = []
            by_id = {row["account_id"]: row for row in accounts}
            current_rows = {
                source.account_id: by_id.get(source.plaid_account_id) for source in sources if source.before is None
            }
            max_sync_age = timedelta(hours=policy.max_sync_age_hours)
            for source in sources:
                account_id = source.account_id
                row = by_id.get(source.plaid_account_id)
                current = current_rows[account_id]
                named_row = current if current is not None else row
                if named_row is None:
                    fallback = "A configured spending account"
                elif not retain_unavailable_current and named_row["institution_name"]:
                    fallback = f"{named_row['institution_name']} {named_row['type']}"
                else:
                    fallback = named_row["name"]
                label = account_labels.setdefault(account_id, fallback)
                supported = row is not None and row["type"] in ("credit", "depository")
                if source.before is not None:
                    if row is not None and supported and (current is None or current["type"] == row["type"]):
                        eligible_sources.append(source)
                    else:
                        gap = CoverageGap(source.start or date.min, source.before)
                        coverage_gaps[account_id].append(gap)
                        if gap.intersects(policy.activation_at, today):
                            coverage_issues.append(
                                TransactionCoverageIssue(
                                    account_label=label, reason=TransactionCoverageReason.HISTORY_MISSING
                                )
                            )
                    continue
                gap_from = date.min
                if row is None:
                    reason = TransactionCoverageReason.MISSING
                elif not supported:
                    reason = TransactionCoverageReason.UNSUPPORTED
                else:
                    eligible_sources.append(source)
                    synced_at = _as_utc(row["last_synced_at"])
                    detached_at = _as_utc(row["detached_at"])
                    cutoff: datetime | None
                    if detached_at is not None:
                        reason = TransactionCoverageReason.DETACHED
                        # Item-level sync can continue for the account's attached siblings.
                        cutoff = min(detached_at, synced_at) if synced_at is not None else detached_at
                    elif row["link_status"] != "active":
                        reason = TransactionCoverageReason.INACTIVE
                        cutoff = synced_at
                    elif synced_at is None or now - synced_at > max_sync_age:
                        reason = TransactionCoverageReason.STALE
                        cutoff = synced_at
                    else:
                        healthy_syncs.append(synced_at)
                        continue
                    if cutoff is not None:
                        gap_from = self.report_day(cutoff)
                if retain_unavailable_current:
                    coverage_gaps[account_id].append(CoverageGap(max(source.start or date.min, gap_from)))
                coverage_issues.append(TransactionCoverageIssue(account_label=label, reason=reason))

            # Full retained history lets accounting resolve cross-window reversals and pending replacements.
            scope = AccountScope.RETAINED if coverage_issues and retain_unavailable_current else AccountScope.CURRENT
            rows = (
                (
                    await session.execute(
                        select_policy_transactions(eligible_sources, scope=scope, include_raw_json=history is not None)
                    )
                )
                .mappings()
                .all()
            )
        if history is not None:
            history.account_labels.update(account_labels)
        return _SpendingLedger(rows, coverage_issues, coverage_gaps, min(healthy_syncs, default=None), account_labels)

    async def read_pace_history(self, history_days: int) -> PaceHistory | None:
        policy = self._configuration.allowance
        if policy is None:
            return None
        now = datetime.now(UTC)
        try:
            ledger = await self._read_spending_ledger(policy, now)
        except SQLAlchemyError:
            logger.warning("Could not read pace history from the spending source")
            return PaceHistory(
                generated_at=now,
                time_zone=self._configuration.time_zone.key,
                currency=policy.currency,
                status=Status.UNAVAILABLE,
                last_synced_at=None,
                daily_reference_minor_units=round_minor_units(daily_reference(policy.monthly_minor_units), precision=0),
                windows=[],
                issues=["The spending source could not be read."],
            )

        transactions = [Transaction.model_validate(dict(row)) for row in ledger.rows]
        prepared = self._accounting_cache.prepare(
            transactions, allowance=policy, time_zone=self._configuration.time_zone, today=self.report_day(now)
        )
        return pace_history(
            policy,
            transactions,
            time_zone=self._configuration.time_zone,
            now=now,
            last_synced_at=ledger.last_synced_at,
            account_history=self._configuration.account_history,
            history_days=history_days,
            prepared=prepared,
            coverage_gaps=ledger.coverage_gaps,
        )

    async def _read_spending(
        self, now: datetime, estimate_period_id: EstimatePeriodId | None, history: _TransactionHistory | None
    ) -> SpendingView:
        policy = self._configuration.allowance
        if policy is None:
            return UnconfiguredSpending()

        today = self.report_day(now)
        try:
            ledger = await self._read_spending_ledger(policy, now, history)
        except SQLAlchemyError:
            logger.warning("Could not read the spending ledger")
            return UnavailableSpending(reason="source_unavailable", account_issues=[])

        rows = ledger.rows
        coverage_issues = ledger.account_issues
        last_synced = ledger.last_synced_at
        if history is not None:
            history.details.update(
                {(row["account_id"], row["transaction_id"]): _plaid_details(row["raw_json"]) for row in rows}
            )
        transactions = [Transaction.model_validate(dict(row)) for row in rows]
        prepared = self._accounting_cache.prepare(
            transactions, allowance=policy, time_zone=self._configuration.time_zone, today=today
        )
        decisions = history.allowance_decisions if history is not None else None
        if coverage_issues or today < policy.activation_at:
            activity = allowance_activity(policy, prepared, today=today, decisions=decisions)
            periods = activity.recorded_pace_periods
            if coverage_issues and last_synced is None:
                last_observed_day = max(
                    (entry.report_day for entry in prepared.entries if entry.report_day <= today), default=date.min
                )
                periods = [report for report in periods if report.period.start <= last_observed_day]
                if not periods:
                    return UnavailableSpending(reason="no_usable_data", account_issues=coverage_issues)
            recent = RecentSpending(currency=policy.currency, last_synced_at=last_synced, periods=periods)
            if coverage_issues:
                return PartialSpending(account_issues=coverage_issues, recent=recent)
            return CompleteSpending(recent=recent, allowance=PendingAllowance(activation_at=policy.activation_at))

        result = calculate(
            policy,
            transactions,
            time_zone=self._configuration.time_zone,
            now=now,
            last_synced_at=last_synced,
            decisions=decisions,
            estimate_period_id=estimate_period_id,
            prepared=prepared,
        )
        return CompleteSpending(
            recent=RecentSpending(
                currency=policy.currency, last_synced_at=last_synced, periods=result.view.recorded_pace_periods
            ),
            allowance=allowance_view(result),
        )

    async def read_net_worth(self) -> NetWorthHistory:
        sessions = self._require_read_sessions()
        async with sessions() as session, session.begin():
            await session.execute(text("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"))
            return await read_net_worth(
                session,
                time_zone=self._configuration.time_zone,
                now=datetime.now(UTC),
                account_history=self._configuration.account_history,
                account_mappings=self._configuration.account_mappings,
            )

    async def _read_current_portfolio(self, now: datetime) -> PortfolioView:
        policy = self._configuration.current_portfolio()
        if policy is None:
            return PortfolioView.unavailable([])
        async with self._portfolio_lock:
            cached = self._portfolio_cache
            if cached is not None and now - cached[0] < timedelta(seconds=60):
                return cached[1]
            try:
                view = await read_portfolio(
                    self._require_read_sessions(), policy, now=now, coinbase_client=self._coinbase_client
                )
            except SQLAlchemyError:
                view = PortfolioView.unavailable([unavailable_source("plaid", "The Plaid mirror could not be read.")])
            if view.status == "ready":
                self._portfolio_cache = (now, view)
            return view

    async def read_sustainability(self, window_days: int | None = None) -> SustainabilityView:
        policy = self._configuration.sustainability
        if policy is not None and window_days is not None and window_days not in policy.display.windows_days:
            raise ValueError("window must be configured")
        days = window_days if window_days is not None else policy.display.default_window_days if policy else 90
        return (await self._read_sustainability_windows([days]))[0]

    async def read_sustainability_dashboard(self) -> SustainabilityDashboard:
        policy = self._configuration.sustainability
        return SustainabilityDashboard(
            default_window_days=policy.display.default_window_days if policy else 90,
            windows=await self._read_sustainability_windows(policy.display.windows_days if policy else [90]),
        )

    async def _read_sustainability_windows(self, windows_days: list[int]) -> list[SustainabilityView]:
        now = datetime.now(UTC)
        policy = self._configuration.sustainability
        allowance = self._configuration.allowance
        if policy is None or allowance is None:
            return [disabled_view(now, self._configuration.time_zone.key, self.report_day(now))]
        issues = []
        transactions: list[Transaction] = []
        account_labels = self._configuration.spending_labels()
        coverage_gaps: dict[str, list[CoverageGap]] = {}
        try:
            ledger = await self._read_spending_ledger(allowance, now, retain_unavailable_current=False)
            account_labels = ledger.account_labels
            coverage_gaps = ledger.coverage_gaps
            if any(issue.reason != TransactionCoverageReason.HISTORY_MISSING for issue in ledger.account_issues):
                issues.append("Spending account coverage or sync freshness is unavailable.")
            transactions = [Transaction.model_validate(dict(row)) for row in ledger.rows]
        except SQLAlchemyError:
            issues.append("The spending source could not be read; totals are unavailable.")
        portfolio = await self._read_current_portfolio(now)
        return [
            sustainability_view(
                calculate_sustainability(
                    policy,
                    allowance,
                    transactions,
                    portfolio,
                    time_zone=self._configuration.time_zone,
                    now=now,
                    window_days=days,
                    source_issues=issues,
                    account_labels=account_labels,
                    account_history=self._configuration.account_history,
                    coverage_gaps=coverage_gaps,
                )
            )
            for days in windows_days
        ]

    def _require_read_sessions(self) -> async_sessionmaker[AsyncSession]:
        if self._read_sessions is None:
            raise RuntimeError("spend read session factory is not initialized")
        return self._read_sessions

    async def _listen_forever(self) -> None:
        while True:
            connection: asyncpg.Connection | None = None
            try:
                connection = await asyncpg.connect(self._database_url)
                terminated = asyncio.Event()
                connection.add_termination_listener(lambda _, event=terminated: event.set())
                await connection.add_listener(_CHANNEL, self._on_notification)
                self._listening.set()
                self._wake_subscribers()
                await terminated.wait()
            except (asyncpg.PostgresError, asyncpg.InterfaceError, OSError, TimeoutError) as error:
                logger.warning("Postgres spend listener disconnected (%s); reconnecting", type(error).__name__)
            finally:
                if self._listening.is_set():
                    self._listening.clear()
                    self._wake_subscribers()
                if connection is not None:
                    await connection.close(timeout=2)
            await asyncio.sleep(3)

    def _on_notification(self, connection: object, pid: int, channel: str, payload: object) -> None:
        del connection, pid, channel, payload
        self._wake_subscribers()

    def _wake_subscribers(self) -> None:
        self._revision += 1
        for queue in self._subscribers:
            if queue.full():
                with contextlib.suppress(asyncio.QueueEmpty):
                    queue.get_nowait()
            with contextlib.suppress(asyncio.QueueFull):
                queue.put_nowait(None)


def _cycle_start(last_statement_issue_date: str | None) -> date | None:
    if last_statement_issue_date is None:
        return None
    return date.fromisoformat(last_statement_issue_date) + timedelta(days=1)


def _as_utc(value: datetime | None) -> datetime | None:
    if value is None:
        return None
    if value.tzinfo is None:
        return value.replace(tzinfo=UTC)
    return value.astimezone(UTC)


def _plaid_details(value: str | dict[str, object]) -> PlaidTransactionDetails:
    """Parse documented Plaid fields from asyncpg's jsonb value."""
    payload = json.loads(value, parse_float=Decimal) if isinstance(value, str) else value
    return PlaidTransactionDetails.model_validate(payload)
