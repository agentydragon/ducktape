"""Gym tasks as Inspect AI evals: agent contestants in a date-clamped sandbox.

Each gym task becomes an inspect `Sample` whose `files` land the
as-of-truncated dossier under `/data`. The sandbox compose is generated per
`as_of`: the agent container's only network route is the wayback proxy
sidecar (`x/loom/wayback/proxy`), which answers every URL with the newest
Internet Archive capture at-or-before the task's `as_of` — the as-of
discipline stays physical (no direct egress) while the agent can research the
pre-cutoff web. The react agent explores with a single bash tool (python3 +
a data toolkit are in the sandbox image, run via the shell) and must call
`submit` with the bare answer JSON; the scorer applies the gym's proper
losses (full metric set in `Score.metadata`, headline metric as the value).

Runs need two images on the local Docker daemon: the proxy
(`bazelisk run //x/loom/wayback/proxy:load`) and the agent sandbox
(`docker build -t loom-gym-sandbox:latest x/loom/gym/sandbox/`). For real evals
point `wayback_upstream` at the shared cluster pull-through cache so IA is
never hammered directly — from out of cluster use its authed gateway route
(`https://wayback-cache.allegedly.works` + `wayback_upstream_auth="Bearer
<token>"` from the `wayback-cache-token` secret); in-cluster use the
unauthed `http://wayback-cache.wayback-cache.svc:8080`.
"""

from __future__ import annotations

import json
import logging
import os
import tempfile
from collections import defaultdict
from collections.abc import Sequence
from datetime import date
from pathlib import Path
from typing import Any

import yaml

# Aliased to avoid colliding with the gym's own Task.
from inspect_ai import Task as InspectTask
from inspect_ai.agent import AgentSubmit, react
from inspect_ai.dataset import MemoryDataset, Sample
from inspect_ai.model import CompactionSummary
from inspect_ai.scorer import Score, Target, mean, scorer
from inspect_ai.solver import TaskState
from inspect_ai.tool import ToolDef, ToolParams, ToolResult, bash
from inspect_ai.util import sandbox

from x.loom.gym import scoring
from x.loom.gym.answer_schema import answer_instruction, parse_answer, question_schema
from x.loom.gym.dossier import series_dossier
from x.loom.gym.monthly_series import MonthlySeries
from x.loom.gym.task import Question, Task

logger = logging.getLogger(__name__)

WAYBACK_PROXY_IMAGE_TAG = "wayback-proxy:latest"
# Built from x/loom/gym/sandbox/Dockerfile: python:3.14-slim + pandas, numpy,
# scipy, statsmodels, python-dateutil, requests, bash, curl.
SANDBOX_IMAGE_TAG = "loom-gym-sandbox:latest"
DEFAULT_WAYBACK_UPSTREAM = "https://web.archive.org"

# Standard host CA bundle. In a TLS-inspecting egress environment (e.g. Claude
# Code web) it carries the inspection CA, so mounting it into the proxy lets the
# proxy's upstream HTTPS to the cache/IA validate. Elsewhere it's just the host's
# normal public trust — mounting it is a harmless no-op. The agent container
# never gets it (its only route is the proxy, whose own MITM CA it already
# trusts); only the proxy's outbound hop needs it. Only mounted when the daemon
# is local (see `_docker_daemon_is_local`): a host bind-mount can't resolve on a
# remote daemon's filesystem.
HOST_CA_BUNDLE = Path("/etc/ssl/certs/ca-certificates.crt")
_PROXY_EGRESS_CA = "/etc/ssl/proxy-egress-ca.crt"


def _docker_daemon_is_local() -> bool:
    """Whether the Docker daemon shares this process's filesystem (local socket).

    The egress-CA host bind-mount below only resolves when daemon and client share
    a filesystem. Against a remote daemon (`DOCKER_HOST=tcp://…`, e.g. the in-cluster
    `docker-ci` DinD) the bind-mount references a path that doesn't exist daemon-side,
    so it must be skipped — and in-cluster the proxy reaches the cache over a
    publicly-valid cert that its own default trust already validates.
    """
    host = os.environ.get("DOCKER_HOST", "")
    return host == "" or host.startswith("unix://")


AGENT_CA = "/wayback-ca/mitmproxy-ca-cert.pem"
# Probe through the proxy itself (mitmproxy has no origin-form endpoint): the
# addon answers the reserved wayback-proxy.local host directly.
_HEALTH_PROBE = (
    "import urllib.request; "
    'urllib.request.build_opener(urllib.request.ProxyHandler({"http": "http://127.0.0.1:8080"}))'
    '.open("http://wayback-proxy.local/healthz", timeout=3)'
)


def _sandbox_compose(
    as_of: date, upstream: str, upstream_auth: str, agent_image: str, manifest_path: str, *, archive: bool
) -> dict[str, object]:
    """The per-as_of sandbox compose as a data structure (serialized with yaml).

    With `archive=True` the agent's only network peer is the wayback proxy
    (internal network, no other route); WAYBACK_AS_OF is a baked literal, not
    compose env interpolation, so the clamp is pinned per sandbox and can never
    be influenced from inside the agent container. The agent trusts the proxy's
    MITM CA via the standard env-var contract so https:// fetches validate
    without rewriting to http://.

    With `archive=False` the agent gets a single no-network service: no proxy,
    no archive access, so it must forecast from the mounted /data files and its
    own knowledge of events on or before `as_of`.
    """
    if not archive:
        return {
            "services": {
                "default": {
                    "image": agent_image,
                    "x-local": True,
                    "init": True,
                    "command": "tail -f /dev/null",
                    "cpus": 1.0,
                    "mem_limit": "2gb",
                    "network_mode": "none",
                }
            }
        }
    proxy_env = {
        "WAYBACK_AS_OF": str(as_of),
        "WAYBACK_UPSTREAM": upstream,
        "WAYBACK_UPSTREAM_AUTH": upstream_auth,
        "WAYBACK_MANIFEST_PATH": manifest_path,
        "WAYBACK_CONFDIR": "/wayback-ca",
    }
    proxy_volumes = ["wayback-ca:/wayback-ca"]
    # Mount the host CA bundle into the proxy when present so its upstream HTTPS
    # validates behind a TLS-inspecting egress proxy (the agent never sees it).
    # Skipped against a remote daemon, where a host bind-mount cannot resolve.
    if HOST_CA_BUNDLE.is_file() and _docker_daemon_is_local():
        proxy_env["SSL_CERT_FILE"] = _PROXY_EGRESS_CA
        proxy_env["REQUESTS_CA_BUNDLE"] = _PROXY_EGRESS_CA
        proxy_volumes.append(f"{HOST_CA_BUNDLE}:{_PROXY_EGRESS_CA}:ro")
    return {
        "services": {
            "default": {
                "image": agent_image,
                "x-local": True,
                "init": True,
                "command": "tail -f /dev/null",
                "cpus": 1.0,
                "mem_limit": "2gb",
                "networks": ["sandbox"],
                "environment": {
                    "http_proxy": "http://proxy:8080",
                    "HTTP_PROXY": "http://proxy:8080",
                    "https_proxy": "http://proxy:8080",
                    "HTTPS_PROXY": "http://proxy:8080",
                    "SSL_CERT_FILE": AGENT_CA,
                    "REQUESTS_CA_BUNDLE": AGENT_CA,
                    "CURL_CA_BUNDLE": AGENT_CA,
                    "NODE_EXTRA_CA_CERTS": AGENT_CA,
                },
                "volumes": ["wayback-ca:/wayback-ca:ro"],
                "depends_on": {"proxy": {"condition": "service_healthy"}},
            },
            "proxy": {
                # x-local: the proxy image is bazel-built and docker-loaded, never
                # in a registry — without this Inspect attempts a doomed `compose pull`.
                "image": WAYBACK_PROXY_IMAGE_TAG,
                "x-local": True,
                "init": True,
                # Root only to populate the fresh (root-owned) wayback-ca volume
                # with the generated CA; the agent mounts it read-only.
                "user": "0:0",
                "networks": ["sandbox", "egress"],
                "environment": proxy_env,
                "volumes": proxy_volumes,
                # host.docker.internal lets upstream point at a host port: a kubectl
                # port-forward of the cluster wayback-cache, or a test's fake IA.
                "extra_hosts": ["host.docker.internal:host-gateway"],
                "healthcheck": {
                    "test": ["CMD", "python3", "-c", _HEALTH_PROBE],
                    "interval": "2s",
                    "timeout": "5s",
                    "retries": 15,
                    "start_period": "10s",
                },
            },
        },
        # internal: the agent has no route out except the proxy.
        "networks": {"sandbox": {"internal": True}, "egress": {}},
        "volumes": {"wayback-ca": {}},
    }


# The sandbox image's Dockerfile is the single source of truth for the agent's
# toolkit. We show it verbatim so the inventory in the prompt can never drift from
# what's actually installed (read at import; it ships as runfiles data of this lib).
_SANDBOX_DOCKERFILE = (Path(__file__).resolve().parent / "sandbox" / "Dockerfile").read_text()

_TOOLKIT = (
    "python3 is available; your sandbox is built from this Dockerfile, so rely on exactly what it "
    "installs (run analysis with e.g. `python3 - <<'PY' ... PY` or `python3 -c '...'`):\n"
    f"```dockerfile\n{_SANDBOX_DOCKERFILE}```"
)

AGENT_PROMPT = (
    "You are a careful forecaster. You have one tool: bash. Data files are under /data (start with "
    "/data/README.txt). Each bash call runs in a FRESH shell — variables and working state do NOT "
    "persist between calls, so make every command self-contained. " + _TOOLKIT + "\n"
    "You have access to a snapshotted archive of today's internet through a preconfigured proxy: "
    "ordinary http:// and https:// URLs both work (curl, urllib, and requests honor the proxy and its "
    "CA automatically) — use it to gather information. If /data/sources.txt exists, it lists URLs worth "
    "starting from. When confident, call the submit tool with your forecast — its arguments are the "
    "structured answer fields, which the tool schema enforces."
)

AGENT_PROMPT_NO_ARCHIVE = (
    "You are a careful forecaster. You have one tool: bash. Data files are under /data (start with "
    "/data/README.txt). Each bash call runs in a FRESH shell — variables and working state do NOT "
    "persist between calls, so make every command self-contained. " + _TOOLKIT + "\n"
    "You have NO network access: rely only on the /data files and your own knowledge. "
    "When confident, call the submit tool with your forecast — its arguments are the structured "
    "answer fields, which the tool schema enforces."
)
# Container path the proxy sidecar writes its served-evidence manifest to;
# the scorer reads it back per sample (W3 of the wayback proxy plan).
MANIFEST_PATH = "/tmp/wayback-manifest.jsonl"


def write_sandbox_compose(
    directory: Path,
    as_of: date,
    upstream: str,
    agent_image: str = SANDBOX_IMAGE_TAG,
    upstream_auth: str = "",
    *,
    archive: bool = True,
) -> Path:
    """The sandbox compose for one as_of: with archive, the agent's only route is
    the clamped proxy; without it, the agent has no network at all."""
    path = directory / f"sandbox-{as_of}-{'archive' if archive else 'noarchive'}.yaml"
    compose = _sandbox_compose(as_of, upstream, upstream_auth, agent_image, MANIFEST_PATH, archive=archive)
    path.write_text(yaml.safe_dump(compose, sort_keys=False))
    return path


_SOURCES_HEADER = (
    "URLs worth checking for this question, from today's archived internet. They are starting points "
    "only — fetch them (http:// or https://) through the proxy and branch out as you see fit.\n"
)


def _sources_txt(task: Task) -> str:
    """Evidence leads as a plaintext URL list in /data — not prompt text, and
    URLs only (no titles): the agent reads it if it chooses (tokens pay per
    use), titles never leak a curator's framing, and the URLs stay leads to
    investigate rather than harness-asserted facts."""
    return _SOURCES_HEADER + "".join(f"{item.url}\n" for item in task.evidence)


def sample_for_task(task: Task, dossier: dict[str, str], compose_path: Path, *, archive: bool = True) -> Sample:
    # "Today is <as_of>" frames the as_of as the present, so the contestant
    # naturally reasons only from then-knowable information; the archive clamp and
    # truncated /data enforce that physically. With archive, point it at the
    # snapshotted internet; without, it forecasts from /data + its own knowledge.
    research_line = (
        "You can gather information from the snapshotted archive of today's internet through the proxy"
        " (start from /data/sources.txt if it exists).\n"
        if archive
        else ""
    )
    instructions = (
        f"Today is {task.as_of}. Answer this question:\n"
        f"{task.question.text}\n"
        f"It resolves on {task.resolution_date}.\n"
        + research_line
        + f"When you are done, call the submit tool with your forecast: {answer_instruction(task.question)}."
    )
    files = {f"/data/{name}": content for name, content in dossier.items()}
    # No archive means no way to fetch the source URLs, so don't land them.
    if archive and task.evidence:
        files["/data/sources.txt"] = _sources_txt(task)
    return Sample(
        id=task.task_id,
        input=instructions,
        target=json.dumps(task.outcome.model_dump(mode="json")),
        files=files,
        metadata={"gym_task": task.model_dump(mode="json")},
        sandbox=("docker", str(compose_path)),
    )


def headline_metric(metrics: dict[str, float], kind: str) -> str:
    # binary and categorical scoring both emit log_loss; quantile (scalar) emits
    # mean_pinball[_log]. Categorical must not fall through to mean_pinball — it
    # isn't a key _score_categorical produces, so the lookup would KeyError.
    if kind in ("binary", "categorical"):
        return "log_loss"
    return "mean_pinball_log" if "mean_pinball_log" in metrics else "mean_pinball"


async def _read_manifest() -> list[dict[str, object]]:
    try:
        manifest_text = await sandbox("proxy").read_file(MANIFEST_PATH)
    except FileNotFoundError:
        # The proxy creates the manifest lazily on its first emitted record;
        # absence just means this sample neither fetched nor hit an upstream error.
        return []
    return [json.loads(line) for line in manifest_text.splitlines() if line]


@scorer(metrics=[mean()])
def gym_proper_loss(*, archive: bool = True):
    async def score_fn(state: TaskState, target: Target) -> Score:
        gym_task = Task.model_validate(state.metadata["gym_task"])
        # No-archive runs have no `proxy` service, so sandbox("proxy") would raise.
        records = await _read_manifest() if archive else []
        # Records are untyped JSON the proxy emitted; split by `kind` so served
        # evidence and upstream failures (IA 5xx) are surfaced as distinct
        # diagnostics rather than one mixed list the consumer must re-sort.
        served = [r for r in records if r.get("kind") == "served"]
        upstream_errors = [r for r in records if r.get("kind") == "upstream_error"]
        evidence = {"served_evidence": served, "upstream_errors": upstream_errors}
        # A contestant that emits no parseable answer (ran out of turns, wrote
        # prose) is a non-submission, not a crash: record it as NaN with the
        # reason so the run can report a submission rate separately from loss.
        try:
            answer = parse_answer(gym_task, json.loads(state.output.completion))
        except (json.JSONDecodeError, ValueError, KeyError) as error:
            return Score(
                value=float("nan"),
                answer=state.output.completion,
                metadata={"submission_error": f"{type(error).__name__}: {error}", **evidence},
            )
        task_score = scoring.score(gym_task, answer)
        return Score(
            value=task_score.metrics[headline_metric(task_score.metrics, gym_task.question.kind)],
            answer=state.output.completion,
            metadata={**task_score.metrics, **evidence},
        )

    return score_fn


def _submit_tool(question: Question) -> ToolDef:
    """Submit tool whose input_schema is the question's strict answer shape.

    react's default submit takes a free-form `answer` string, which a sloppy
    model can leave empty or fill with prose — an unparseable non-submission
    (observed live: glm-4.5 researched a task then submitted an empty payload →
    `JSONDecodeError`). Carrying `question_schema(question)` as the tool's
    parameters instead makes the Anthropic-shaped API enforce a well-formed
    forecast object — the same forced-schema path the bare baseline uses, which
    z.ai's GLM honors — so the model cannot submit the wrong shape. The
    structured arguments are returned as JSON for the scorer's parse_answer.
    (inspect's JSONSchema drops the numeric min/max bounds it doesn't model;
    the Answer pydantic models re-enforce them on parse.)
    """

    # Signature must be exactly `**kwargs: Any` — Inspect's tool-arg coercion
    # special-cases that to pass the model's structured arguments through
    # unchanged; any other name/annotation makes it bind a VAR_KEYWORD parameter
    # and inject `inspect.Parameter.empty` (a type, which then fails to serialize).
    async def submit(**kwargs: Any) -> ToolResult:
        return json.dumps(kwargs)

    return ToolDef(
        submit,
        name="submit",
        description=f"Submit your final forecast: {answer_instruction(question)}.",
        parameters=ToolParams.model_validate(question_schema(question)),
    )


def agent_eval_task(
    tasks: Sequence[Task],
    series: Sequence[MonthlySeries],
    *,
    wayback_upstream: str = DEFAULT_WAYBACK_UPSTREAM,
    wayback_upstream_auth: str = "",
    agent_image: str = SANDBOX_IMAGE_TAG,
    compose_dir: Path | None = None,
    archive: bool = True,
    compaction_threshold_tokens: int | None = None,
) -> list[InspectTask]:
    """Inspect tasks over gym tasks: one sandbox compose per distinct as_of, and
    one Inspect task per distinct answer schema. The react submit tool carries a
    single question's strict shape (`_submit_tool`), so tasks are grouped by it —
    a uniform-kind panel (e.g. the binary market set) stays a single task.

    With `archive=False` the sandbox has no network: the agent forecasts from
    /data and its own knowledge only (the wayback_upstream* args go unused)."""
    if compose_dir is None:
        compose_dir = Path(tempfile.mkdtemp(prefix="gym-sandbox-"))
    as_ofs = {task.as_of for task in tasks}
    dossiers = {as_of: series_dossier(series, as_of) for as_of in as_ofs}
    composes = {
        as_of: write_sandbox_compose(
            compose_dir, as_of, wayback_upstream, agent_image, wayback_upstream_auth, archive=archive
        )
        for as_of in as_ofs
    }
    by_schema: dict[str, list[Task]] = defaultdict(list)
    for task in tasks:
        by_schema[json.dumps(question_schema(task.question), sort_keys=True)].append(task)
    compaction = (
        CompactionSummary(threshold=compaction_threshold_tokens) if compaction_threshold_tokens is not None else None
    )
    return [
        InspectTask(
            name=f"agent_eval_{group[0].question.kind}_{index}",
            dataset=MemoryDataset(
                [sample_for_task(task, dossiers[task.as_of], composes[task.as_of], archive=archive) for task in group]
            ),
            solver=react(
                prompt=AGENT_PROMPT if archive else AGENT_PROMPT_NO_ARCHIVE,
                tools=[bash(timeout=180)],
                submit=AgentSubmit(tool=_submit_tool(group[0].question), answer_only=True),
                compaction=compaction,
            ),
            scorer=gym_proper_loss(archive=archive),
        )
        for index, group in enumerate(by_schema.values())
    ]
