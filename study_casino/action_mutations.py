"""Mutator helpers shared by the Study Casino action routes."""

import uuid
from typing import Literal

from sqlalchemy.orm import Session

from study_casino.credit_award import MILLIS_PER_CREDIT, base_session_credits, millis_from_credits
from study_casino.events import BlackjackOutcome, BlackjackSettlementOutcome, GameEventMutation
from study_casino.games import (
    GameSettlement,
    dealer_play,
    draw_cards,
    dump_cards,
    hand_value,
    load_cards,
    public_blackjack_state,
    settle_blackjack,
)
from study_casino.models import BalanceRow, BlackjackHandRow, HandStatus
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
    current_wager = int(row.current_wager_credits)
    settlement: GameSettlement[BlackjackSettlementOutcome] | None = None

    match move:
        case "hit":
            drawn, shoe = draw_cards(shoe, 1)
            player = [*player, *drawn]
            if hand_value(player) > 21:
                settlement = settle_blackjack(player, dealer, current_wager)
            elif hand_value(player) == 21:
                dealer, shoe = dealer_play(dealer, shoe)
                settlement = settle_blackjack(player, dealer, current_wager)
        case "stand":
            dealer, shoe = dealer_play(dealer, shoe)
            settlement = settle_blackjack(player, dealer, current_wager)
        case "double":
            if len(player) != 2:
                raise ActionRejectedError("blackjack_double", "double is only available on the first two cards")
            debit_wager(balance, current_wager)
            current_wager *= 2
            drawn, shoe = draw_cards(shoe, 1)
            player = [*player, *drawn]
            if hand_value(player) <= 21:
                dealer, shoe = dealer_play(dealer, shoe)
            settlement = settle_blackjack(player, dealer, current_wager)

    status: HandStatus = "done" if settlement is not None else "playing"
    if settlement is not None and settlement.payout_tokens:
        balance.tokens += settlement.payout_tokens

    row.status = status
    row.updated_at_ms = now_ms
    row.current_wager_credits = current_wager
    row.shoe_json = dump_cards(shoe)
    row.player_json = dump_cards(player)
    row.dealer_json = dump_cards(dealer)
    row.result_json = settlement.outcome.model_dump_json() if settlement else None

    result = public_blackjack_state(
        hand_id=hand_id, status=status, player=player, dealer=dealer, current_wager=current_wager, settlement=settlement
    )
    game_event: GameEventMutation | None = None
    if settlement is not None:
        game_event = GameEventMutation(
            game="blackjack",
            wager_credits=current_wager,
            payout_tokens=settlement.payout_tokens,
            outcome=BlackjackOutcome(
                **settlement.outcome.model_dump(),
                initial_wager=row.wager_credits,
                doubled=current_wager > row.wager_credits,
            ),
        )
    return ActionMutation(result=result, details={"hand_id": hand_id, "move": move}, game_event=game_event)
