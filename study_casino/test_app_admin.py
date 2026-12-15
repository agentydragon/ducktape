"""HTTP-surface tests for admin privileges and per-user isolation."""

from __future__ import annotations

import json
from collections.abc import Callable

import pytest_bazel
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select
from sqlalchemy.orm import Session

from study_casino.app_fixtures import BASE_MS, grant_credits, grant_tokens
from study_casino.models import LedgerEventRow

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

pytest_plugins = ("study_casino.app_fixtures",)


def test_users_have_isolated_state(admin_app: tuple[TestClient, Callable[[str], None]]) -> None:
    """Two users hitting the same shared-schema store see only their own balances."""
    client, set_user = admin_app

    set_user("alice")
    grant_credits(client, 50, action_id="alice-seed")
    assert client.get("/state").json()["balance"]["credits_millis"] == 50000

    set_user("bob")
    assert client.get("/state").json()["balance"]["credits_millis"] == 0
    grant_credits(client, 7, action_id="bob-seed")
    assert client.get("/state").json()["balance"]["credits_millis"] == 7000

    # Alice's balance is unchanged by bob's activity.
    set_user("alice")
    assert client.get("/state").json()["balance"]["credits_millis"] == 50000


def test_session_ids_belong_to_the_user_even_for_zero_duration_completions(
    admin_app: tuple[TestClient, Callable[[str], None]],
) -> None:
    client, set_user = admin_app
    shared = {"session_id": "same-id", "subject": "Study", "ended_at_ms": BASE_MS}
    past = {**shared, "client_action_id": "add", "seconds": 60}
    set_user("alice")
    assert client.post("/actions/session/add-past", json=past).status_code == 200
    zero = {**shared, "client_action_id": "finish", "start_time_ms": BASE_MS, "paused_duration_ms": 0}
    duplicate = client.post("/actions/session/complete", json=zero)
    assert duplicate.status_code == 409
    assert duplicate.json()["detail"]["rule"] == "session_id"

    set_user("bob")
    delete = {"session_id": "same-id", "client_action_id": "delete"}
    assert client.post("/actions/session/delete", json=delete).status_code == 409
    assert client.post("/actions/session/complete", json=zero).status_code == 200
    assert client.post("/actions/session/add-past", json=past).status_code == 200
    assert client.post("/actions/session/delete", json=delete).status_code == 200
    assert client.get("/state").json()["sessions"] == []
    set_user("alice")
    assert [row["id"] for row in client.get("/state").json()["sessions"]] == ["same-id"]


def test_me_reports_admin_flag(client: TestClient, non_admin_client: TestClient) -> None:
    assert client.get("/me").json() == {"username": "default", "is_admin": True}
    assert non_admin_client.get("/me").json() == {"username": "default", "is_admin": False}


def test_non_admin_cannot_create_prize_for_self(non_admin_client: TestClient) -> None:
    r = non_admin_client.post(
        "/actions/prize/create", json={"client_action_id": "noadm-c", "name": "Mocha", "cost": 45}
    )
    assert r.status_code == 403


def test_non_admin_cannot_delete_prize(non_admin_client: TestClient) -> None:
    r = non_admin_client.post("/actions/prize/delete", json={"client_action_id": "noadm-d", "prize_id": "p1"})
    assert r.status_code == 403


def test_non_admin_can_still_redeem_prize(non_admin_client: TestClient) -> None:
    """Auragon can still redeem prizes Rai created."""
    grant_tokens(non_admin_client, 100)
    r = non_admin_client.post("/actions/prize/redeem", json={"client_action_id": "noadm-r", "prize_id": "p1"})
    assert r.status_code == 200, r.text


def test_admin_can_manage_prize_for_other_user(
    admin_app: tuple[TestClient, Callable[[str], None]], db_url: str
) -> None:
    c, set_user = admin_app
    set_user("rai")
    r = c.post(
        "/actions/prize/create",
        json={"client_action_id": "rai-add-1", "name": "Custom prize for auragon", "cost": 7, "target_user": "auragon"},
    )
    assert r.status_code == 200, r.text
    assert r.json()["result"]["user"] == "auragon"

    prize_id = r.json()["result"]["prize_id"]

    # Auragon sees the new prize in her catalog.
    set_user("auragon")
    state = c.get("/state").json()
    assert any(p["name"] == "Custom prize for auragon" for p in state["prizes"])

    # And Rai's own catalog is untouched.
    set_user("rai")
    rai_state = c.get("/state").json()
    assert not any(p["name"] == "Custom prize for auragon" for p in rai_state["prizes"])

    target = {"target_user": "auragon", "prize_id": prize_id}
    update = c.post(
        "/actions/prize/update", json={**target, "client_action_id": "rai-edit", "name": "Mocha", "cost": 3}
    )
    assert update.status_code == 200, update.text
    delete = c.post("/actions/prize/delete", json={**target, "client_action_id": "rai-delete"})
    assert delete.status_code == 200, delete.text

    with Session(create_engine(db_url)) as session:
        entries = session.scalars(select(LedgerEventRow).order_by(LedgerEventRow.id)).all()
        assert [row.action_type for row in entries] == ["prize.create", "prize.update", "prize.delete"]
        for row in entries:
            details = json.loads(row.details_json)
            assert row.user_id == details["target_user"] == "auragon"
            assert details["by"] == "rai"


def test_admin_users_endpoint_lists_seeded_users(admin_app: tuple[TestClient, Callable[[str], None]]) -> None:
    c, set_user = admin_app
    # Seed two users by calling /state on each.
    for u in ("auragon", "rai"):
        set_user(u)
        c.get("/state")

    set_user("rai")
    r = c.get("/admin/users")
    assert r.status_code == 200, r.text
    assert set(r.json()["users"]) >= {"auragon", "rai"}


def test_non_admin_admin_endpoints_return_403(non_admin_client: TestClient) -> None:
    assert non_admin_client.get("/admin/users").status_code == 403
    assert non_admin_client.get("/admin/state?user=default").status_code == 403
    assert non_admin_client.get("/admin/casino/stats?user=default").status_code == 403


def test_admin_state_returns_target_user_state(admin_app: tuple[TestClient, Callable[[str], None]]) -> None:
    c, set_user = admin_app
    set_user("auragon")
    grant_credits(c, 12, action_id="auragon-seed")

    set_user("rai")
    r = c.get("/admin/state", params={"user": "auragon"})
    assert r.status_code == 200, r.text
    assert r.json()["balance"]["credits_millis"] == 12000


def test_admin_unknown_user_returns_404_without_seeding(admin_app: tuple[TestClient, Callable[[str], None]]) -> None:
    """A typo in ?user= must 404 on every /admin read, NOT lazy-seed a brand-new user."""
    c, set_user = admin_app
    set_user("rai")
    # 'rai' must exist for /admin/users to be non-empty later.
    c.get("/state")

    for path in ("/admin/state", "/admin/casino/stats"):
        assert c.get(path, params={"user": "ghost"}).status_code == 404

    # The 404 path must not have seeded 'ghost'.
    assert "ghost" not in c.get("/admin/users").json()["users"]


if __name__ == "__main__":
    pytest_bazel.main()
