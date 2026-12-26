"""Control-plane handoff, recovery and disposal on a private recycled runner."""

import json
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import pytest
import pytest_bazel

from agentplane.system_tests.k3s import baseline
from agentplane.system_tests.vm import stopped


@pytest.fixture
def node(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> baseline.K3s:
    monkeypatch.setattr(baseline, "RECYCLING_DATA", tmp_path)
    monkeypatch.setattr(baseline, "RECYCLING_RECEIPT", tmp_path / "receipt")
    monkeypatch.setattr(baseline, "_BASELINE_MARKER", tmp_path / "server.json")
    monkeypatch.setenv("AGENTPLANE_K3S_EXECUTOR_PERSISTENCE", "1")
    monkeypatch.setenv("AGENTPLANE_K3S_DATA_DIR", str(tmp_path))
    monkeypatch.setattr(Path, "is_mount", lambda path: path == tmp_path)
    k3s = baseline.K3s(tmp_path, tmp_path / "binary")
    k3s.log_path = tmp_path / "server.log"
    db = tmp_path / "server/db/state.db"
    db.parent.mkdir(parents=True)
    db.touch()
    monkeypatch.setattr(k3s, "image_store_is_retainable", lambda: True)
    monkeypatch.setattr(k3s, "image_store_matches", lambda **kw: True)
    monkeypatch.setattr(
        baseline,
        "baseline_identity",
        lambda _node, pid: {
            "boot_id": Path("/proc/sys/kernel/random/boot_id").read_text().strip(),
            "pid": pid,
            "node_internal_ip": k3s.node_ip,
            "namespace_uid": "system",
            "node_uid": "node",
        },
    )
    monkeypatch.setattr(baseline, "check_endpoint_controller", lambda _node, *, restarting: None)
    monkeypatch.setattr(stopped.infrastructure, "baseline_identity", lambda _read: {"operator": "operator-id"})
    monkeypatch.setattr(k3s, "kubectl", lambda *args, **kwargs: "pki-id")
    monkeypatch.setattr(k3s, "start", lambda **kwargs: SimpleNamespace(pid=1, poll=lambda: None))
    monkeypatch.setattr(k3s, "stop", lambda _process: None)
    baseline.RECYCLING_RECEIPT.write_text(json.dumps({"action_instance": "seed"}))
    with stopped.stopped_baseline(k3s, "inputs") as (marker, warm):
        assert not warm
        marker.update(
            state="clean", vm_controller_uids={"operator": "operator-id"}, pki_controller_uids={"pki": "pki-id"}
        )
    baseline.RECYCLING_RECEIPT.write_text(
        json.dumps(
            {
                "action_instance": "next",
                "previous_action": "seed",
                "previous_exit_status": 0,
                "previous_discard_requested": False,
            }
        )
    )
    return k3s


@pytest.mark.parametrize(
    "change",
    [
        "none",
        "dirty",
        "malformed",
        "stale",
        "future",
        "incompatible",
        "lost_meta",
        "no_database",
        "failed",
        "discard",
        "interrupted",
        "other_action",
        "other_boot",
        "missing_uid",
        "no_store",
        "bootstrap",
        "probe",
        "node",
        "operator",
        "pki",
    ],
)
def test_restart_or_single_fresh_api(node: baseline.K3s, monkeypatch: pytest.MonkeyPatch, change: str) -> None:
    path = node.data_dir / "stopped.json"
    saved = json.loads(path.read_text())
    receipt = json.loads(baseline.RECYCLING_RECEIPT.read_text())
    match change:
        case "dirty":
            saved["state"] = "dirty"
        case "stale":
            saved["created_at"] -= 86401
        case "future":
            saved["created_at"] += 3600
        case "incompatible":
            saved["fingerprint"] = "old"
        case "lost_meta":
            monkeypatch.setattr(node, "image_store_matches", lambda **kw: False)
        case "no_database":
            (node.data_dir / "server/db/state.db").unlink()
        case "failed":
            receipt["previous_exit_status"] = 1
        case "discard":
            receipt["previous_discard_requested"] = True
        case "interrupted":
            del receipt["previous_exit_status"]
        case "other_action":
            receipt["previous_action"] = "earlier"
        case "other_boot":
            saved["identity"]["boot_id"] = "other"
        case "missing_uid":
            del saved["identity"]["namespace_uid"]
        case "no_store":
            monkeypatch.setattr(node, "image_store_is_retainable", lambda: False)
        case "node":
            saved["identity"]["node_uid"] = "other"
        case "operator":
            saved["vm_controller_uids"]["operator"] = "other"
        case "pki":
            saved["pki_controller_uids"]["pki"] = "other"
    path.write_text("{" if change == "malformed" else json.dumps(saved))
    baseline.RECYCLING_RECEIPT.write_text(json.dumps(receipt))
    calls: list[str] = []

    def launch(*, preserve_server: bool = False, preserve_image_store: bool = True, **kwargs: bool) -> SimpleNamespace:
        assert not path.exists()
        assert kwargs == {"layers_in_memory": False, "metadata_in_memory": True}
        calls.append("restart" if preserve_server else "fresh")
        node.log_path.touch()
        if preserve_server and change == "bootstrap":
            raise baseline.RestartError("bootstrap failed after cleanup")
        assert preserve_image_store == (change != "no_store" and (preserve_server or change != "bootstrap"))
        return SimpleNamespace(pid=2, poll=lambda: None)

    def check(_node: baseline.K3s, *, restarting: bool) -> None:
        assert restarting
        if change == "probe":
            raise RuntimeError("wedged")

    monkeypatch.setattr(node, "start", launch)
    monkeypatch.setattr(node, "stop", lambda process: calls.append("stop"))
    monkeypatch.setattr(baseline, "check_endpoint_controller", check)
    with stopped.stopped_baseline(node, "inputs") as (marker, warm):
        assert warm == (change == "none")
        assert not path.exists()
        assert marker["state"] == "dirty"
        assert marker["identity"]["pid"] == 2
        if warm:
            assert marker["created_at"] == saved["created_at"]
        else:
            assert "vm_controller_uids" not in marker
        marker["state"] = "clean"
    assert json.loads(path.read_text())["action_instance"] == "next"
    assert not baseline._BASELINE_MARKER.exists()
    if change == "none":
        assert calls == ["restart", "stop"]
    elif change == "bootstrap":
        assert calls == ["restart", "fresh", "stop"]
    elif change in {"probe", "node", "operator", "pki"}:
        assert calls == ["restart", "stop", "fresh", "stop"]
    else:
        assert calls == ["fresh", "stop"]


@pytest.mark.parametrize("failure", ["uncertified", "exception", "stop", "fallback_stop", "exited"])
def test_failed_cleanup_cannot_publish(node: baseline.K3s, monkeypatch: pytest.MonkeyPatch, failure: str) -> None:
    calls = []

    def stop(_process: Any) -> None:
        calls.append("stop")
        if failure in {"stop", "fallback_stop"}:
            raise RuntimeError("stop failed")

    monkeypatch.setattr(node, "stop", stop)
    if failure == "exited":
        monkeypatch.setattr(node, "start", lambda **kwargs: SimpleNamespace(pid=2, poll=lambda: 1))
    if failure == "fallback_stop":
        monkeypatch.setattr(node, "kubectl", lambda *args, **kwargs: "unexpected")
    if failure == "uncertified":
        with stopped.stopped_baseline(node, "inputs"):
            pass
    else:

        def close() -> None:
            with stopped.stopped_baseline(node, "inputs") as (marker, _):
                marker["state"] = "clean"
                if failure == "exception":
                    raise RuntimeError("trace close failed")

        with pytest.raises(RuntimeError, match="exited" if failure == "exited" else "failed"):
            close()
    assert calls == ["stop"]
    assert not (node.data_dir / "stopped.json").exists()


@pytest.mark.parametrize("missing", ["permission", "mount", "private"])
def test_restart_requires_private_authorized_disk(
    node: baseline.K3s, monkeypatch: pytest.MonkeyPatch, missing: str
) -> None:
    if missing == "permission":
        monkeypatch.delenv("AGENTPLANE_K3S_EXECUTOR_PERSISTENCE")
    elif missing == "mount":
        monkeypatch.setattr(Path, "is_mount", lambda path: False)
    else:
        monkeypatch.setattr(baseline, "RECYCLING_DATA", node.data_dir / "other")
    with pytest.raises(RuntimeError, match="authorized private"), stopped.stopped_baseline(node, "inputs"):
        pytest.fail("unauthorized restart")


if __name__ == "__main__":
    pytest_bazel.main()
