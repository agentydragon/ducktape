"""A real central-sampler agent against the live model provider (LiteLLM), with real Postgres, V8 host and executor.

Run explicitly; it is `manual` and needs the BuildBuddy `OPENAI_API_KEY` secret:
`bbr test //agentplane/sampler:test_live_provider.live --config=live-openai
--test_tag_filters=live_openai_api`.
"""

import json
import os
from pathlib import Path
from uuid import uuid4

import pytest
import pytest_bazel
from pydantic import SecretStr

from agentplane.proto import event_pb2
from agentplane.sampler.settings import AuthConfig, ConnectionConfig, ModelConfig, ResponsesConfig
from agentplane.sampler.testing import create_request, service, settings, submit
from agentplane.sampler.testing_store import Store
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/sampler:testing_fixtures
pytest_plugins = ("agentplane.sampler.testing_fixtures",)

# A live turn samples the model several times and runs a nested command; generous but bounded.
TURN_TIMEOUT_SECONDS = 240
# Bound the live test's wait independently of the sampler's provider phase budgets.
FOLLOW_SECONDS = TURN_TIMEOUT_SECONDS + 30
EFFORT = "low"


@pytest.mark.live_openai_api
async def test_agent_runs_a_nested_command_and_continues(
    database_url: str, store: Store, execution_target: str, codex_binary: str, code_mode_host: str, tmp_path: Path
) -> None:
    model = os.environ["OPENAI_MODEL"]
    base = settings(
        database_url, "https://unused.invalid", execution_target, codex_binary, code_mode_host, undeclared_outputs_dir()
    )
    config = base.model_copy(
        update={
            "models": {
                model: ModelConfig(
                    connection="provider",
                    provider_model=model,
                    reasoning_efforts={EFFORT},
                    api="responses",
                    responses=ResponsesConfig(dialect="lite"),
                    exec_encoding="freeform",
                )
            },
            "connections": {
                "provider": ConnectionConfig(
                    base_url=os.environ["OPENAI_BASE_URL"].rstrip("/").removesuffix("/v1"),
                    auth=AuthConfig(type="bearer", credential=SecretStr(os.environ["OPENAI_API_KEY"])),
                )
            },
        }
    )
    token = f"sampler-live-{uuid4().hex}"
    request = create_request(tmp_path)
    request.spec.model = model
    request.spec.reasoning_effort = EFFORT
    async with service(config) as stub:
        await stub.harness_host.CreateSession(request, timeout=10)
        first = await submit(
            stub,
            request.session_id,
            "first",
            f"Use exec_command to run the shell command `echo {token}`, then tell me exactly what it printed.",
            timeout_s=FOLLOW_SECONDS,
        )
        second = await submit(
            stub,
            request.session_id,
            "second",
            "What exact token did the command print? Answer with only the token.",
            timeout_s=FOLLOW_SECONDS,
        )
        intents = await store.unblocked_intents(request.session_id)

    assert first.completed.status == event_pb2.TURN_STATUS_COMPLETED, first.completed.error
    assert second.completed.status == event_pb2.TURN_STATUS_COMPLETED, second.completed.error
    nested = [
        intent
        for intent in intents
        if intent.request.get("kind") == "tool" and intent.request.get("tool_name", {}).get("name") == "exec_command"
    ]
    assert any(token in json.dumps(intent.result) for intent in nested), [intent.request for intent in nested]
    # The model's own answers: the first reports the command output, the second recalls it from the
    # continued conversation (encrypted reasoning, `reasoning.context=all_turns`).
    assert any(token in text for text in first.assistant_text), first.assistant_text
    assert any(token in text for text in second.assistant_text), second.assistant_text


if __name__ == "__main__":
    pytest_bazel.main()
