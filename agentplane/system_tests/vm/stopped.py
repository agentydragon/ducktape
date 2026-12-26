"""Restart a certified KubeVirt API on the same private Docker runner."""

import contextlib
import json
import logging
import os
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any

from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.k3s import baseline
from agentplane.system_tests.k3s.baseline import K3s
from agentplane.system_tests.vm import infrastructure

logger = logging.getLogger(__name__)


def _check_controllers(k3s: K3s, saved: dict[str, Any]) -> None:
    def read(*args: str) -> str:
        return k3s.kubectl(*args, "--request-timeout=5s", timeout=10)

    if infrastructure.baseline_identity(read) != saved["vm_controller_uids"]:
        raise RuntimeError("KubeVirt or Kyverno identity changed")
    for name, uid in saved["pki_controller_uids"].items():
        if read("get", f"deployment/{name}", "-n", "cert-manager", "-o", "jsonpath={.metadata.uid}") != uid:
            raise RuntimeError("PKI controller identity changed")


def _stopped_rejection(k3s: K3s, saved: dict[str, Any], fingerprint: str, receipt: dict[str, Any]) -> str | None:
    if saved.get("state") != "clean":
        return "dirty"
    if (
        not receipt.get("previous_action")
        or saved.get("action_instance") != receipt["previous_action"]
        or receipt.get("previous_exit_status") != 0
        or receipt.get("previous_discard_requested") is not False
    ):
        return "uncertified_predecessor"
    if saved.get("fingerprint") != fingerprint:
        return "fingerprint_mismatch"
    created = saved.get("created_at")
    # Bound the age of accumulated cluster state even on a continuously busy worker.
    if not isinstance(created, (int, float)) or not 0 <= time.time() - created < 24 * 60 * 60:
        return "expired"
    identity = saved.get("identity")
    if (
        not isinstance(identity, dict)
        or identity.get("boot_id") != Path("/proc/sys/kernel/random/boot_id").read_text().strip()
        or identity.get("node_internal_ip") != k3s.node_ip
        or not identity.get("namespace_uid")
        or not identity.get("node_uid")
        or not all(
            isinstance(saved.get(key), dict) and saved[key] for key in ("vm_controller_uids", "pki_controller_uids")
        )
    ):
        return "identity_changed"
    if not k3s.image_store_matches(layers_in_memory=False, metadata_in_memory=True):
        return "image_store_lost"
    if not (k3s.data_dir / "server/db/state.db").is_file():
        return "missing_database"
    return None


@contextlib.contextmanager
def stopped_baseline(k3s: K3s, fingerprint: str) -> Iterator[tuple[dict[str, Any], bool]]:
    """Keep the API database on the private Docker disk. No server outlives its action."""
    if (
        os.environ.get("AGENTPLANE_K3S_EXECUTOR_PERSISTENCE") != "1"
        or k3s.data_dir != baseline.RECYCLING_DATA
        or not k3s.data_dir.is_mount()
    ):
        raise RuntimeError("stopped baseline requires an authorized private runner disk")
    receipt = json.loads(baseline.RECYCLING_RECEIPT.read_text())
    baseline.stop_previous()
    path = k3s.data_dir / "stopped.json"
    with tracer.start_as_current_span("system_test.k3s.baseline.open") as span:
        span.set_attribute("persistence.fingerprint", fingerprint)
        store = k3s.image_store_is_retainable()
        saved: dict[str, Any] = {}
        reason: str | None = "missing_marker"
        if path.exists():
            try:
                raw = json.loads(path.read_text())
                saved = raw if isinstance(raw, dict) else {}
            except ValueError:
                logger.warning("discarding malformed stopped baseline")
            # Consume before starting. An interrupted action must never leave a reusable API.
            path.unlink()
            reason = _stopped_rejection(k3s, saved, fingerprint, receipt) if store else "image_store_lost"
        process = None
        identity = None
        if reason is None:
            try:
                process = k3s.start(layers_in_memory=False, metadata_in_memory=True, preserve_server=True)
            except baseline.RestartError:
                logger.exception("failed to restart K3s, rebuilding the API and image store")
                reason = "bootstrap_failed"
                store = False
            else:
                try:
                    identity = baseline.baseline_identity(k3s, process.pid)
                    if any(identity[key] != saved["identity"].get(key) for key in ("namespace_uid", "node_uid")):
                        raise RuntimeError("K3s restarted with different Kubernetes identities")
                    baseline.check_endpoint_controller(k3s, restarting=True)
                    _check_controllers(k3s, saved)
                except BaseException as error:
                    k3s.stop(process)
                    if not isinstance(error, Exception):
                        raise
                    logger.exception("stopped API did not reconcile, rebuilding with the same image store")
                    process = None
                    reason = "restart_probe_failed"
            if process is None:
                k3s.log_path.replace(k3s.log_path.with_name("k3s-restart-failed.log"))
        warm = process is not None
        span.set_attribute("persistence.reason", reason or "restarted")
        if process is None:
            process = k3s.start(layers_in_memory=False, metadata_in_memory=True, preserve_image_store=store)
            saved = {"created_at": time.time()}
        span.set_attribute("persistence.outcome", "warm" if warm else "cold")
    try:
        if not warm:
            identity = baseline.baseline_identity(k3s, process.pid)
        assert identity is not None
        marker = dict(
            saved, state="dirty", fingerprint=fingerprint, identity=identity, action_instance=receipt["action_instance"]
        )
        yield marker, warm
    finally:
        exited = process.poll() is not None
        k3s.stop(process)
    if exited:
        raise RuntimeError("K3s exited before clean shutdown")
    if marker["state"] == "clean":
        temporary = path.with_suffix(".tmp")
        temporary.write_text(json.dumps(marker))
        temporary.replace(path)
