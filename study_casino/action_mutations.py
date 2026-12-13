"""Mutator helpers shared by the Study Casino action routes."""

import uuid
from typing import Literal

from sqlalchemy.orm import Session

from study_casino.actions import BlackjackHandStateResult, BlackjackSettlement
from study_casino.credit_award import MILLIS_PER_CREDIT, base_session_credits, millis_from_credits
from study_casino.events import BlackjackOutcome, Card, GameEventMutation
from study_casino.games import dump_cards, hand_value, load_cards, settle_blackjack
from study_casino.models import BalanceRow, BlackjackHandRow, PrizeRow, SessionRow
from study_casino.rng import RngActionAudit
from study_casino.store import ActionMutation, ActionRejectedError

_BLACKJACK_HAND_NAMESPACE = uuid.UUID("4d19699a-09bd-42e4-ae00-c5bc10d39683")


def debit_wager(balance: BalanceRow, wager_credits: int) -> None:
    """Validate a whole-credit wager and debit the locked balance in millicredits."""
    if wager_credits <= 0:
        raise ActionRejectedError("invalid_wager", "wager must be positive")
    if balance.credits < wager_credits * MILLIS_PER_CREDIT:
        raise ActionRejectedError(
            "insufficient_credits", f"need {wager_credits} credits; have {balance.credits / MILLIS_PER_CREDIT:g}"
        )
    balance.credits -= wager_credits * MILLIS_PER_CREDIT


def add_session(
    s: Session, balance: BalanceRow, session_id: str, *, subject: str, seconds: int, ended_at_ms: int
) -> None:
    if s.get(SessionRow, (balance.user_id, session_id)) is not None:
        raise ActionRejectedError("session_id", "session id already exists")
    # Even a zero-duration completion must check the ID, but leaves no row.
    if seconds > 0:
        s.add(
            SessionRow(
                id=session_id, user_id=balance.user_id, subject=subject, seconds=seconds, ended_at_ms=ended_at_ms
            )
        )


def require_session(s: Session, balance: BalanceRow, session_id: str) -> SessionRow:
    row = s.get(SessionRow, (balance.user_id, session_id))
    if row is None:
        raise ActionRejectedError("session", "completed session not found")
    return row


def require_prize(s: Session, balance: BalanceRow, prize_id: str) -> PrizeRow:
    row = s.get(PrizeRow, (balance.user_id, prize_id))
    if row is None:
        raise ActionRejectedError("prize", "prize not found")
    return row


def session_millis(seconds: int) -> int:
    """Base (unmultiplied) credit value of a session, in millicredits."""
    return millis_from_credits(base_session_credits(seconds))


def blackjack_hand_id(username: str, client_action_id: str) -> str:
    return f"bj-{uuid.uuid5(_BLACKJACK_HAND_NAMESPACE, f'{username}:{client_action_id}')}"


def mutate_blackjack_step(
    s: Session, balance: BalanceRow, hand_id: str, move: Literal["hit", "stand", "double"], now_ms: int
) -> ActionMutation:
    row = s.get(BlackjackHandRow, (balance.user_id, hand_id))
    if row is None or row.status != "playing":
        raise ActionRejectedError("blackjack_hand", "active blackjack hand not found")
    shoe = load_cards(row.shoe_json)
    player = load_cards(row.player_json)
    dealer = load_cards(row.dealer_json)
    if move == "double":
        if len(player) != 2:
            raise ActionRejectedError("blackjack_double", "double is only available on the first two cards")
        debit_wager(balance, row.current_wager_credits)
        row.current_wager_credits *= 2
    if move != "stand":
        player.append(shoe.pop())
    value = hand_value(player)
    done = move != "hit" or value >= 21
    if done and value <= 21:
        while hand_value(dealer) < 17:
            dealer.append(shoe.pop())
    return record_blackjack_hand(row, balance, now_ms, shoe, player, dealer, done=done, move=move)


def record_blackjack_hand(
    row: BlackjackHandRow,
    balance: BalanceRow,
    now_ms: int,
    shoe: list[Card],
    player: list[Card],
    dealer: list[Card],
    *,
    done: bool,
    move: Literal["hit", "stand", "double"] | None = None,
    rng_audit: RngActionAudit | None = None,
) -> ActionMutation:
    current_wager = row.current_wager_credits
    row.updated_at_ms = now_ms
    row.status = "done" if done else "playing"
    row.shoe_json = dump_cards(shoe)
    row.player_json = dump_cards(player)
    row.dealer_json = dump_cards(dealer)
    game_event = None
    public_settlement = None
    if done:
        settlement = settle_blackjack(player, dealer, current_wager)
        outcome = settlement.outcome.model_dump()
        public_settlement = BlackjackSettlement(**outcome, payout_tokens=settlement.payout_tokens)
        balance.tokens += settlement.payout_tokens
        row.result_json = settlement.outcome.model_dump_json()
        game_event = GameEventMutation(
            game="blackjack",
            wager_credits=current_wager,
            payout_tokens=settlement.payout_tokens,
            outcome=BlackjackOutcome(
                **outcome, initial_wager=row.wager_credits, doubled=current_wager > row.wager_credits
            ),
        )
    visible_dealer = dealer if done else dealer[:1]
    return ActionMutation(
        result=BlackjackHandStateResult(
            hand_id=row.id,
            phase=row.status,
            current_wager=current_wager,
            player_cards=player,
            dealer_cards=visible_dealer,
            player_value=hand_value(player),
            dealer_value=hand_value(visible_dealer),
            settlement=public_settlement,
        ),
        details={"hand_id": row.id, "move": move} if move else {"hand_id": row.id, "wager_credits": row.wager_credits},
        game_event=game_event,
        rng_audit=rng_audit,
    )
