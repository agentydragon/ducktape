from pathlib import Path

import httpx
import pytest
import pytest_bazel

from attendant.config import load_connections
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
        finish = "/profiles/main/finish-login"
        assert (await api.post(start, headers=caller)).status_code == 403
        assert (await api.post(start, headers=owner)).status_code == 202
        assert (await api.post(finish, headers=owner)).status_code == 409
    async with client() as api:
        assert (await api.get("/profiles", headers=owner)).json()["main"]["manualLogin"] == "shop"
        assert (await api.post(path, headers=caller, json={"function": "() => 1"})).json() == {"error": "manual_login"}
        assert (await api.post(finish, headers=caller)).status_code == 403
        assert (await api.post(finish, headers=owner)).status_code == 202
    async with client() as api:
        assert (await api.get("/profiles", headers=owner)).json()["main"]["manualLogin"] is None
        assert (await api.get("/connections", headers=owner)).json()["shop"]["state"] == "disabled"


if __name__ == "__main__":
    pytest_bazel.main()
