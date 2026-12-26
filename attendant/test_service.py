import asyncio
import base64
import json
from pathlib import Path
from unittest.mock import AsyncMock, patch

import httpx
import pytest
import pytest_bazel
from ruamel.yaml.error import YAMLError

from attendant.browser import Browser, Profile
from attendant.config import Config, Preferences, load_config
from attendant.connection import Connection
from attendant.metrics import Metrics
from attendant.service import create_app

_CONFIG = """\
profiles:
  main: {}
providers:
  site: {url: https://shop.example, api_base: https://shop.example/api/, module: provider.js}
connections:
  shop: {profile: main, provider: site}
  store: {profile: main, provider: site, allow_query: true}
"""


@pytest.fixture
def config(tmp_path: Path) -> Config:
    path = tmp_path / "attendant.yaml"
    path.write_text(_CONFIG)
    (tmp_path / "provider.js").write_text("module.exports.default = async () => ({})")
    return load_config(path)


def test_shared_provider(tmp_path: Path) -> None:
    path = tmp_path / "attendant.yaml"
    path.write_text("""\
profiles: {on: {}, off: {}}
providers:
  site: {url: https://shop.example, api_base: https://shop.example/api/, module: shop.js}
  other: {url: https://other.example, api_base: https://other.example, module: /opt/other.js}
connections:
  shop: {profile: on, provider: site, account_id: yes}
  shop-alt: {profile: off, provider: site, enabled: false, timeout_seconds: 5}
""")
    config = load_config(path)
    assert config.providers["site"].module == tmp_path / "shop.js"
    assert config.providers["other"].module == Path("/opt/other.js")
    assert config.connections["shop"].account_id == "yes"
    assert config.connections["shop"].enabled
    assert not config.connections["shop-alt"].enabled
    assert config.connections["shop-alt"].timeout_seconds == 5


@pytest.mark.parametrize(
    ("old", "new"),
    [
        ("main: {}", "../main: {}"),
        ("shop:", "'':"),
        ("site:", "site/bad:"),
        ("main: {}", "main: {invalid: 1}"),
        ("main: {}", "main: {}\n  main: {}"),
        ("module: provider.js", "module: provider.js, invalid: true"),
        ("module: provider.js", "module: !!python/tuple [test]"),
        ("profile: main", "profile: missing"),
        ("provider: site", "provider: missing"),
        ("provider: site", "provider: site, invalid: true"),
        ("provider: site", "provider: site, enabled: yes"),
        ("provider: site", 'provider: site, timeout_seconds: "3"'),
        ("profiles:", "%YAML 1.1\n---\nprofiles:"),
    ],
)
def test_invalid_config(tmp_path: Path, old: str, new: str) -> None:
    path = tmp_path / "attendant.yaml"
    path.write_text(_CONFIG.replace(old, new))
    with pytest.raises((ValueError, YAMLError)):
        load_config(path)


@pytest.mark.parametrize("token", ["", "short", "a" * 32 + "\n", " " * 32])
def test_reject_invalid_token(tmp_path: Path, config: Config, token: str) -> None:
    with pytest.raises(ValueError, match="owner token"):
        create_app(config, tmp_path, token, sandbox=True)


async def test_owner_authority_and_saved_controls(tmp_path: Path, config: Config) -> None:
    owner = {"Authorization": "Bearer " + "o" * 32}
    caller = {"Authorization": "Bearer " + "e" * 32}
    state = tmp_path / "profiles"
    (state / "main").mkdir(parents=True)

    def client() -> httpx.AsyncClient:
        app = create_app(config, state, "o" * 32, sandbox=True, fetch_token="e" * 32)
        return httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test")

    path = "/proxy/shop/items"
    async with client() as api:
        assert (await api.post("/connections/shop/evaluate", headers=owner)).status_code == 404
        for action in ("stop", "start", "desktop"):
            assert (await api.post(f"/browser/{action}", headers=caller)).status_code == 403
        for action in ("reset", "settings"):
            assert (await api.post(f"/profiles/main/{action}", headers=caller)).status_code == 403
        assert (await api.get("/connections", headers=caller)).status_code == 403
        assert (await api.post("/connections/shop/disable", headers=caller)).status_code == 403
        assert (await api.post("/profiles/main/pause", headers=owner)).status_code == 204
        assert (await api.post("/connections/shop/disable", headers=owner)).status_code == 204
    async with client() as api:
        states = (await api.get("/connections", headers=owner)).json()
        assert states["shop"]["state"] == "disabled"
        assert states["store"]["state"] != "disabled"
        assert (await api.get(path, headers=caller)).json() == {"error": "paused"}
        assert (await api.post("/profiles/main/resume", headers=owner)).status_code == 204
        assert (await api.get(path, headers=caller)).json() == {"error": "not_ready"}

        assert (await api.post("/browser/stop", headers=owner)).status_code == 202
    async with client() as api:
        assert not (await api.get("/browser", headers=owner)).json()["running"]
        assert (await api.get("/connections", headers=owner)).json()["store"]["state"] == "stopped"
        assert (await api.post("/browser/start", headers=owner)).status_code == 202

    # A profile saved during an old manual login must not get stuck or lose owner preferences.
    saved = state / "main" / ".attendant.json"
    saved.write_text('{"manual_login":"shop","enabled":{"shop":false},"accounts":{"shop":"alice"}}')
    async with client() as api:
        assert (await api.get("/browser", headers=owner)).json()["running"]
        shop = (await api.get("/connections", headers=owner)).json()["shop"]
        assert shop["state"] == "disabled"
        assert shop["expected"] is None
        assert (await api.post("/profiles/main/pause", headers=owner)).status_code == 204
        assert "manual_login" not in saved.read_text()
        assert "accounts" not in saved.read_text()


@pytest.mark.parametrize(("paused", "enabled"), [(False, True), (True, False)])
async def test_failed_control_writes_keep_saved_state(
    tmp_path: Path, config: Config, paused: bool, enabled: bool
) -> None:
    saved = tmp_path / "main" / ".attendant.json"
    saved.parent.mkdir()
    before = Preferences(paused=paused, enabled={"shop": enabled, "store": False})
    before.save(saved)
    app = create_app(config, tmp_path, "o" * 32, sandbox=True)
    owner = {"Authorization": "Bearer " + "o" * 32}
    profile = "/profiles/main/resume" if paused else "/profiles/main/pause"
    connection = "/connections/shop/disable" if enabled else "/connections/shop/enable"
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test", headers=owner) as api:
        with (
            patch.object(Path, "replace", side_effect=OSError("save failed")),
            patch.object(Connection, "configure") as configure,
        ):
            for path in (profile, connection):
                with pytest.raises(OSError, match="save failed"):
                    await api.post(path)
            configure.assert_not_called()
            assert (await api.post("/connections/shop/retry")).status_code == 204
            configure.assert_called_once()

        assert Preferences.load(saved) == before
        assert (await api.get("/profiles")).json()["main"]["paused"] == paused
        assert (await api.get("/connections")).json()["shop"]["enabled"] == enabled

        assert (await api.post(profile)).status_code == 204
        assert (await api.post(connection)).status_code == 204
        assert (await api.get("/profiles")).json()["main"]["paused"] == (not paused)
        assert (await api.get("/connections")).json()["shop"]["enabled"] == (not enabled)
        assert Preferences.load(saved) == Preferences(paused=not paused, enabled={"shop": not enabled, "store": False})


@pytest.mark.parametrize("token", ["", "short", "o" * 32])
def test_reject_invalid_or_shared_fetch_token(tmp_path: Path, config: Config, token: str) -> None:
    with pytest.raises(ValueError, match="fetch token"):
        create_app(config, tmp_path, "o" * 32, sandbox=True, fetch_token=token)


async def test_provider_reads(tmp_path: Path, config: Config, monkeypatch: pytest.MonkeyPatch) -> None:
    (tmp_path / "main").mkdir()

    def client(token: str | None) -> httpx.AsyncClient:
        app = create_app(config, tmp_path, "o" * 32, sandbox=True, fetch_token=token)
        return httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test")

    headers = {"Authorization": "Bearer " + "b" * 32}
    path = "/proxy/shop/items"
    async with client(None) as api:
        for key in ("o", "e", "b"):
            assert (await api.get(path, headers={"Authorization": "Bearer " + key * 32})).status_code == 404

    async with client("b" * 32) as api:
        assert (await api.get(path)).status_code == 401
        for key in ("o", "e"):
            assert (await api.get(path, headers={"Authorization": "Bearer " + key * 32})).status_code == 403
        assert (await api.post("/connections/shop/evaluate", headers=headers)).status_code == 403
        assert (await api.get("/connections", headers=headers)).status_code == 403
        assert (await api.post(path, headers=headers)).status_code == 405
        assert (await api.head(path, headers=headers)).status_code == 403
        for target in (
            path + "?extra=true",
            "/proxy/store/items?cursor='quoted'",
            "/proxy/store/items%2F1",
            "/proxy/store/items/%31",
            path + "/%2E%2e",
            "/proxy/shop//other",
            path + "%3Fother",
            path + "%5Cfoo",
        ):
            assert (await api.get(target, headers=headers)).status_code == 403
        assert (await api.get(path, headers=headers)).json() == {"error": "not_ready"}

        async def read(connection: Connection, target: str) -> dict[str, str]:
            # Overlap the callers. Without serialization, one would be refused as busy.
            await asyncio.sleep(0)
            body = base64.b64encode(json.dumps([connection.name, target]).encode()).decode()
            return {"json": json.dumps({"status": 200, "content_type": "application/json", "body": body})}

        monkeypatch.setattr(Connection, "read", read)
        reads = [
            ("shop", "/items"),
            ("store", "/items/1"),
            ("store", "/other/2/any-path"),
            ("store", "/items?cursor=a%2Fb%3D%23&tag=a+b&tag=c&empty="),
        ]
        responses = await asyncio.gather(
            *(api.get("/proxy/" + name + target, headers=headers) for name, target in reads)
        )
        assert [response.json() for response in responses] == [list(pair) for pair in reads]
        assert (await api.post("/profiles/main/pause", headers={"Authorization": "Bearer " + "o" * 32})).is_success
        assert (await api.get(path, headers=headers)).json() == {"error": "paused"}


def test_oversized_provider(tmp_path: Path, config: Config) -> None:
    # Include JSON escaping in the native message size.
    config.providers["site"].module.write_text('"' * (512 * 1024))
    with pytest.raises(ValueError, match="native messaging"):
        create_app(config, tmp_path, "o" * 32, sandbox=True)


def test_permission_changes(tmp_path: Path, config: Config) -> None:
    profile = Profile("main", tmp_path, Metrics())
    connection = Connection(
        "shop",
        config.connections["shop"],
        config.providers["site"],
        profile.preferences,
        profile.preference_path,
        profile.keys,
    )
    profile.connections["shop"] = connection
    profile.keys.connected.set()
    with patch.object(profile.keys, "notify") as notify:
        connection.configure()
        notify.assert_not_called()
        profile.keys.scripts_allowed = True
        connection.configure()
        assert notify.call_args.kwargs["source"] == config.providers["site"].module.read_text()
        ready = {"generation": connection.generation, "document": "doc", "value": {"state": "ready"}}
        connection.observe(ready)
        assert connection.is_ready()
        profile.keys.scripts_allowed = False
        connection.configure()
        connection.observe(ready)
        assert notify.call_args.kwargs["source"] is None
        assert not notify.call_args.kwargs["enabled"]
        assert connection.state == "permission_required"
        assert connection.enabled
        assert not connection.is_ready()
        profile.keys.scripts_allowed = True
        connection.configure()
        assert notify.call_args.kwargs["enabled"]
        assert connection.state == "starting"


@pytest.mark.parametrize("expected", [None, "alice"])
async def test_session_changes(tmp_path: Path, config: Config, expected: str | None) -> None:
    profile = Profile("main", tmp_path, Metrics())
    connection = Connection(
        "shop",
        config.connections["shop"].model_copy(update={"account_id": expected}),
        config.providers["site"],
        profile.preferences,
        profile.preference_path,
        profile.keys,
    )
    profile.keys.connected.set()
    connection.configure()
    event: dict[str, object] = {
        "generation": connection.generation,
        "document": "a",
        "value": {"state": "ready", "accountId": "alice"},
    }
    connection.observe(event)
    assert connection.is_ready()
    connection.observe({**event, "value": {"state": "ready", "accountId": "alice", "metadata": {"Level": "3"}}})
    assert connection.status()["metadata"] == {"Level": "3"}
    assert connection.status()["expected"] == expected
    assert not profile.preference_path.exists()
    with patch.object(profile.keys, "request", new_callable=AsyncMock) as request:

        async def navigate(*args: object, **kwargs: object) -> dict[str, str]:
            connection.observe({**event, "document": "b"})
            return {"json": "{}"}

        request.side_effect = navigate
        assert await connection.read("/items") == {"error": "session_changed"}
        request.assert_awaited_once()
        assert connection.status()["metadata"] == {}
        request.side_effect = None
        request.return_value = {"error": "session_changed"}
        assert await connection.read("/items") == {"error": "session_changed"}
        request.return_value = {"error": "untrusted"}
        assert await connection.read("/items") == {"error": "invalid_result"}
    connection.configure()
    connection.observe(event)
    assert not connection.is_ready()
    event["generation"] = connection.generation
    connection.observe(event)
    bob = {**event, "value": {"state": "ready", "accountId": "bob"}}
    with patch.object(profile.keys, "request", new_callable=AsyncMock) as request:

        async def switch_account(*args: object, **kwargs: object) -> dict[str, str]:
            connection.observe(bob)
            return {"json": "{}"}

        request.side_effect = switch_account
        assert await connection.read("/items") == {"error": "session_changed"}
    for observation in (bob, {**event, "value": {"state": "ready"}}):
        connection.observe(observation)
        if expected is None:
            assert connection.is_ready()
        else:
            assert connection.state == "account_mismatch"
            assert await connection.read("/items") == {"error": "not_ready"}
    assert not profile.preference_path.exists()


async def test_desktop_handback(tmp_path: Path) -> None:
    profile = Profile("main", tmp_path, Metrics())
    browser = Browser(tmp_path, {"main": profile}, Metrics())
    profile.keys.scripts_allowed = True
    loop = asyncio.get_running_loop()
    with patch.object(profile.keys, "notify") as notify, patch.object(loop, "call_later") as schedule:
        browser.reserve_desktop("first")
        profile.reconcile_tabs()
        notify.assert_not_called()
        assert schedule.call_args.args[0] == 20
        schedule.call_args.args[1]()  # Ticket expires without a viewer.
        assert browser.ticket is None
        notify.assert_called_once_with("reconcile")

        notify.reset_mock()
        browser.reserve_desktop("second")
        browser.attach_desktop()
        profile.reconcile_tabs()
        browser.detach_desktop(finished=False)
        profile.reconcile_tabs()
        notify.assert_not_called()
        assert schedule.call_args.args[0] == 30
        schedule.call_args.args[1]()  # Transport lost, nobody returned.
        notify.assert_called_once_with("reconcile")

        notify.reset_mock()
        browser.reserve_desktop("third")
        browser.attach_desktop()
        browser.detach_desktop(finished=False)
        schedule.return_value.cancel.reset_mock()
        browser.reserve_desktop("fourth")
        schedule.return_value.cancel.assert_called_once()
        browser.attach_desktop()
        notify.assert_not_called()
        browser.detach_desktop(finished=True)
        notify.assert_called_once_with("reconcile")


def _browser(root: Path) -> Browser:
    metrics = Metrics()
    return Browser(root, {name: Profile(name, root / name, metrics) for name in ("main", "other")}, metrics)


def test_profile_lock_recovery(tmp_path: Path) -> None:
    browser = _browser(tmp_path)
    browser.directory.mkdir()
    lock = browser.directory / "SingletonLock"
    socket = browser.directory / "SingletonSocket"
    target = tmp_path / "existing"
    lock.symlink_to("other-pod-42")
    target.touch()
    socket.symlink_to(target)
    with browser.claim():
        assert lock.is_symlink()
        target.unlink()
        with pytest.raises(TimeoutError), _browser(tmp_path).claim():
            pytest.fail("Another supervisor acquired the browser")
        assert lock.is_symlink()
    with browser.claim():
        assert not lock.is_symlink()
        assert socket.is_symlink()


def test_legacy_directory_requires_staging(tmp_path: Path) -> None:
    original = tmp_path / "main" / "Default"
    original.mkdir(parents=True)
    (original / "cookie").write_text("keep")
    with pytest.raises(ValueError, match="offline"), _browser(tmp_path).claim():
        pytest.fail("Opened legacy profile")
    assert (original / "cookie").read_text() == "keep"


def test_ambiguous_staging(tmp_path: Path) -> None:
    browser = _browser(tmp_path)
    profile = browser.profiles["main"]
    profile.slot.mkdir(parents=True)
    (profile.staging / "Default").mkdir(parents=True)
    with pytest.raises(ValueError, match="Both shared and staged"), browser.claim():
        pytest.fail("Ignored a second copy of the profile")


async def test_failed_reset_write_does_not_queue_erasure(tmp_path: Path, config: Config) -> None:
    browser = _browser(tmp_path)
    profile = browser.profiles["main"]
    shop = Connection(
        "shop",
        config.connections["shop"],
        config.providers["site"],
        profile.preferences,
        profile.preference_path,
        profile.keys,
    )
    profile.connections["shop"] = shop
    with browser.claim():
        profile.slot.mkdir()
        cookie = profile.slot / "cookie"
        cookie.write_text("keep")
        profile.preferences.save(profile.preference_path)
        with (
            patch.object(Path, "replace", side_effect=OSError("save failed")),
            pytest.raises(OSError, match="save failed"),
        ):
            browser.change("reset", profile)
        assert not browser.changed.is_set()
        assert not Preferences.load(profile.preference_path).reset_pending

        # Chrome can exit without restarting Python. Exercise the same supervisor
        # state through its next reset pass and stop at the browser launch.
        with patch.object(browser, "_run", side_effect=asyncio.CancelledError), pytest.raises(asyncio.CancelledError):
            await browser.supervise(sandbox=True)
        assert cookie.read_text() == "keep"
        assert shop.enabled
        assert not profile.preferences.reset_pending

        assert browser.change("reset", profile)
        assert browser.changed.is_set()
        assert not shop.enabled
        assert profile.preferences.reset_pending
        assert Preferences.load(profile.preference_path) == profile.preferences


async def test_interrupted_reset(tmp_path: Path) -> None:
    browser = _browser(tmp_path)
    profile = browser.profiles["main"]
    peer = browser.profiles["other"]
    with browser.claim():
        peer.slot.mkdir()
        (peer.slot / "cookie").write_text("unchanged")
        profile.slot.mkdir()
        (profile.slot / "link").symlink_to(peer.slot)
        (profile.slot / "cookie").write_text("erase")
        peer.busy = True
        assert not browser.change("reset", profile)
        assert not browser.change("stop")
        peer.busy = False
        assert browser.change("stop")
        assert browser.change("reset", profile)
        assert not browser.change("start")
    recovered = _browser(tmp_path)
    stopped = asyncio.Event()

    async def wait_stopped() -> bool:
        stopped.set()
        return await asyncio.Event().wait()

    with recovered.claim(), patch.object(recovered.changed, "wait", wait_stopped):
        task = asyncio.create_task(recovered.supervise(sandbox=True))
        try:
            async with asyncio.timeout(5):
                await stopped.wait()
            assert not profile.slot.exists()
            assert (peer.slot / "cookie").read_text() == "unchanged"
            assert (tmp_path / ".attendant.lock").exists()
            saved = Preferences.load(profile.preference_path)
            assert not recovered.running
            assert not saved.reset_pending
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)


if __name__ == "__main__":
    pytest_bazel.main()
