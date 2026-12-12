"""HTTP-surface tests for casino game endpoints: spins, RNG audits and stats."""

from __future__ import annotations

import json
from collections.abc import Callable
from pathlib import Path

import pytest
import pytest_bazel
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select
from sqlalchemy.orm import Session

from study_casino.app import create_app
from study_casino.app_fixtures import TEST_RNG_SECRET, grant_credits, make_settings, rng_audit_rows
from study_casino.events import Card
from study_casino.games import RNG_VERSION, load_cards, make_shoe, spin_roulette
from study_casino.models import BlackjackHandRow, GameEventRow, LedgerEventRow
from study_casino.rng import AuditedRandom

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

pytest_plugins = ("study_casino.app_fixtures",)


def test_slots_spin_writes_game_event(client: TestClient, db_url: str) -> None:
    grant_credits(client, 5)
    r = client.post("/casino/slots/spin", json={"client_action_id": "slots-1", "wager_credits": 1})
    assert r.status_code == 200, r.text

    with Session(create_engine(db_url)) as s:
        ledger = s.scalars(select(LedgerEventRow).where(LedgerEventRow.client_action_id == "slots-1")).one()
        game = s.scalars(select(GameEventRow).where(GameEventRow.client_event_id == "slots-1")).one()
    assert ledger.action_type == "casino.slots.spin"
    audit, _ = rng_audit_rows(db_url, "slots-1")
    assert audit is not None
    assert (audit.ledger_event_id, audit.game_event_id) == (ledger.id, game.id)
    assert game.source == "server_resolved"
    assert game.rng_version == ledger.rng_version == audit.rng_version == RNG_VERSION
    assert game.server_at_ms == game.occurred_at_ms == ledger.server_at_ms == audit.server_at_ms
    assert game.credits_before == ledger.credits_before == 5000
    assert game.credits_after == ledger.credits_after == 4000
    assert game.tokens_after == ledger.tokens_after == game.payout_tokens

    state = client.get("/state").json()
    assert state["balance"]["credits_millis"] == 4000


def test_roulette_spin_writes_replayable_rng_audit(tmp_path: Path, db_url: str) -> None:
    client = TestClient(create_app(make_settings(tmp_path, db_url, admin_users={"default"}, rng_key_id="test-rng-key")))
    grant_credits(client, 5)

    request = {"client_action_id": "roulette-audit", "wager_credits": 1, "bet_type": "red", "bet_number": None}
    r = client.post("/casino/roulette/spin", json=request)
    assert r.status_code == 200, r.text
    result = r.json()["result"]

    action, calls = rng_audit_rows(db_url, "roulette-audit")
    assert action is not None
    assert action.rng_version == RNG_VERSION
    assert action.rng_key_id == "test-rng-key"
    assert json.loads(action.seed_material_json)["request_body"] == request
    assert json.loads(calls[0].result_json)["value"] == result["result_index"]

    replay = AuditedRandom(
        secret=TEST_RNG_SECRET.encode(),
        rng_version=action.rng_version,
        rng_key_id=action.rng_key_id,
        seed_material_json=action.seed_material_json,
    )
    replayed = spin_roulette(1, "red", None, replay)
    assert replayed.outcome.result_index == result["result_index"]
    assert replayed.outcome.result_number == result["result_number"]


def test_slots_rng_audit_records_weighted_draws_and_retry_is_idempotent(tmp_path: Path, db_url: str) -> None:
    client = TestClient(create_app(make_settings(tmp_path, db_url, admin_users={"default"})))
    grant_credits(client, 5)

    request = {"client_action_id": "slots-audit", "wager_credits": 1}
    first = client.post("/casino/slots/spin", json=request)
    second = client.post("/casino/slots/spin", json=request)
    assert first.status_code == 200, first.text
    assert second.status_code == 200, second.text
    assert second.json() == first.json()

    action, calls = rng_audit_rows(db_url, "slots-audit")
    assert action is not None
    # One audited draw per reel, none repeated by the retry.
    assert [json.loads(call.result_json)["item_id"] for call in calls] == first.json()["result"]["symbols"]

    rejected = client.post("/casino/slots/spin", json={"client_action_id": "slots-rejected", "wager_credits": 999})
    assert rejected.status_code == 409
    rejected_action, rejected_calls = rng_audit_rows(db_url, "slots-rejected")
    assert rejected_action is None
    assert rejected_calls == []


def test_blackjack_deal_rng_audit_replays_stored_shoe(tmp_path: Path, db_url: str) -> None:
    client = TestClient(create_app(make_settings(tmp_path, db_url, admin_users={"default"})))
    grant_credits(client, 5)

    request = {"client_action_id": "bj-audit", "wager_credits": 1}
    r = client.post("/casino/blackjack/deal", json=request)
    assert r.status_code == 200, r.text
    hand_id = r.json()["result"]["hand_id"]

    action, calls = rng_audit_rows(db_url, "bj-audit")
    assert action is not None
    assert calls

    replay = AuditedRandom(
        secret=TEST_RNG_SECRET.encode(),
        rng_version=action.rng_version,
        rng_key_id=action.rng_key_id,
        seed_material_json=action.seed_material_json,
    )
    shoe = make_shoe(replay)
    engine = create_engine(db_url)
    with Session(engine) as s:
        row = s.get(BlackjackHandRow, ("default", hand_id))
        assert row is not None
        assert load_cards(row.shoe_json) == shoe[:-4]
        assert load_cards(row.player_json) == [shoe[-1], shoe[-3]]
        assert load_cards(row.dealer_json) == [shoe[-2], shoe[-4]]
    engine.dispose()


@pytest.mark.parametrize(
    ("ranks", "move", "dealer_value", "payout"),
    [
        ("A7KQ", None, 17, 3),
        ("675KQ", "double", 17, 4),
        ("579K7", "hit", 17, 2),
        ("Q7982", "stand", 17, 2),  # Dealer draws to 17.
        ("K7Q4K", "hit", 11, 0),  # Player busts. Dealer doesn't draw.
    ],
)
def test_blackjack_settles_once(
    client: TestClient,
    db_url: str,
    monkeypatch: pytest.MonkeyPatch,
    ranks: str,
    move: str | None,
    dealer_value: int,
    payout: int,
) -> None:
    # Cards in draw order. The dealer starts with a seven showing.
    shoe = [Card(rank=rank, suit="♠") for rank in reversed(ranks)]
    monkeypatch.setattr("study_casino.app.make_shoe", lambda rng: shoe.copy())
    grant_credits(client, 5)
    path = "/casino/blackjack/deal"
    body: dict[str, object] = {"client_action_id": "deal", "wager_credits": 1}
    response = client.post(path, json=body)
    hand = response.json()["result"]
    if move:
        assert hand["phase"] == "playing"
        assert len(hand["dealer_cards"]) == 1
        assert hand["dealer_value"] == 7
        assert hand["settlement"] is None
        path = f"/casino/blackjack/{move}"
        body = {"client_action_id": move, "hand_id": hand["hand_id"]}
        response = client.post(path, json=body)
        hand = response.json()["result"]
    assert hand["phase"] == "done"
    assert hand["dealer_value"] == dealer_value
    assert hand["settlement"]["payout_tokens"] == payout
    assert client.post(path, json=body).json() == response.json()
    with Session(create_engine(db_url)) as s:
        game = s.scalars(select(GameEventRow)).one()
        assert game.client_event_id == (move or "deal")
        assert game.rng_version == (None if move else RNG_VERSION)
        assert game.wager_credits == (2 if move == "double" else 1)
        assert json.loads(game.outcome_json)["doubled"] == (move == "double")
        assert game.tokens_after == game.payout_tokens == payout
    assert client.get("/state").json()["balance"]["tokens"] == payout


def test_casino_stats_counts_a_real_spin(client: TestClient) -> None:
    grant_credits(client, 5)
    r = client.post("/casino/slots/spin", json={"client_action_id": "stats-spin", "wager_credits": 1})
    assert r.status_code == 200, r.text

    body = client.get("/casino/stats").json()
    slots = next(g for g in body["games"] if g["game"] == "slots")
    assert slots["total"]["count"] == 1
    assert slots["total"]["wagered"] == 1
    assert len(slots["timeline"]) == 1
    assert slots["timeline"][0]["count"] == 1


def test_admin_casino_stats_returns_target_user_stats(admin_app: tuple[TestClient, Callable[[str], None]]) -> None:
    c, set_user = admin_app
    set_user("auragon")
    grant_credits(c, 5, action_id="auragon-stats-seed")
    r = c.post("/casino/slots/spin", json={"client_action_id": "auragon-spin", "wager_credits": 1})
    assert r.status_code == 200, r.text

    set_user("rai")
    r = c.get("/admin/casino/stats", params={"user": "auragon"})
    assert r.status_code == 200, r.text
    body = r.json()
    assert body["username"] == "auragon"
    assert body["event_count"] == 1


if __name__ == "__main__":
    pytest_bazel.main()
