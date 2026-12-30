"""A real central-sampler agent against the live model provider (LiteLLM), with real Postgres, V8 host and executor.

Run explicitly; it is `manual` and needs the BuildBuddy `OPENAI_API_KEY` secret:
`bbr test //agentplane/sampler:test_live_provider.live --config=live-openai
--test_tag_filters=live_openai_api`.

`OPENAI_MODEL` serves the full-context case. `OPENAI_API_MODEL` (default `DEFAULT_API_MODEL`) serves the continued
case and must be a route whose provider keeps responses: an OpenAI API route, since ChatGPT-subscription routes
refuse `store`.
"""

import json
import os
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import pytest
import pytest_bazel

from agentplane.proto import event_pb2
from agentplane.sampler import config_pb2
from agentplane.sampler.testing import create_request, service, settings, submit, with_fields
from agentplane.sampler.testing_store import IntentSnapshot, Store
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/sampler:testing_fixtures
pytest_plugins = ("agentplane.sampler.testing_fixtures",)

# A live turn samples the model several times and runs a nested command; generous but bounded.
TURN_TIMEOUT_SECONDS = 240
# Bound the live test's wait independently of the sampler's provider phase budgets.
FOLLOW_SECONDS = TURN_TIMEOUT_SECONDS + 30
EFFORT = "low"
DEFAULT_API_MODEL = "openai/oai-responses/gpt-6-luna"


@dataclass(frozen=True)
class Route:
    model_env: str
    # The model when the environment does not name one.
    default_model: str | None
    responses: config_pb2.Responses
    exec_tool_encoding: config_pb2.ExecEncoding


@pytest.mark.live_openai_api
@pytest.mark.parametrize(
    "route",
    [
        pytest.param(
            Route(
                model_env="OPENAI_MODEL",
                default_model=None,
                responses=config_pb2.Responses(api_dialect=config_pb2.RESPONSES_DIALECT_LITE),
                exec_tool_encoding=config_pb2.EXEC_ENCODING_FREEFORM,
            ),
            id="full",
        ),
        # An OpenAI API route continuing a stored response over HTTP.
        pytest.param(
            Route(
                model_env="OPENAI_API_MODEL",
                default_model=DEFAULT_API_MODEL,
                responses=config_pb2.Responses(
                    api_dialect=config_pb2.RESPONSES_DIALECT_LITE,
                    store=True,
                    continuation=config_pb2.RESPONSES_CONTINUATION_PREVIOUS_RESPONSE,
                ),
                exec_tool_encoding=config_pb2.EXEC_ENCODING_JSON,
            ),
            id="stored",
        ),
    ],
)
async def test_agent_runs_a_nested_command_and_continues(
    database_url: str,
    store: Store,
    execution_target: str,
    codex_binary: str,
    code_mode_host: str,
    tmp_path: Path,
    route: Route,
) -> None:
    model = os.environ.get(route.model_env, route.default_model)
    assert model, f"{route.model_env} names no model"
    base = settings("https://unused.invalid", execution_target, codex_binary, code_mode_host, undeclared_outputs_dir())
    config = with_fields(
        base,
        models={
            model: config_pb2.Model(
                connection="provider",
                provider_model=model,
                reasoning_efforts=[EFFORT],
                api="responses",
                responses=route.responses,
                exec_tool_encoding=route.exec_tool_encoding,
            )
        },
        connections={
            "provider": config_pb2.Connection(
                base_url=os.environ["OPENAI_BASE_URL"].rstrip("/").removesuffix("/v1"),
                auth=config_pb2.Auth(bearer=config_pb2.BearerAuth(credential=os.environ["OPENAI_API_KEY"])),
            )
        },
    )
    token = f"sampler-live-{uuid4().hex}"
    request = create_request(tmp_path)
    request.spec.model = model
    request.spec.reasoning_effort = EFFORT
    async with service(config, database_url) as stub:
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
        tool_intents = await store.tool_intents()

    assert first.completed.status == event_pb2.TURN_STATUS_COMPLETED, first.completed.error
    assert second.completed.status == event_pb2.TURN_STATUS_COMPLETED, second.completed.error
    nested = [intent for intent in tool_intents if intent.request.tool_name == "exec_command"]
    assert any(intent.result is not None and token.encode() in intent.result.output for intent in nested), [
        intent.request for intent in nested
    ]
    # The model's own answers: the first reports the command output, the second recalls it from the
    # continued conversation (encrypted reasoning, `reasoning.context=all_turns`).
    assert any(token in text for text in first.assistant_text), first.assistant_text
    assert any(token in text for text in second.assistant_text), second.assistant_text

    # One provider call per sampling request: a refused continuation resends the request in full.
    sampling = {intent.id: intent for intent in intents if intent.request.get("kind") == "sampling"}
    calls = [call for call in await store.provider_calls(request.session_id) if call.intent_id in sampling]
    assert {call.intent_id for call in calls} == sampling.keys()
    assert [[head["http_status"] for head in call.heads] for call in calls] == [[200]] * len(calls)
    continued = [[record["previous_response_id"] for record in call.continuations] for call in calls]
    if route.responses.HasField("continuation"):
        # Every request after the first continues the response before it.
        response_ids = [response_id(sampling[call.intent_id]) for call in calls]
        assert continued == [[], *([previous] for previous in response_ids[:-1])]
    else:
        assert continued == [[]] * len(calls)


def response_id(intent: IntentSnapshot) -> str:
    assert intent.result is not None, f"sampling intent {intent.id} has no result"
    identifier = json.loads(intent.result.responses.response)["id"]
    assert isinstance(identifier, str)
    return identifier


if __name__ == "__main__":
    pytest_bazel.main()
