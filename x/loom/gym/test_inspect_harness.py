from __future__ import annotations

import asyncio
import json
import math
import subprocess
import threading
from collections.abc import Iterator
from datetime import date
from pathlib import Path
from textwrap import dedent
from typing import Any

import pytest
import pytest_bazel
import yaml

# Aliased to avoid shadowing the builtin.
from inspect_ai import eval as inspect_eval
from inspect_ai.model import CompactionSummary, ModelName, ModelOutput, get_model
from inspect_ai.scorer import Target
from inspect_ai.solver import Generate, Solver, TaskState
from more_itertools import one

from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from finance.calendar_months import offset_calendar_month
from third_party.containers import python_3_14_slim
from x.loom.gym.dossier import series_dossier
from x.loom.gym.inspect_harness import (
    WAYBACK_PROXY_IMAGE_TAG,
    _submit_tool,
    agent_eval_task,
    gym_proper_loss,
    sample_for_task,
    write_sandbox_compose,
)
from x.loom.gym.monthly_series import AnchorGrid, MonthlySeries
from x.loom.gym.series_tasks import SeriesTaskSpec, tasks_for_spec
from x.loom.gym.task import BinaryOutcome, EvidenceItem, ScalarOutcome, ScalarQuestion, Task
from x.loom.wayback.proxy import fake_ia, wayback_proxy_image

# Linear ramp over 2020-01..2020-12: from anchor 2020-01 (level 100) the ramp
# reaches 112 by +6m, crossing the 1.05x threshold (105) → outcome YES. Its
# as_of (2020-02-01) postdates the fake IA's canned capture (2020-01-15), so
# the clamped proxy serves that capture to the agent.
RAMP = MonthlySeries(
    series_id="ramp",
    description="test ramp",
    unit="units",
    provenance="synthetic",
    values={offset_calendar_month(date(2020, 1, 1), n): 100.0 + 2 * n for n in range(12)},
)

GYM_TASK = one(
    tasks_for_spec(
        SeriesTaskSpec(series=RAMP, binary_thresholds=((6, 1.05),), scalar_horizons=()),
        grid=AnchorGrid(date(2020, 1, 1), step_months=12),
    )
)

# The same task with an evidence lead pointing at the fake IA's canned page,
# given as an https:// URL: the agent discovers it in /data/sources.txt and
# fetches it through the clamped MITM proxy without rewriting to http://.
EVIDENCE_TASK = GYM_TASK.model_copy(
    update={
        "evidence": (
            EvidenceItem(
                url=fake_ia.EXAMPLE_ORIGINAL,
                archived_url=f"https://web.archive.org/web/{fake_ia.GOOD_TS}/{fake_ia.EXAMPLE_ORIGINAL}",
                date=date(2020, 1, 15),
                title="archived example.com homepage",
            ),
        )
    }
)


def test_sample_carries_dossier_task_and_sandbox(tmp_path: Path) -> None:
    assert GYM_TASK.outcome == BinaryOutcome(value=True)
    compose_path = write_sandbox_compose(tmp_path, GYM_TASK.as_of, "https://web.archive.org")
    sample = sample_for_task(GYM_TASK, series_dossier([RAMP], GYM_TASK.as_of), compose_path)
    assert sample.files is not None
    assert {"/data/README.txt", "/data/ramp_monthly.csv"} <= set(sample.files)
    assert "/data/sources.txt" not in sample.files
    assert sample.metadata is not None
    assert sample.metadata["gym_task"]["task_id"] == GYM_TASK.task_id
    assert json.loads(str(sample.target))["value"] is True
    assert "call the submit tool" in str(sample.input)
    assert sample.sandbox is not None
    assert sample.sandbox.config == str(compose_path)


def test_scalar_sample_metadata_reaches_scorer(tmp_path: Path) -> None:
    task = Task(
        task_id="scalar-metadata-test",
        as_of=date(2024, 7, 1),
        resolution_date=date(2024, 7, 2),
        question=ScalarQuestion(text="What will the value be?", unit="units"),
        outcome=ScalarOutcome(value=10.0),
        outcome_source="test fixture",
    )
    sample = sample_for_task(task, {}, tmp_path / "unused-compose.yaml", archive=False)
    sample_id = sample.id
    assert sample_id is not None
    state = TaskState(
        model=ModelName("mockllm/model"),
        sample_id=sample_id,
        epoch=1,
        input=str(sample.input),
        messages=[],
        target=Target(str(sample.target)),
        output=ModelOutput(
            model="mockllm/model",
            completion=json.dumps({"quantiles": {"0.1": 9, "0.25": 9, "0.5": 9, "0.75": 9, "0.9": 9}}),
        ),
        metadata=sample.metadata,
    )

    score = asyncio.run(gym_proper_loss(archive=False)(state, Target(str(sample.target))))

    assert score is not None
    assert score.value == pytest.approx(0.5 * math.log(10 / 9))
    assert score.metadata is not None
    assert "submission_error" not in score.metadata


def test_submit_tool_enforces_answer_shape() -> None:
    # The strict submit tool is what stops empty/prose non-submissions: its
    # parameters require the answer field and forbid anything else, so the
    # (Anthropic-shaped) API rejects a malformed tool call before it reaches us.
    tool = _submit_tool(GYM_TASK.question)
    assert tool.name == "submit"
    assert tool.parameters.required == ["p"]
    assert set(tool.parameters.properties) == {"p"}
    assert tool.parameters.additionalProperties is False
    # A well-formed call echoes the structured args as JSON for the scorer to parse.
    assert json.loads(asyncio.run(tool.tool(p=0.8))) == {"p": 0.8}


def test_agent_eval_task_wires_optional_summary_compaction(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    react_kwargs: dict[str, Any] = {}

    def fake_react(**kwargs: Any) -> Solver:
        react_kwargs.update(kwargs)

        async def fake_solver(state: TaskState, generate: Generate) -> TaskState:
            del generate
            return state

        return fake_solver

    monkeypatch.setattr("x.loom.gym.inspect_harness.react", fake_react)

    one(agent_eval_task([EVIDENCE_TASK], [RAMP], compose_dir=tmp_path, compaction_threshold_tokens=115_000))

    compaction = react_kwargs["compaction"]
    assert isinstance(compaction, CompactionSummary)
    assert compaction.threshold == 115_000


def test_evidence_lands_as_url_file_never_in_prompt(tmp_path: Path) -> None:
    compose_path = write_sandbox_compose(tmp_path, EVIDENCE_TASK.as_of, "https://web.archive.org")
    sample = sample_for_task(EVIDENCE_TASK, series_dossier([RAMP], EVIDENCE_TASK.as_of), compose_path)
    assert sample.files is not None
    sources = sample.files["/data/sources.txt"]
    # URLs only — no titles (a title could carry the curator's framing).
    url_lines = [line for line in sources.splitlines() if line.startswith("http")]
    assert url_lines == [fake_ia.EXAMPLE_ORIGINAL]
    assert "archived example.com homepage" not in sources
    # Evidence is data the agent chooses to read, not prompt content.
    assert fake_ia.EXAMPLE_ORIGINAL not in str(sample.input)


def test_sandbox_compose_isolates_agent_behind_clamped_proxy(tmp_path: Path) -> None:
    compose_path = write_sandbox_compose(tmp_path, date(2020, 2, 1), "http://host.docker.internal:9999")
    config = yaml.safe_load(compose_path.read_text())
    # The agent's only network is internal; its sole peer is the proxy, whose
    # clamp date is a baked literal the agent cannot influence.
    agent = config["services"]["default"]
    assert agent["networks"] == ["sandbox"]
    assert "network_mode" not in agent
    assert config["networks"]["sandbox"]["internal"] is True
    assert config["services"]["proxy"]["environment"]["WAYBACK_AS_OF"] == "2020-02-01"


def test_egress_ca_mount_skipped_for_remote_daemon(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    # The proxy's egress-CA is a host bind-mount, so it only resolves when the
    # daemon shares our filesystem. Against a remote daemon (DOCKER_HOST=tcp://,
    # e.g. the in-cluster docker-ci DinD) it must be omitted, or the proxy fails
    # to start on a path that doesn't exist daemon-side.
    ca = tmp_path / "ca.crt"
    ca.write_text("x")
    monkeypatch.setattr("x.loom.gym.inspect_harness.HOST_CA_BUNDLE", ca)

    monkeypatch.setenv("DOCKER_HOST", "tcp://remote-dind.test.invalid:2376")
    remote = yaml.safe_load(write_sandbox_compose(tmp_path, date(2020, 2, 1), "http://up:9999").read_text())
    remote_proxy = remote["services"]["proxy"]
    assert all("proxy-egress-ca" not in volume for volume in remote_proxy["volumes"])
    assert "SSL_CERT_FILE" not in remote_proxy["environment"]

    monkeypatch.delenv("DOCKER_HOST", raising=False)
    local = yaml.safe_load(write_sandbox_compose(tmp_path, date(2020, 2, 1), "http://up:9999").read_text())
    local_proxy = local["services"]["proxy"]
    assert f"{ca}:/etc/ssl/proxy-egress-ca.crt:ro" in local_proxy["volumes"]
    assert local_proxy["environment"]["SSL_CERT_FILE"] == "/etc/ssl/proxy-egress-ca.crt"


def test_no_archive_compose_is_route_less(tmp_path: Path) -> None:
    # archive=False yields a single no-network service: no proxy, no networks
    # block, so the agent must forecast from /data and its own knowledge.
    compose_path = write_sandbox_compose(tmp_path, date(2020, 2, 1), "http://host.docker.internal:9999", archive=False)
    config = yaml.safe_load(compose_path.read_text())
    agent = config["services"]["default"]
    assert agent["network_mode"] == "none"
    assert "networks" not in config


def test_no_archive_sample_omits_sources_and_proxy_mention(tmp_path: Path) -> None:
    compose_path = write_sandbox_compose(tmp_path, EVIDENCE_TASK.as_of, "https://web.archive.org", archive=False)
    sample = sample_for_task(EVIDENCE_TASK, series_dossier([RAMP], EVIDENCE_TASK.as_of), compose_path, archive=False)
    assert sample.files is not None
    # No network means no way to fetch the leads, so they are not landed.
    assert "/data/sources.txt" not in sample.files
    assert "proxy" not in str(sample.input).lower()


@pytest.fixture
def fake_upstream_port() -> Iterator[int]:
    # The fake IA needs its event loop RUNNING for the whole test (a parked
    # loop still TCP-accepts via the kernel backlog but never serves — the
    # proxy then hangs on its upstream call). inspect_eval() owns this
    # thread's loop, so the fake gets a dedicated loop on a daemon thread.
    loop = asyncio.new_event_loop()
    thread = threading.Thread(target=loop.run_forever, daemon=True)
    thread.start()
    runner = asyncio.run_coroutine_threadsafe(fake_ia.start(host="0.0.0.0"), loop).result(timeout=30)
    yield int(runner.addresses[0][1])
    asyncio.run_coroutine_threadsafe(runner.cleanup(), loop).result(timeout=30)
    loop.call_soon_threadsafe(loop.stop)
    thread.join(timeout=30)
    loop.close()


def _docker(*args: str) -> str:
    return subprocess.run(["docker", *args], capture_output=True, text=True, check=False).stdout


def _dump_sandbox_diagnostics_and_cleanup(upstream_port: int) -> None:
    """Proxy-side truth (container logs incl. the evidence manifest, network
    config, host-gateway reachability) into undeclared outputs, then tear down
    what sandbox_cleanup=False kept alive — RBE workers share a docker daemon
    across actions."""
    out = undeclared_outputs_dir()
    listing = _docker(
        "ps",
        "-a",
        "--filter",
        f"ancestor={WAYBACK_PROXY_IMAGE_TAG}",
        "--format",
        '{{.ID}} {{.Label "com.docker.compose.project"}}',
    )
    (out / "proxy_containers.txt").write_text(listing)
    projects = set()
    for line in listing.splitlines():
        container_id, _, project = line.partition(" ")
        result = subprocess.run(["docker", "logs", container_id], capture_output=True, text=True, check=False)
        (out / f"proxy-{container_id}.log").write_text(result.stdout + result.stderr)
        (out / f"proxy-{container_id}-hostconfig.json").write_text(
            _docker(
                "inspect",
                "--format",
                "{{json .HostConfig.ExtraHosts}} {{json .NetworkSettings.Networks}}",
                container_id,
            )
        )
        probe = subprocess.run(
            [
                "docker",
                "exec",
                container_id,
                "python3",
                "-c",
                "import socket\n"
                "print('resolves to', socket.gethostbyname('host.docker.internal'))\n"
                f"socket.create_connection(('host.docker.internal', {upstream_port}), timeout=5)\n"
                "print('upstream reachable')",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        (out / f"proxy-{container_id}-upstream-probe.txt").write_text(probe.stdout + probe.stderr)
        if project:
            projects.add(project)
    for project in sorted(projects):
        network_ids = _docker("network", "ls", "-q", "--filter", f"label=com.docker.compose.project={project}")
        for network_id in network_ids.split():
            (out / f"network-{network_id}.json").write_text(_docker("network", "inspect", network_id))
        subprocess.run(
            ["docker", "compose", "-p", project, "down", "-v", "--remove-orphans"], capture_output=True, check=False
        )


def test_agent_answers_in_sandbox(tmp_path: Path, fake_upstream_port: int) -> None:
    # Scripted model: discover the evidence lead in /data/evidence.jsonl,
    # fetch it through the clamped proxy, read the mounted dossier with bash,
    # then submit p=0.8. Proves end-to-end: sandbox up with the proxy
    # sidecar, archived web reachable from an otherwise route-less container,
    # evidence-as-files, the served-evidence manifest landing in the score,
    # and the gym's proper loss (outcome YES → -ln(0.8)).
    load_oci_image(wayback_proxy_image.LAYOUT_RLOCATION, image_ref=WAYBACK_PROXY_IMAGE_TAG)
    agent_image = load_oci_image(python_3_14_slim.LAYOUT_RLOCATION)
    # Bash-only tool: the agent runs python via the shell. Fetch the https://
    # evidence lead through the clamped MITM proxy unmodified — urllib honors
    # https_proxy and trusts the proxy CA via SSL_CERT_FILE. The harness's rich
    # sandbox image is for real runs; the mechanics test uses the lightweight
    # bazel-loaded python:3.14-slim (also has bash + urllib).
    fetch_cmd = dedent(
        """
        python3 - <<'PY'
        import urllib.request
        url = next(line for line in open("/data/sources.txt") if line.startswith("http")).strip()
        print("lead:", url)
        with urllib.request.urlopen(url, timeout=30) as response:
            print(response.status, response.headers["X-Wayback-Timestamp"])
            print(response.read().decode())
        PY
        """
    )
    model = get_model(
        "mockllm/model",
        custom_outputs=[
            ModelOutput.for_tool_call("mockllm/model", "bash", {"command": fetch_cmd}),
            ModelOutput.for_tool_call("mockllm/model", "bash", {"command": "head -3 /data/ramp_monthly.csv"}),
            # The submit tool now carries the strict answer schema, so its
            # arguments are the structured fields (p), not a free-form JSON string.
            ModelOutput.for_tool_call("mockllm/model", "submit", {"p": 0.8}),
        ],
    )
    try:
        logs = inspect_eval(
            agent_eval_task(
                [EVIDENCE_TASK],
                [RAMP],
                wayback_upstream=f"http://host.docker.internal:{fake_upstream_port}",
                agent_image=agent_image,
                compose_dir=tmp_path,
            ),
            model=model,
            log_dir=str(tmp_path / "logs"),
            display="none",
            sandbox_cleanup=False,
        )
    finally:
        _dump_sandbox_diagnostics_and_cleanup(fake_upstream_port)
    log = one(logs)
    assert log.status == "success", log.error
    assert log.samples is not None
    sample = one(log.samples)
    tool_texts = [message.text for message in sample.messages if message.role == "tool"]
    assert any(fake_ia.GOOD_TS in text and "archived example.com" in text for text in tool_texts), tool_texts
    assert any("2020-01" in text for text in tool_texts), tool_texts
    assert sample.scores is not None
    score = sample.scores["gym_proper_loss"]
    assert score.value == pytest.approx(-math.log(0.8))
    assert score.metadata is not None
    # The structured submit registered cleanly as the scored answer: the strict
    # tool's arguments round-trip into the completion and the scorer parses them,
    # taking the success path (no `submission_error` fallback).
    assert "submission_error" not in score.metadata
    assert json.loads(str(score.answer)) == {"p": 0.8}
    # W3: the proxy's served-evidence manifest rides along in the score.
    served = one(score.metadata["served_evidence"])
    assert served["url"] == fake_ia.EXAMPLE_ORIGINAL
    assert served["capture_ts"] == fake_ia.GOOD_TS
    assert served["sha256"]


if __name__ == "__main__":
    pytest_bazel.main()
