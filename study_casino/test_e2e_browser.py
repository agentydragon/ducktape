"""End-to-end browser tests: real Playwright browser against real uvicorn backend.

Tests that load the app wait for the sync icon's `ok` state, so a first `GET /state` that
fails breaks all of them. The 5xx test mocks `/state` as 503 and expects `offline`, not
stuck on `syncing`.
"""

from __future__ import annotations

import asyncio
import json
import re
import time
from collections.abc import Iterator
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Page, Route, expect

import study_casino.app
from study_casino.app import create_app
from study_casino.changelog import LATEST_CHANGELOG_ID
from study_casino.config import Settings
from study_casino.conftest import post_json
from study_casino.events import Card
from testing.asgi import serve_app_sync

# pytest_plugins loads util.playwright by name; gazelle cannot see the dependency.
# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)

# `playwright`, `browser` (with the shared container-safe flags) and `page` come
# from util.playwright.


@pytest.fixture
def casino_server(db_url: str, frontend_dist: Path) -> Iterator[str]:
    app = create_app(Settings(database_url=db_url, frontend_dist_dir=frontend_dist))
    with serve_app_sync(app) as base_url:
        yield base_url


def _attach_logs(page: Page) -> list[str]:
    logs: list[str] = []
    page.on("pageerror", lambda e: logs.append(f"pageerror: {e}\n{e.stack}"))
    page.on("console", lambda m: logs.append(f"[{m.type}] {m.text}"))
    return logs


def _ack_changelog(base_url: str) -> None:
    """Ack the changelog so the "what's new" modal doesn't intercept clicks."""
    post_json(
        base_url,
        "/actions/changelog/ack",
        {"client_action_id": f"test.changelog:{time.time_ns()}", "last_id": LATEST_CHANGELOG_ID},
    )


def _seed_credits(base_url: str, credits: float) -> None:
    post_json(
        base_url,
        "/actions/import",
        {
            "client_action_id": f"test.import:{time.time_ns()}",
            "data": {"credits": credits, "tokens": 0, "sessions": [], "prizes": [], "prize_log": []},
        },
    )
    _ack_changelog(base_url)


async def test_state_5xx_shows_offline_not_stuck_syncing(page: Page, casino_server: str) -> None:
    """When `GET /state` returns 5xx, the banner transitions to `offline`
    rather than remaining stuck on `syncing`."""
    logs = _attach_logs(page)

    async def handle_state(route: Route) -> None:
        await route.fulfill(status=503, body="boom")

    await page.route("**/state", handle_state)
    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-banner-offline']", state="visible", timeout=30_000)
    assert await page.locator("[data-testid='sync-banner-syncing']").count() == 0, (
        f"syncing banner still present\nlogs={logs}"
    )


async def test_roulette_spin_sets_finite_wheel_transform(page: Page, casino_server: str) -> None:
    """Roulette consumes the nested action result and animates toward a real pocket."""
    await asyncio.to_thread(_seed_credits, casino_server, 100.5)
    logs = _attach_logs(page)

    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    await page.get_by_role("button", name="casino").click()
    amount = page.get_by_role("spinbutton")
    await amount.fill("0")
    await expect(amount).to_have_value("1")
    await amount.fill("200")
    await expect(amount).to_have_value("100.5")
    await page.get_by_role("button", name="5", exact=True).click()
    await expect(amount).to_have_value("5")
    await page.get_by_role("button", name="ALL", exact=True).click()
    await expect(amount).to_have_value("100.5")
    await page.get_by_role("button", name="10", exact=True).click()
    await page.get_by_role("button", name=re.compile(r"^Spin . 10 cr$")).click()

    await page.wait_for_function(
        """
        () => {
          const wheel = document.querySelector('svg[viewBox="-150 -150 300 300"]');
          const transform = wheel?.style.transform || "";
          return transform.startsWith("rotate(") && transform !== "rotate(0deg)" && !transform.includes("NaN");
        }
        """,
        timeout=5_000,
    )

    assert not [line for line in logs if line.startswith("pageerror:")], f"browser errors during roulette spin\n{logs}"


@pytest.fixture
def blackjack_shoe(monkeypatch: pytest.MonkeyPatch) -> None:
    # From the end: player 9 and 8, dealer 7 and K, then a 2 for hit or double.
    shoe = [Card(rank=rank, suit="♠") for rank in ("2", "K", "8", "7", "9")]
    monkeypatch.setattr(study_casino.app, "make_shoe", lambda _rng: shoe)


@pytest.mark.usefixtures("blackjack_shoe")
@pytest.mark.parametrize(("move", "credits", "payout"), [("stand", 15, 20), ("double", 20, 40)])
async def test_blackjack_hides_hole_card_until_settlement(
    page: Page, casino_server: str, move: str, credits: int, payout: int
) -> None:
    await asyncio.to_thread(_seed_credits, casino_server, credits)
    logs = _attach_logs(page)
    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    await page.get_by_role("button", name="casino").click()
    await page.get_by_role("button", name="blackjack").click()
    await expect(page.get_by_role("button", name="25", exact=True)).to_be_disabled()
    deal = page.get_by_role("button", name="Deal · 10 cr")
    dealer = page.get_by_role("group", name="Dealer hand")
    player = page.get_by_role("group", name="Player hand")
    dealer_upcard = dealer.get_by_text("7 + ?", exact=True)
    dealer_hole_card = dealer.get_by_text("K", exact=True)

    async with page.expect_response("**/casino/blackjack/deal") as dealt:
        await deal.click()
    hand = (await (await dealt.value).json())["result"]
    assert hand["dealer_cards"] == [{"rank": "7", "suit": "♠"}]
    assert hand["dealer_value"] == 7
    assert hand["settlement"] is None
    await expect(dealer_upcard).to_be_visible()
    await expect(dealer_hole_card).to_have_count(0)
    await expect(player.get_by_text("17", exact=True)).to_be_visible()

    hit = page.get_by_role("button", name="Hit", exact=True)
    stand = page.get_by_role("button", name="Stand", exact=True)
    double = page.get_by_role("button", name=re.compile(r"^Double "))
    if move == "stand":
        await expect(page.get_by_role("button", name="Double (not enough credits)")).to_be_disabled()
        async with page.expect_response("**/casino/blackjack/hit") as hit_response:
            await hit.click()
        hit_hand = (await (await hit_response.value).json())["result"]
        assert hit_hand["dealer_cards"] == hand["dealer_cards"]
        assert hit_hand["dealer_value"] == 7
        assert hit_hand["settlement"] is None
        await expect(player.get_by_text("19", exact=True)).to_be_visible()

    finish = asyncio.Event()
    move_url = f"**/casino/blackjack/{move}"

    async def delay_move(route: Route) -> None:
        await finish.wait()
        if move == "stand":
            # Reject this attempt before it reaches the server. The retry below uses the real endpoint.
            await route.fulfill(status=409, json={"detail": {"rule": "test", "message": "Retry this move"}})
        else:
            await route.continue_()

    await page.route(move_url, delay_move, times=1)
    move_button = stand if move == "stand" else double
    await move_button.click()
    try:
        await expect(page.get_by_text("Dealer plays...")).to_be_visible()
        await expect(stand).to_have_count(0)
        await expect(dealer_upcard).to_be_visible()
        await expect(dealer_hole_card).to_have_count(0)
    finally:
        finish.set()

    if move == "stand":
        await expect(stand).to_be_enabled()
        await expect(dealer_upcard).to_be_visible()
        await stand.click()
    await expect(dealer_hole_card.first).to_be_visible()
    await expect(dealer_upcard).to_have_count(0)
    await expect(dealer.get_by_text("17", exact=True)).to_be_visible()
    await expect(player.get_by_text("19", exact=True)).to_be_visible()
    await expect(page.get_by_role("status").get_by_text(f"+{payout} tokens", exact=True)).to_be_visible()

    await page.get_by_role("button", name="New hand").click()
    await expect(dealer_hole_card).to_have_count(0)
    await expect(player.get_by_text("19", exact=True)).to_have_count(0)
    # Both fixtures now have fewer than ten credits.
    await expect(deal).to_be_disabled()
    assert not [line for line in logs if line.startswith("pageerror:")], f"browser errors during blackjack\n{logs}"


async def test_changelog_modal_blocks_until_acked_and_ack_persists(page: Page, casino_server: str) -> None:
    """A fresh user sees the "what's new" modal; "Got it" dismisses it and the
    ack survives a reload (server-side cursor, not local state)."""
    logs = _attach_logs(page)

    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    modal_title = page.get_by_text("What's new")
    await modal_title.wait_for(state="visible", timeout=10_000)

    await page.get_by_role("button", name="Got it").click()
    await modal_title.wait_for(state="hidden", timeout=10_000)

    await page.reload()
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    assert await page.get_by_text("What's new").count() == 0, "changelog modal reappeared after ack + reload"
    assert not [line for line in logs if line.startswith("pageerror:")], f"browser errors during changelog ack\n{logs}"


async def test_stop_and_save_shows_award_toast(page: Page, casino_server: str) -> None:
    """Completing a live session via Stop & Save surfaces the server-computed
    award toast (credits + streak multiplier + daily bonus), and dismissing it
    removes it."""
    await asyncio.to_thread(_ack_changelog, casino_server)
    logs = _attach_logs(page)

    # Backdate an in-progress 6-minute session in localStorage (where the
    # production timer lives) so the completed session crosses the 5-minute
    # daily-bonus threshold and earns a nonzero award.
    await page.add_init_script(
        """
        if (!window.localStorage.getItem("casino:active_session")) {
          window.localStorage.setItem("casino:active_session", JSON.stringify({
            subject: "Biochemistry",
            startTime: Date.now() - 6 * 60 * 1000,
            paused: false,
            pausedDuration: 0,
            pauseStartedAt: null,
          }));
        }
        """
    )
    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)

    await page.get_by_role("button", name="Stop & Save").click()

    # Server-computed award: 6 minutes → base credits + first-5-minutes daily
    # bonus at streak day 1. (Match "daily bonus" inside the toast subtitle —
    # the always-visible streak strip also mentions the daily bonus.)
    toast_credits = page.get_by_text(re.compile(r"^\+.*credits$"))
    await toast_credits.wait_for(state="visible", timeout=10_000)
    await page.get_by_text(re.compile(r"6m studied · 1-day streak .*daily bonus")).wait_for(
        state="visible", timeout=5_000
    )

    await page.get_by_role("button", name="Dismiss").click()
    await toast_credits.wait_for(state="hidden", timeout=5_000)

    assert not [line for line in logs if line.startswith("pageerror:")], f"browser errors during stop-and-save\n{logs}"


async def test_exported_backup_restores_after_reset(page: Page, casino_server: str) -> None:
    """The export the UI writes is what the import accepts; anything else is refused before it replaces data."""
    backup_state = {
        "credits": 12.5,
        "tokens": 3,
        "sessions": [{"id": "backed-up", "subject": "Biochemistry", "seconds": 600, "ended_at_ms": 1_700_000_000_000}],
        "prizes": [{"id": "backed-up-prize", "name": "Backed-up prize", "cost": 9}],
        "prize_log": [{"id": "backed-up-redemption", "name": "Redeemed", "cost": 9, "at_ms": 1_700_000_000_000}],
    }
    await asyncio.to_thread(
        post_json, casino_server, "/actions/import", {"client_action_id": "test.seed", "data": backup_state}
    )
    await asyncio.to_thread(_ack_changelog, casino_server)

    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    await page.get_by_role("button", name="stats", exact=True).click()
    async with page.expect_download() as download:
        await page.get_by_role("button", name="Export backup").click()
    backup_file = await (await download.value).path()
    exported = json.loads(await asyncio.to_thread(backup_file.read_text))
    assert exported == backup_state

    await asyncio.to_thread(post_json, casino_server, "/actions/reset", {"client_action_id": "test.reset"})

    await page.get_by_role("button", name="Import backup").click()
    backup_input = page.get_by_placeholder("Paste the contents of a backup JSON file here")
    load = page.get_by_role("button", name="Load backup data")
    incomplete = {key: value for key, value in exported.items() if key != "prize_log"}
    await backup_input.fill(json.dumps(incomplete))
    await load.click()
    await expect(page.get_by_text("That does not look like a valid backup file.")).to_be_visible()

    await backup_input.fill(json.dumps(exported))
    async with page.expect_response("**/actions/import") as response:
        await load.click()
    assert (await response.value).ok
    state = await (await page.request.get(f"{casino_server}/state")).json()
    assert state["balance"] == {"credits_millis": 12_500, "tokens": 3}
    assert {key: state[key] for key in ("sessions", "prizes", "prize_log")} == {
        key: backup_state[key] for key in ("sessions", "prizes", "prize_log")
    }


async def test_slots_spin_does_not_throw_on_server_action_response(page: Page, casino_server: str) -> None:
    """Slots consumes the nested action result before mapping returned symbols."""
    await asyncio.to_thread(_seed_credits, casino_server, 100)
    logs = _attach_logs(page)

    await page.goto(casino_server)
    await page.wait_for_selector("[data-testid='sync-icon-ok']", state="visible", timeout=30_000)
    await page.get_by_role("button", name="casino").click()
    await page.get_by_role("button", name="slots").click()
    await page.get_by_role("button", name=re.compile(r"^Spin . 5 cr$")).click()

    # The button reads `Spinning...` from the server result until the reels settle; a mapping error leaves it stuck.
    spinning = page.get_by_role("button", name="Spinning...")
    await spinning.wait_for(state="visible", timeout=10_000)
    await expect(page.get_by_role("spinbutton")).to_be_disabled()
    await expect(page.get_by_role("button", name="5", exact=True)).to_be_disabled()
    await spinning.wait_for(state="hidden", timeout=10_000)

    assert not [line for line in logs if line.startswith("pageerror:")], f"browser errors during slots spin\n{logs}"


if __name__ == "__main__":
    pytest_bazel.main()
