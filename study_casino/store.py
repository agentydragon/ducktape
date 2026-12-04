"""Shared-schema multi-tenant store for the Study Casino.

One SQLAlchemy engine (Postgres; CNPG `study-casino-db` in prod, an
ephemeral testcontainer in tests) backs every user; per-user scoping is
by a `user_id` column on every table. Every server action mutates ORM
rows inside one transaction and writes a `ledger_events` row keyed by
`(user_id, client_action_id)` so retried calls are idempotent.
"""

from __future__ import annotations

import time
import uuid
from collections.abc import Callable
from dataclasses import dataclass
from decimal import Decimal
from pathlib import Path
from typing import Any

from pydantic import TypeAdapter
from sqlalchemy import create_engine, delete, select
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.engine import Engine, make_url
from sqlalchemy.orm import Session, sessionmaker

from study_casino.actions import ActionResult, ImportData
from study_casino.changelog import entries_after, get_or_create_ack
from study_casino.credit_award import (
    day_study_seconds,
    get_or_create_credit_state,
    millis_from_credits,
    pacific_date,
    pending_streak_days,
    rest_days_available,
    streak_bonus_percent,
)
from study_casino.credit_constants import DAILY_FIRST_BONUS, DAILY_STREAK_STUDY_THRESHOLD_SECONDS
from study_casino.events import GameEventMutation, game_event_from_row
from study_casino.games import RULES_VERSION
from study_casino.models import (
    BalanceRow,
    CreditStateRow,
    GameEventRow,
    LedgerEventRow,
    PrizeLogRow,
    PrizeRow,
    RngActionAuditRow,
    RngCallAuditRow,
    SessionRow,
    StateSnapshotRow,
)
from study_casino.rng import RngActionAudit, canonical_json
from study_casino.state import BalanceRead, CreditStateRead, PrizeLogRead, PrizeRead, SessionRead, StateDump
from study_casino.stats import SERVER_RESOLVED_SINCE_DATE, CasinoStats
from study_casino.stats_aggregation import aggregate_games
from util.alembic_upgrade import upgrade

_MIGRATIONS_DIR = Path(__file__).parent / "migrations"

# Pydantic union of every per-endpoint result shape. Used to parse
# `ledger_events.result_json` back into the typed variant on the
# idempotent-replay path (where we don't have the original Python object).
_ACTION_RESULT_ADAPTER: TypeAdapter[ActionResult] = TypeAdapter(ActionResult)


def _run_alembic_migrations(engine: Engine) -> None:
    with engine.begin() as conn:
        upgrade(conn, _MIGRATIONS_DIR)


@dataclass(frozen=True)
class ActionRejectedError(Exception):
    """A server action was well-formed but cannot be committed."""

    rule: str
    message: str


@dataclass(frozen=True)
class ActionMutation:
    """Result returned by a server-action mutator before persistence.

    `result` is the typed payload that surfaces as `ActionResponse.result`
    on the wire. `game_event` is the typed payload that gets persisted to
    `game_events.outcome_json` and re-read as `GameEventRead` by the
    casino-stats endpoints. `rng_audit` is the deterministic
    RNG trace, committed atomically with the ledger/game rows. `details`
    stays loosely typed — it's audit metadata persisted to
    `ledger_events.details_json` and not part of the frontend's read surface.
    """

    result: ActionResult
    details: dict[str, Any] | None = None
    game_event: GameEventMutation | None = None
    rng_audit: RngActionAudit | None = None
    rng_version: str | None = None


# The store locks the user's balance before checking the receipt or calling the mutator.
ServerActionMutator = Callable[[Session, BalanceRow, int], ActionMutation]


# Default prize catalog seeded for a user on first contact. Kept in store.py
# (not in a migration) since it is per-user, not per-database. Costs are
# Calibrated to the empirically adjusted v2 credit economy (migration 0005).
_DEFAULT_PRIZES: list[tuple[str, str, int]] = [
    ("p1", "Anime episode break", 36),
    ("p2", "Nice coffee shop trip", 72),
    ("p3", "Takeout night", 144),
    ("p4", "Nice dinner out with Rai", 288),
    ("p5", "Buy a new game", 720),
    ("p6", "Weekend getaway", 2160),
]


def _add_default_prizes(s: Session, username: str) -> None:
    s.add_all(PrizeRow(user_id=username, id=prize_id, name=name, cost=cost) for prize_id, name, cost in _DEFAULT_PRIZES)


class SqlStore:
    """Shared-schema store; one engine per process, every method takes `username`."""

    def __init__(self, database_url: str) -> None:
        url = make_url(database_url)
        if url.drivername == "postgresql":
            url = url.set(drivername="postgresql+psycopg")
        self._engine: Engine = create_engine(url)
        _run_alembic_migrations(self._engine)
        self._Session = sessionmaker(bind=self._engine, expire_on_commit=False)

    def state_dump(self, username: str) -> StateDump:
        """Return the full canonical state for `username` — same shape as
        `state_snapshots.decoded_json`. The frontend's `GET /state`
        returns this verbatim. Lazily seeds the user on first call."""
        with self._Session() as s, s.begin():
            balance = self._lock_user_balance(s, username)
            return self._state_dump(s, balance)

    def list_known_users(self) -> list[str]:
        """All usernames the store has ever seeded (one balance row apiece)."""
        with self._Session() as s:
            return sorted(s.scalars(select(BalanceRow.user_id)).all())

    def user_exists(self, username: str) -> bool:
        """Whether `username` already has a balance row (i.e. has been seeded)."""
        with self._Session() as s:
            return s.get(BalanceRow, username) is not None

    def casino_stats(self, username: str) -> CasinoStats:
        """Aggregate server-resolved `game_events` into per-game / per-wager-type
        and per-UTC-day buckets. `client_reported` rows are excluded — their
        `outcome` payload shape is not guaranteed (legacy SQLite era)."""
        with self._Session() as s:
            rows = list(
                s.scalars(
                    select(GameEventRow)
                    .where(GameEventRow.user_id == username, GameEventRow.source == "server_resolved")
                    .order_by(GameEventRow.id)
                ).all()
            )
        events = [game_event_from_row(row) for row in rows]
        return CasinoStats(
            username=username,
            since_date=SERVER_RESOLVED_SINCE_DATE,
            event_count=len(events),
            games=aggregate_games(events),
        )

    def run_server_action(
        self,
        *,
        username: str,
        client_action_id: str,
        action_type: str,
        mutator: ServerActionMutator,
        snapshot_reason: str | None = None,
        snapshot_note: str | None = None,
    ) -> ActionResult:
        """Run one idempotent, server-authoritative mutation for `username`.

        Idempotency: if a `ledger_events` row with this `(user_id,
        client_action_id)` already exists, the prior result is returned
        without replaying the mutation. Persistence: the mutation, ledger
        insert, optional `game_events` row, and optional `state_snapshots`
        row commit in one transaction; either all land or none do.
        """
        with self._Session() as s, s.begin():
            balance = self._lock_user_balance(s, username)
            existing = s.scalar(
                select(LedgerEventRow).where(
                    LedgerEventRow.user_id == username, LedgerEventRow.client_action_id == client_action_id
                )
            )
            if existing is not None:
                return _ACTION_RESULT_ADAPTER.validate_json(existing.result_json)

            now_ms = int(time.time() * 1000)
            before_credits = balance.credits
            before_tokens = balance.tokens

            if snapshot_reason is not None:
                s.add(self._snapshot_row(s, balance, snapshot_reason, now_ms, snapshot_note))

            mutation = mutator(s, balance, now_ms)

            after_credits = balance.credits
            after_tokens = balance.tokens

            result_json = mutation.result.model_dump_json()
            details_json = canonical_json(mutation.details or {})
            event_row = LedgerEventRow(
                user_id=username,
                client_action_id=client_action_id,
                server_at_ms=now_ms,
                action_type=action_type,
                source="server_action",
                rules_version=RULES_VERSION,
                rng_version=mutation.rng_version,
                credits_before=before_credits,
                credits_after=after_credits,
                tokens_before=before_tokens,
                tokens_after=after_tokens,
                details_json=details_json,
                result_json=result_json,
            )
            s.add(event_row)

            game_event_row: GameEventRow | None = None
            if mutation.game_event is not None:
                game_event_row = self._game_event_row(
                    username=username,
                    client_event_id=client_action_id,
                    server_at_ms=now_ms,
                    event=mutation.game_event,
                    credits_before=before_credits,
                    credits_after=after_credits,
                    tokens_before=before_tokens,
                    tokens_after=after_tokens,
                    rng_version=mutation.rng_version,
                )
                s.add(game_event_row)

            s.flush()
            if mutation.rng_audit is not None:
                self._persist_rng_audit(
                    s=s,
                    username=username,
                    client_action_id=client_action_id,
                    server_at_ms=now_ms,
                    ledger_event_id=event_row.id,
                    game_event_id=game_event_row.id if game_event_row is not None else None,
                    audit=mutation.rng_audit,
                )

        return mutation.result

    def replace_state_for_import(self, s: Session, balance: BalanceRow, data: ImportData) -> None:
        """Wipe sessions/prizes/prize_log + reset balance for `username`, then
        populate from the import payload. Must be called from within a
        `run_server_action` mutator (the surrounding transaction guarantees
        atomicity).
        """
        username = balance.user_id
        s.execute(delete(SessionRow).where(SessionRow.user_id == username))
        s.execute(delete(PrizeRow).where(PrizeRow.user_id == username))
        s.execute(delete(PrizeLogRow).where(PrizeLogRow.user_id == username))
        # str() first — Decimal(float) would drag in binary-float artifacts.
        balance.credits = millis_from_credits(Decimal(str(data.credits)))
        balance.tokens = data.tokens

        for session in data.sessions:
            s.add(
                SessionRow(
                    id=session.id or f"imported-{uuid.uuid4()}",
                    user_id=username,
                    subject=session.subject,
                    seconds=session.seconds,
                    ended_at_ms=session.ended_at_ms,
                )
            )

        if data.prizes is None:
            _add_default_prizes(s, username)
        else:
            for prize in data.prizes:
                s.add(PrizeRow(id=prize.id or f"p-{uuid.uuid4()}", user_id=username, name=prize.name, cost=prize.cost))

        for entry in data.prize_log or []:
            s.add(
                PrizeLogRow(
                    id=entry.id or f"imported-redemption-{uuid.uuid4()}",
                    user_id=username,
                    name=entry.name,
                    cost=entry.cost,
                    at_ms=entry.at_ms,
                )
            )

    def replace_state_for_reset(self, s: Session, balance: BalanceRow) -> None:
        """Wipe sessions/prize_log for `username`, zero their balance and
        streak state, keep their prize catalog."""
        username = balance.user_id
        s.execute(delete(SessionRow).where(SessionRow.user_id == username))
        s.execute(delete(PrizeLogRow).where(PrizeLogRow.user_id == username))
        balance.credits = 0
        balance.tokens = 0
        credit_state = get_or_create_credit_state(s, username)
        credit_state.streak_days = 0
        credit_state.last_qualifying_date = None
        credit_state.rest_days_used = 0
        credit_state.last_first_bonus_date = None

    def _lock_user_balance(self, s: Session, username: str) -> BalanceRow:
        """Serialize this user's state reads and actions, including concurrent first use."""
        balance = s.get(BalanceRow, username, with_for_update=True)
        if balance is not None:
            return balance

        created = s.scalars(
            insert(BalanceRow)
            .values(user_id=username, credits=0, tokens=0)
            .on_conflict_do_nothing(index_elements=[BalanceRow.user_id])
            .returning(BalanceRow)
        ).one_or_none()
        if created is None:
            # The other transaction seeded the catalog. Lock its committed balance before reading the ledger.
            return s.get_one(BalanceRow, username, with_for_update=True)

        s.add(CreditStateRow(user_id=username, streak_days=0, rest_days_used=0))
        _add_default_prizes(s, username)
        s.flush()
        return created

    def _state_dump(self, s: Session, balance: BalanceRow) -> StateDump:
        username = balance.user_id
        credit_state = get_or_create_credit_state(s, username)
        changelog_ack = get_or_create_ack(s, username)
        today = pacific_date(int(time.time() * 1000))
        today_iso = today.isoformat()
        sessions = s.scalars(
            select(SessionRow).where(SessionRow.user_id == username).order_by(SessionRow.ended_at_ms.desc())
        ).all()
        prizes = s.scalars(select(PrizeRow).where(PrizeRow.user_id == username).order_by(PrizeRow.id)).all()
        prize_log = s.scalars(
            select(PrizeLogRow).where(PrizeLogRow.user_id == username).order_by(PrizeLogRow.at_ms.desc())
        ).all()
        return StateDump(
            balance=BalanceRead(credits_millis=balance.credits, tokens=balance.tokens),
            credit_state=CreditStateRead(
                streak_days=credit_state.streak_days,
                streak_bonus_percent=streak_bonus_percent(credit_state.streak_days),
                rest_days_available=rest_days_available(credit_state.streak_days, credit_state.rest_days_used),
                daily_bonus_claimed_today=credit_state.last_first_bonus_date == today_iso,
                today_study_seconds=day_study_seconds(s, username, today),
                daily_bonus_threshold_seconds=DAILY_STREAK_STUDY_THRESHOLD_SECONDS,
                daily_bonus_credits=int(DAILY_FIRST_BONUS),
                pending_bonus_percent=streak_bonus_percent(pending_streak_days(credit_state, today)),
            ),
            changelog_unacked=entries_after(changelog_ack.last_acked_id),
            sessions=[
                SessionRead(id=row.id, subject=row.subject, seconds=row.seconds, ended_at_ms=row.ended_at_ms)
                for row in sessions
            ],
            prizes=[PrizeRead(id=row.id, name=row.name, cost=row.cost) for row in prizes],
            prize_log=[PrizeLogRead(id=row.id, name=row.name, cost=row.cost, at_ms=row.at_ms) for row in prize_log],
        )

    def _snapshot_row(
        self, s: Session, balance: BalanceRow, reason: str, now_ms: int, note: str | None
    ) -> StateSnapshotRow:
        return StateSnapshotRow(
            user_id=balance.user_id,
            server_at_ms=now_ms,
            reason=reason,
            decoded_json=self._state_dump(s, balance).model_dump_json(),
            note=note,
        )

    def _game_event_row(
        self,
        *,
        username: str,
        client_event_id: str,
        server_at_ms: int,
        event: GameEventMutation,
        credits_before: int,
        credits_after: int,
        tokens_before: int,
        tokens_after: int,
        rng_version: str | None,
    ) -> GameEventRow:
        return GameEventRow(
            user_id=username,
            client_event_id=client_event_id,
            server_at_ms=server_at_ms,
            occurred_at_ms=server_at_ms,
            game=event.game,
            event_type="settle",
            source="server_resolved",
            wager_credits=event.wager_credits,
            payout_tokens=event.payout_tokens,
            credits_before=credits_before,
            credits_after=credits_after,
            tokens_before=tokens_before,
            tokens_after=tokens_after,
            server_credits=credits_after,
            server_tokens=tokens_after,
            outcome_json=event.outcome.model_dump_json(),
            rules_version=RULES_VERSION,
            rng_version=rng_version,
        )

    def _persist_rng_audit(
        self,
        *,
        s: Session,
        username: str,
        client_action_id: str,
        server_at_ms: int,
        ledger_event_id: int,
        game_event_id: int | None,
        audit: RngActionAudit,
    ) -> None:
        action_row = RngActionAuditRow(
            user_id=username,
            client_action_id=client_action_id,
            ledger_event_id=ledger_event_id,
            game_event_id=game_event_id,
            server_at_ms=server_at_ms,
            rng_version=audit.rng_version,
            rng_key_id=audit.rng_key_id,
            seed_material_json=audit.seed_material_json,
            seed_digest_hex=audit.seed_digest_hex,
        )
        s.add(action_row)
        s.flush()
        s.refresh(action_row)
        for call in audit.calls:
            s.add(
                RngCallAuditRow(
                    action_audit_id=action_row.id,
                    user_id=username,
                    client_action_id=client_action_id,
                    call_index=call.call_index,
                    purpose=call.purpose,
                    method=call.method,
                    parameters_json=canonical_json(call.parameters),
                    result_json=canonical_json(call.result),
                )
            )
