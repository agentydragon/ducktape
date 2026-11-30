"""HTTP-surface tests for the casino backend: sessions, credits, prizes, import/reset and WebSocket."""

from __future__ import annotations

import time
from pathlib import Path

import pytest
import pytest_bazel
from fastapi.testclient import TestClient

from study_casino.app import create_app
from study_casino.app_fixtures import BASE_MS, TEST_RNG_SECRET, grant_credits, grant_tokens, make_settings
from study_casino.config import Settings

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

pytest_plugins = ("study_casino.app_fixtures",)


_DAY_MS = 24 * 3600 * 1000


def _complete_session(client: TestClient, action_id: str, ended_at_ms: int, minutes: int = 10) -> dict:
    r = client.post(
        "/actions/session/complete",
        json={
            "client_action_id": action_id,
            "subject": "Streak",
            "start_time_ms": ended_at_ms - minutes * 60 * 1000,
            "paused_duration_ms": 0,
            "ended_at_ms": ended_at_ms,
        },
    )
    assert r.status_code == 200, r.text
    result = r.json()["result"]
    assert isinstance(result, dict)
    return result


def test_healthz(client: TestClient) -> None:
    r = client.get("/healthz")
    assert r.status_code == 200
    assert r.json() == {"ok": True}


def test_deployment_reports_commit_from_runtime_image_tag(
    tmp_path: Path, db_url: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("STUDY_CASINO_IMAGE_TAG", "devel-20260521192052-4ab4c77")
    with TestClient(create_app(make_settings(tmp_path, db_url))) as c:
        r = c.get("/deployment")
    assert r.status_code == 200
    assert r.json() == {
        "image_tag": "devel-20260521192052-4ab4c77",
        "source_commit": "4ab4c77",
        "source_commit_url": "https://github.com/agentydragon/ducktape/commit/4ab4c77",
    }


def test_index_html_bypasses_conditional_static_cache(tmp_path: Path, db_url: str) -> None:
    dist = tmp_path / "dist"
    dist.mkdir()
    (dist / "index.html").write_text("<!doctype html><div id='root'></div>", encoding="utf-8")
    settings = Settings(database_url=db_url, frontend_dist_dir=dist, rng_secret=TEST_RNG_SECRET)
    with TestClient(create_app(settings)) as c:
        r = c.get("/", headers={"If-None-Match": '"stale"', "If-Modified-Since": "Sun, 01 Jan 2099 00:00:00 GMT"})
    assert r.status_code == 200
    assert r.headers["cache-control"] == "no-store"
    assert "etag" not in r.headers
    assert "last-modified" not in r.headers
    assert r.text == "<!doctype html><div id='root'></div>"


def test_changelog_ack_advances_cursor(client: TestClient) -> None:
    latest = client.get("/state").json()["changelog_unacked"][-1]["id"]
    r = client.post("/actions/changelog/ack", json={"client_action_id": "clog-1", "last_id": latest})
    assert r.status_code == 200, r.text
    assert r.json()["result"]["acked_through"] == latest
    assert client.get("/state").json()["changelog_unacked"] == []

    # Acking an already-acked (older) id never rewinds the cursor.
    r = client.post("/actions/changelog/ack", json={"client_action_id": "clog-2", "last_id": 1})
    assert r.json()["result"]["acked_through"] == latest
    assert client.get("/state").json()["changelog_unacked"] == []


def test_changelog_ack_unknown_id_returns_409(client: TestClient) -> None:
    r = client.post("/actions/changelog/ack", json={"client_action_id": "clog-bad", "last_id": 999})
    assert r.status_code == 409
    assert r.json()["detail"]["rule"] == "changelog"


def test_session_complete_inserts_row_and_grants_credits(client: TestClient) -> None:
    r = client.post(
        "/actions/session/complete",
        json={
            "client_action_id": "complete-1",
            "subject": "Biochem",
            "start_time_ms": BASE_MS,
            "paused_duration_ms": 0,
            "ended_at_ms": BASE_MS + 25 * 60 * 1000,
        },
    )
    assert r.status_code == 200, r.text
    result = r.json()["result"]
    assert result["seconds"] == 25 * 60
    # First live session of the day: streak day 1 (+1%) + 30-credit daily
    # bonus → (25 + 30) × 1.01 = 55.55 credits = 55550 millis.
    assert result["streak_days"] == 1
    assert result["streak_bonus_percent"] == 1
    assert result["daily_bonus_millis"] == 30300
    assert result["credits_earned_millis"] == 55550

    state = client.get("/state").json()
    assert state["balance"]["credits_millis"] == 55550
    assert state["credit_state"]["streak_days"] == 1
    assert len(state["sessions"]) == 1
    assert state["sessions"][0]["subject"] == "Biochem"


def test_session_complete_with_paused_duration_subtracts_pause_time(client: TestClient) -> None:
    """A 30-minute wall clock with a 5-minute pause should yield 25 minutes."""
    start = BASE_MS
    r = client.post(
        "/actions/session/complete",
        json={
            "client_action_id": "complete-paused",
            "subject": "Pharmacology",
            "start_time_ms": start,
            "paused_duration_ms": 5 * 60 * 1000,
            "ended_at_ms": start + 30 * 60 * 1000,
        },
    )
    assert r.status_code == 200, r.text
    assert r.json()["result"]["seconds"] == 25 * 60


def test_session_complete_zero_seconds_writes_no_session_row(client: TestClient) -> None:
    """An accidental same-instant complete shouldn't pollute the sessions table."""
    r = client.post(
        "/actions/session/complete",
        json={
            "client_action_id": "complete-instant",
            "subject": "X",
            "start_time_ms": BASE_MS,
            "paused_duration_ms": 0,
            "ended_at_ms": BASE_MS,
        },
    )
    assert r.status_code == 200, r.text
    assert r.json()["result"]["credits_earned_millis"] == 0
    assert client.get("/state").json()["sessions"] == []


def test_session_complete_is_idempotent(client: TestClient) -> None:
    body = {
        "client_action_id": "complete-idem",
        "subject": "Anatomy",
        "start_time_ms": BASE_MS,
        "paused_duration_ms": 0,
        "ended_at_ms": BASE_MS + 10 * 60 * 1000,
    }
    first = client.post("/actions/session/complete", json=body).json()
    second = client.post("/actions/session/complete", json=body).json()
    assert second == first
    # Awarded once: (10 + 30 daily bonus) × 1.01 — the retry must not re-award.
    assert client.get("/state").json()["balance"]["credits_millis"] == 40400


def test_session_edit_and_delete_adjust_credits(client: TestClient) -> None:
    grant_credits(client, 30)
    state = client.get("/state").json()
    sid = state["sessions"][0]["id"]

    edit = client.post(
        "/actions/session/edit", json={"client_action_id": "edit-1", "session_id": sid, "seconds": 10 * 60}
    )
    assert edit.status_code == 200, edit.text
    assert edit.json()["result"]["credits_delta_millis"] == -20000
    assert client.get("/state").json()["balance"]["credits_millis"] == 10000

    delete = client.post("/actions/session/delete", json={"client_action_id": "del-1", "session_id": sid})
    assert delete.status_code == 200, delete.text
    assert client.get("/state").json()["sessions"] == []
    assert client.get("/state").json()["balance"]["credits_millis"] == 0


def test_streak_grows_on_consecutive_days_and_multiplies_awards(client: TestClient) -> None:
    day1 = _complete_session(client, "streak-d1", BASE_MS)
    assert day1["streak_days"] == 1
    assert day1["credits_earned_millis"] == 40400  # (10 + 30 bonus) × 1.01
    day2 = _complete_session(client, "streak-d2", BASE_MS + _DAY_MS)
    assert day2["streak_days"] == 2
    assert day2["credits_earned_millis"] == 40800  # (10 + 30 bonus) × 1.02


def test_daily_bonus_fires_once_per_day(client: TestClient) -> None:
    first = _complete_session(client, "bonus-1", BASE_MS)
    assert first["daily_bonus_millis"] == 30300
    second = _complete_session(client, "bonus-2", BASE_MS + 3_600_000)
    assert second["daily_bonus_millis"] == 0
    assert second["credits_earned_millis"] == 10100  # 10 × 1.01, no second bonus


def test_streak_resets_after_gap_without_rest_days(client: TestClient) -> None:
    _complete_session(client, "gap-d1", BASE_MS)
    day4 = _complete_session(client, "gap-d4", BASE_MS + 3 * _DAY_MS)
    assert day4["streak_days"] == 1
    assert day4["streak_bonus_percent"] == 1


def test_sub_threshold_session_earns_fractional_credits_without_streak(client: TestClient) -> None:
    result = _complete_session(client, "tiny-1", BASE_MS, minutes=4)
    assert result["streak_days"] == 0
    assert result["daily_bonus_millis"] == 0
    assert result["credits_earned_millis"] == 4000
    assert client.get("/state").json()["credit_state"]["streak_days"] == 0


def test_state_reflects_todays_live_session(client: TestClient) -> None:
    """A session completed 'now' shows up in today's credit_state: bonus
    claimed, today's seconds counted, and pending == current percent."""
    _complete_session(client, "today-live", int(time.time() * 1000))
    cs = client.get("/state").json()["credit_state"]
    assert cs["daily_bonus_claimed_today"] is True
    assert cs["today_study_seconds"] == 10 * 60
    assert cs["streak_days"] == 1
    assert cs["streak_bonus_percent"] == 1
    assert cs["pending_bonus_percent"] == 1  # today already qualified — nothing further pending


def test_add_past_session_earns_credits_without_streak_effects(client: TestClient) -> None:
    grant_credits(client, 30)  # 30-minute backfill — over the daily threshold
    state = client.get("/state").json()
    assert state["balance"]["credits_millis"] == 30000
    assert state["credit_state"]["streak_days"] == 0
    assert state["credit_state"]["daily_bonus_claimed_today"] is False


def test_convert_credits_to_tokens(client: TestClient) -> None:
    grant_credits(client, 10)
    r = client.post("/actions/convert", json={"client_action_id": "conv-1", "amount": 4})
    assert r.status_code == 200, r.text
    state = client.get("/state").json()
    assert state["balance"] == {"credits_millis": 6000, "tokens": 4}


def test_convert_insufficient_credits_returns_409(client: TestClient) -> None:
    r = client.post("/actions/convert", json={"client_action_id": "conv-bad", "amount": 5})
    assert r.status_code == 409
    assert r.json()["detail"]["rule"] == "insufficient_credits"


def test_prize_create_and_delete(client: TestClient) -> None:
    create = client.post("/actions/prize/create", json={"client_action_id": "prize-c-1", "name": "Mocha", "cost": 45})
    assert create.status_code == 200, create.text
    prize_id = create.json()["result"]["prize_id"]

    state = client.get("/state").json()
    assert any(p["id"] == prize_id and p["name"] == "Mocha" for p in state["prizes"])

    delete = client.post("/actions/prize/delete", json={"client_action_id": "prize-d-1", "prize_id": prize_id})
    assert delete.status_code == 200, delete.text
    state = client.get("/state").json()
    assert not any(p["id"] == prize_id for p in state["prizes"])


def test_prize_delete_unknown_returns_409(client: TestClient) -> None:
    r = client.post("/actions/prize/delete", json={"client_action_id": "del-missing", "prize_id": "nope"})
    assert r.status_code == 409
    assert r.json()["detail"]["rule"] == "prize"


def test_prize_redeem_writes_log_and_subtracts_tokens(client: TestClient) -> None:
    prizes = client.get("/state").json()["prizes"]
    assert prizes
    prize = prizes[0]
    grant_tokens(client, prize["cost"] + 1)

    r = client.post("/actions/prize/redeem", json={"client_action_id": "redeem-1", "prize_id": prize["id"]})
    assert r.status_code == 200, r.text

    state = client.get("/state").json()
    assert state["balance"]["tokens"] == 1
    assert len(state["prize_log"]) == 1
    assert state["prize_log"][0]["name"] == prize["name"]
    assert state["prize_log"][0]["cost"] == prize["cost"]


def test_redeem_insufficient_tokens_returns_409(client: TestClient) -> None:
    prizes = client.get("/state").json()["prizes"]
    assert prizes
    r = client.post("/actions/prize/redeem", json={"client_action_id": "redeem-broke", "prize_id": prizes[0]["id"]})
    assert r.status_code == 409
    assert r.json()["detail"]["rule"] == "insufficient_tokens"


def test_import_replaces_state_and_writes_snapshot(client: TestClient) -> None:
    grant_credits(client, 7)  # so there's something for the snapshot to capture

    r = client.post(
        "/actions/import",
        json={
            "client_action_id": "import-1",
            "data": {
                "credits": 0,
                "tokens": 5,
                "sessions": [{"id": "imp-1", "subject": "Imported", "seconds": 60, "ended_at_ms": BASE_MS}],
                "prizes": [{"id": "p-imp", "name": "Imported prize", "cost": 9}],
                "prize_log": [],
            },
        },
    )
    assert r.status_code == 200, r.text

    state = client.get("/state").json()
    assert state["balance"] == {"credits_millis": 0, "tokens": 5}
    assert [s["id"] for s in state["sessions"]] == ["imp-1"]
    assert [p["id"] for p in state["prizes"]] == ["p-imp"]


def test_reset_zeroes_balance_keeps_prizes(client: TestClient) -> None:
    grant_credits(client, 7)
    before = client.get("/state").json()
    r = client.post("/actions/reset", json={"client_action_id": "reset-1"})
    assert r.status_code == 200, r.text
    state = client.get("/state").json()
    assert state["balance"] == {"credits_millis": 0, "tokens": 0}
    assert state["sessions"] == []
    assert state["prizes"] == before["prizes"]


def test_ws_emits_state_changed_on_connect(client: TestClient) -> None:
    """The server pings every newly-connected tab so it does an initial /state fetch."""
    with client.websocket_connect("/ws") as ws:
        msg = ws.receive_json()
    assert msg == {"type": "state_changed"}


def test_ws_broadcasts_state_changed_after_action(tmp_path: Path, db_url: str) -> None:
    app = create_app(make_settings(tmp_path, db_url))
    with TestClient(app) as client, client.websocket_connect("/ws") as ws1, client.websocket_connect("/ws") as ws2:
        # Drain bootstrap pings.
        ws1.receive_json()
        ws2.receive_json()

        client.post(
            "/actions/session/add-past",
            json={"client_action_id": "broadcast-1", "subject": "Test", "seconds": 60, "ended_at_ms": BASE_MS},
        )

        for ws in (ws1, ws2):
            msg = ws.receive_json()
            assert msg == {"type": "state_changed"}


if __name__ == "__main__":
    pytest_bazel.main()
