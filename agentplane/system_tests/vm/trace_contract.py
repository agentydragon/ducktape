"""Assertions over the VM suite's driver and Environment Runtime trace artifacts."""

from __future__ import annotations

import json
from pathlib import Path


def _read_jsonl(path: Path) -> list[dict[str, object]]:
    if not path.exists():
        return []
    lines = path.read_bytes().splitlines(keepends=True)
    spans: list[dict[str, object]] = []
    for index, line in enumerate(lines):
        text = line.decode("utf-8")
        try:
            value = json.loads(text)
        except json.JSONDecodeError as error:
            incomplete_object = text.lstrip().startswith("{") and (
                error.pos == len(text) or error.msg.startswith("Unterminated string")
            )
            if index == len(lines) - 1 and not line.endswith(b"\n") and incomplete_object:
                break
            raise
        if not isinstance(value, dict):
            raise TypeError(f"trace artifact row must be an object: {path}")
        spans.append(value)
    return spans


def _attributes(span: dict[str, object]) -> dict[str, object]:
    value = span.get("attributes")
    return value if isinstance(value, dict) else {}


def _resource_uid(span: dict[str, object]) -> str | None:
    resource = span.get("resource")
    if not isinstance(resource, dict):
        return None
    uid = resource.get("environment.uid")
    return uid if isinstance(uid, str) and uid else None


def _trace_id(span: dict[str, object]) -> str | None:
    value = span.get("trace_id")
    if isinstance(value, str):
        return value
    context = span.get("context")
    if not isinstance(context, dict):
        return None
    value = context.get("trace_id")
    return value.removeprefix("0x") if isinstance(value, str) else None


def _environment_identities(spans: list[dict[str, object]], span_name: str) -> dict[str, str]:
    identities: dict[str, str] = {}
    for span in spans:
        attributes = _attributes(span)
        name = attributes.get("environment.name")
        uid = attributes.get("environment.uid")
        if span.get("name") == span_name and isinstance(name, str) and isinstance(uid, str) and uid:
            identities[name] = uid
    return identities


def _codex_session_uids(test_spans: list[dict[str, object]], scenario_ready: dict[str, str]) -> set[str]:
    uids: set[str] = set()
    for span in test_spans:
        if span.get("name") != "system_test.session.create":
            continue
        attributes = _attributes(span)
        uid = attributes.get("environment.uid")
        assert isinstance(uid, str)
        assert uid in scenario_ready.values(), f"driver session.create Environment {uid} has no ready identity"
        if attributes.get("harness") == "HARNESS_CODEX":
            uids.add(uid)
    return uids


def _assert_stages(
    stages_by_uid: dict[str, set[object]], identities: dict[str, str], required: set[str], role: str
) -> None:
    for name, uid in identities.items():
        missing = sorted(required - stages_by_uid.get(uid, set()))
        assert not missing, f"{role} Environment {name} ({uid}) is missing Environment Runtime stages: {missing}"


def assert_vm_process_trace_contract(output_dir: Path, *, environment_uids: set[str], require_codex: bool) -> None:
    test_spans = _read_jsonl(output_dir / "test-spans.jsonl")
    process_spans = _read_jsonl(output_dir / "process-spans.jsonl")
    scenario_ready = _environment_identities(test_spans, "system_test.environment.ready")
    assert environment_uids, "the VM case created no Environments"
    scenario_ready = {name: uid for name, uid in scenario_ready.items() if uid in environment_uids}
    assert set(scenario_ready.values()) == environment_uids, (
        "a VM case Environment has no ready span in test-spans.jsonl"
    )
    test_spans = [span for span in test_spans if _attributes(span).get("environment.uid") in environment_uids]

    environment_runtime_spans = [
        span for span in process_spans if span.get("service") == "agentplane-environment-runtime"
    ]
    assert environment_runtime_spans, "no Environment Runtime spans reached process-spans.jsonl"
    unattributed = sorted({str(span.get("name")) for span in environment_runtime_spans if _resource_uid(span) is None})
    assert not unattributed, "Environment Runtime spans lack resource environment.uid: " + ", ".join(unattributed)
    environment_runtime_spans = [span for span in environment_runtime_spans if _resource_uid(span) in environment_uids]
    stages_by_uid: dict[str, set[object]] = {}
    for span in environment_runtime_spans:
        if uid := _resource_uid(span):
            stages_by_uid.setdefault(uid, set()).add(span.get("name"))

    _assert_stages(
        stages_by_uid,
        scenario_ready,
        {
            "agentplane.harness_host.HarnessHost/CreateSession",
            "Environment Runtime CreateSession",
            "agentplane.env.runtime.harness.start",
            "agentplane.env.runtime.harness.handshake",
        },
        "VM",
    )
    codex_uids = _codex_session_uids(test_spans, scenario_ready)
    if require_codex:
        assert codex_uids == environment_uids, "a Codex VM case Environment has no driver session.create span"
    codex_identities = {name: uid for name, uid in scenario_ready.items() if uid in codex_uids}
    _assert_stages(
        stages_by_uid,
        codex_identities,
        {
            "agentplane.codex.app_server.start",
            "agentplane.codex.app_server.launch",
            "agentplane.codex.app_server.initialize",
            "agentplane.codex.thread.handshake",
            "agentplane.codex.tool.start",
        },
        "Codex VM",
    )
    environment_runtime_creates = [
        span for span in environment_runtime_spans if span.get("name") == "Environment Runtime CreateSession"
    ]
    rpc_create_ids = {
        (_trace_id(span), span.get("span_id"))
        for span in environment_runtime_spans
        if span.get("name") == "agentplane.harness_host.HarnessHost/CreateSession"
    }
    for span in environment_runtime_creates:
        assert (_trace_id(span), span.get("parent_span_id")) in rpc_create_ids, (
            "Environment Runtime CreateSession did not retain its gRPC parent span"
        )
        name = _attributes(span).get("environment.name")
        if isinstance(name, str) and name in scenario_ready:
            assert _resource_uid(span) == scenario_ready[name], (
                f"Environment Runtime CreateSession for {name} has wrong UID"
            )

    for span in test_spans:
        if span.get("name") != "system_test.session.create":
            continue
        create_uid = _attributes(span).get("environment.uid")
        assert isinstance(create_uid, str)
        assert create_uid, "session.create missing environment.uid"
        assert any(
            _resource_uid(operation) == create_uid and _trace_id(operation) == _trace_id(span)
            for operation in environment_runtime_creates
        ), f"session.create trace for {create_uid} did not reach its Environment Runtime operation span"
