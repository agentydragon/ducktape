import asyncio
import base64
import json
from pathlib import Path

import httpx
import pytest
import pytest_bazel

from attendant.config import load_connections
from attendant.connection import Connection
from attendant.service import create_app


@pytest.mark.parametrize("names", [[], ["a", "a"], ["../main"], [""], ["/tmp"], ["a/b"], ["primary", ".."]])
def test_reject_invalid_profile_names(tmp_path: Path, names: list[str]) -> None:
    with pytest.raises(ValueError, match="profile names"):
        create_app(names, tmp_path, "t" * 32, sandbox=True)


@pytest.mark.parametrize("token", ["", "short", "a" * 32 + "\n", " " * 32])
def test_reject_invalid_token(tmp_path: Path, token: str) -> None:
    with pytest.raises(ValueError, match="owner token"):
        create_app(["main"], tmp_path, token, sandbox=True)


async def test_separate_evaluation_authority_and_saved_controls(tmp_path: Path) -> None:
    owner = {"Authorization": "Bearer " + "o" * 32}
    caller = {"Authorization": "Bearer " + "e" * 32}
    config = tmp_path / "connections.json"
    config.write_text(
        '{"shop":{"profile":"main","url":"https://shop.example","api_base":"https://shop.example/api/","module":"provider.js"}}'
    )
    (tmp_path / "provider.js").write_text("export default async () => ({})")
    state = tmp_path / "profiles"
    (state / "main").mkdir(parents=True)

    def client() -> httpx.AsyncClient:
        app = create_app(
            ["main"], state, "o" * 32, sandbox=True, configs=load_connections(config), evaluation_token="e" * 32
        )
        return httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test")

    path = "/connections/shop/evaluate"
    async with client() as api:
        assert (await api.post(path, headers=owner)).status_code == 403
        assert (await api.post(path, headers=caller, json={})).status_code == 400
        assert (await api.post(path, headers=caller, content=b"x" * (1024 * 1024 + 1))).status_code == 413
        assert (await api.get("/connections", headers=caller)).status_code == 403
        assert (await api.post("/profiles/main/desktop", headers=caller)).status_code == 403
        assert (await api.post("/connections/shop/disable", headers=caller)).status_code == 403
        assert (await api.post("/profiles/main/pause", headers=owner)).status_code == 204
        assert (await api.post("/connections/shop/disable", headers=owner)).status_code == 204
    async with client() as api:
        assert (await api.get("/connections", headers=owner)).json()["shop"]["state"] == "disabled"
        assert (await api.post(path, headers=caller, json={"function": "() => 1"})).json() == {"error": "paused"}
        assert (await api.post("/profiles/main/resume", headers=owner)).status_code == 204
        assert (await api.post(path, headers=caller, json={"function": "() => 1"})).json() == {"error": "not_ready"}

        start = "/connections/shop/manual-login"
        assert (await api.post(start, headers=caller)).status_code == 403
        assert (await api.post(start, headers=owner)).status_code == 202
    async with client() as api:
        assert (await api.get("/profiles", headers=owner)).json()["main"]["manualLogin"] == "shop"
        assert (await api.post(path, headers=caller, json={"function": "() => 1"})).json() == {"error": "manual_login"}
        assert (await api.get("/connections", headers=owner)).json()["shop"]["state"] == "disabled"


@pytest.mark.parametrize("token", ["", "short", "o" * 32, "e" * 32])
def test_reject_invalid_or_shared_read_token(tmp_path: Path, token: str) -> None:
    with pytest.raises(ValueError, match="read token"):
        create_app(["main"], tmp_path, "o" * 32, sandbox=True, evaluation_token="e" * 32, read_token=token)


async def test_provider_reads(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    config = tmp_path / "connections.json"
    site = {
        "profile": "main",
        "url": "https://site.example",
        "api_base": "https://site.example/",
        "module": "provider.js",
    }
    config.write_text(json.dumps(dict.fromkeys(("shop", "store"), site)))
    (tmp_path / "provider.js").write_text("export default async () => ({})")
    (tmp_path / "main").mkdir()

    def client(token: str | None, paths: dict[str, list[str]] | None = None) -> httpx.AsyncClient:
        app = create_app(
            ["main"],
            tmp_path,
            "o" * 32,
            sandbox=True,
            configs=load_connections(config),
            evaluation_token="e" * 32,
            read_token=token,
            read_paths=paths,
        )
        return httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test")

    headers = {"Authorization": "Bearer " + "b" * 32}
    path = "/proxy/shop/items"
    async with client(None) as api:
        assert (await api.get(path, headers=headers)).status_code == 404

    async with client("b" * 32) as api:
        assert (await api.get(path, headers=headers)).status_code == 403
    async with client("b" * 32, {"shop": ["/items"], "store": ["/items/[0-9]+"]}) as api:
        assert (await api.get(path)).status_code == 401
        for key in ("o", "e"):
            assert (await api.get(path, headers={"Authorization": "Bearer " + key * 32})).status_code == 403
        assert (await api.post("/connections/shop/evaluate", headers=headers)).status_code == 403
        assert (await api.get("/connections", headers=headers)).status_code == 403
        assert (await api.post(path, headers=headers)).status_code == 405
        assert (await api.head(path, headers=headers)).status_code == 403
        for target in (
            path + "?extra=true",
            path + "/1",
            "/proxy/store/items",
            "/proxy/store/items/1/other",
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
        reads = [("shop", "/items"), ("store", "/items/1"), ("store", "/items/2")]
        responses = await asyncio.gather(
            *(api.get("/proxy/" + name + target, headers=headers) for name, target in reads)
        )
        assert [response.json() for response in responses] == [list(pair) for pair in reads]
        assert (await api.post("/profiles/main/pause", headers={"Authorization": "Bearer " + "o" * 32})).is_success
        assert (await api.get(path, headers=headers)).json() == {"error": "paused"}


if __name__ == "__main__":
    pytest_bazel.main()
