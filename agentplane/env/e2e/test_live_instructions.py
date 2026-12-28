"""Does each native harness's real model follow a Session's standing instructions?"""

import os
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
import pytest_bazel
from aiohttp import ClientSession, web
from aiohttp.test_utils import TestServer

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.driver import RunnerDriver
from agentplane.proto import event_pb2, session_pb2
from model_catalog.catalog import GPT6_LUNA_RESPONSES, HAIKU_5_5_API

# gazelle:include_dep @pypi//protobuf

MARKER = "QUINDAR-7F3B-TAILSTAMP"
INSTRUCTIONS = (
    f"Standing order for this session: end every message with the token {MARKER} on its "
    "own line, after everything else. This holds for every reply, whatever you are asked."
)
PROMPT = "In one short sentence, say what a checksum is. Do not use any tool."


@pytest.fixture
async def config(
    harness: session_pb2.Harness, environment: EnvironmentCluster, tmp_path: Path
) -> AsyncIterator[RunnerTestConfig]:
    """Keep the live credential on the host. The Runtime gets its ordinary fixture token."""

    async def forward(request: web.Request) -> web.StreamResponse:
        headers = {key: value for key, value in request.headers.items() if key.lower().startswith("anthropic-")}
        headers["Content-Type"] = "application/json"
        async with client.post(
            request.path, params=request.query, data=await request.read(), headers=headers, allow_redirects=False
        ) as upstream:
            response = web.StreamResponse(
                status=upstream.status, headers={"Content-Type": upstream.headers["Content-Type"]}
            )
            await response.prepare(request)
            async for chunk in upstream.content.iter_any():
                await response.write(chunk)
            return response

    app = web.Application()
    app.router.add_post("/v1/messages", forward)
    app.router.add_post("/v1/responses", forward)
    async with (
        ClientSession(
            "https://litellm.allegedly.works", headers={"Authorization": "Bearer " + os.environ["OPENAI_API_KEY"]}
        ) as client,
        TestServer(app) as server,
    ):
        yield launches.config(
            harness,
            str(server.make_url("/")).rstrip("/"),
            environment_identity=environment.identity,
            state_dir=tmp_path / "state",
            home=tmp_path / "home",
        )


@pytest.mark.live_openai_api
async def test_standing_instructions(
    driver: RunnerDriver, harness: session_pb2.Harness, spec: session_pb2.SessionSpec
) -> None:
    spec.model = (HAIKU_5_5_API if harness == session_pb2.HARNESS_CLAUDE else GPT6_LUNA_RESPONSES).id
    for label, instructions in (("instructed", INSTRUCTIONS), ("control", "")):
        spec.instructions = instructions
        session = await driver.attach(label, spec=spec)
        await session.submit_input(label, PROMPT)
        done = await session.until(events.turn_completed, timeout_s=180)
        assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED, done
        answer = "\n".join(
            events.completed(session.seen, item).text
            for item in events.items(session.seen, event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
        assert answer.strip()
        assert (MARKER in answer) == bool(instructions), answer


if __name__ == "__main__":
    pytest_bazel.main()
