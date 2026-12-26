"""Postgres-backed failure atomicity for the native Anthropic Messages adapter."""

import asyncio
import json
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel

from agentplane.env.native.testing.model_endpoint import SseEvent
from agentplane.proto import event_pb2
from agentplane.sampler import config_pb2
from agentplane.sampler.api import sampler_admin_pb2, sampler_pb2
from agentplane.sampler.testing import (
    SESSION_ID,
    Endpoint,
    change_model,
    change_reasoning_effort,
    create_request,
    service,
    submit_input,
    turn_completed,
    wait_for_command,
    with_fields,
)
from agentplane.sampler.testing_store import IntentSnapshot, Store, expire_retry_window

# gazelle:include_dep //agentplane/sampler:testing_fixtures
pytest_plugins = ("agentplane.sampler.testing_fixtures",)

ROUTE = "anthropic-native-test"
TURN_ID = "anthropic-truncated"
TIMEOUT_SECONDS = 40


def anthropic_event(kind: str, **fields: Any) -> SseEvent:
    payload = {"type": kind, **fields}
    return SseEvent(kind, f"data: {json.dumps(payload, separators=(',', ':'))}\n\n".encode())


def native_config(base: config_pb2.Settings) -> config_pb2.Settings:
    base.connections["anthropic"].CopyFrom(
        config_pb2.Connection(
            base_url=base.connections["provider"].base_url,
            auth=config_pb2.Auth(anthropic_api_key=config_pb2.AnthropicApiKeyAuth(credential="fixture-anthropic-key")),
        )
    )
    base.models[ROUTE].CopyFrom(
        config_pb2.Model(
            connection="anthropic",
            provider_model="claude-fixture",
            reasoning_efforts=["high", "low"],
            api="anthropic_messages",
            exec_tool_encoding=config_pb2.EXEC_ENCODING_JSON,
            anthropic_messages=config_pb2.AnthropicMessages(
                max_tokens=256,
                thinking=config_pb2.AnthropicThinking(adaptive=config_pb2.AnthropicAdaptiveThinking()),
                strict_tool_input=True,
                eager_input_streaming=True,
                compaction=config_pb2.AnthropicCompaction(max_tokens=128),
            ),
        )
    )
    return base


def message_start(message_id: str) -> SseEvent:
    return anthropic_event(
        "message_start",
        message={
            "id": message_id,
            "type": "message",
            "role": "assistant",
            "content": [],
            "model": "claude-fixture",
            "stop_reason": None,
            "stop_sequence": None,
            "usage": {"input_tokens": 7, "output_tokens": 0},
        },
    )


def end_turn_events(message_id: str) -> tuple[SseEvent, ...]:
    return (
        message_start(message_id),
        anthropic_event("content_block_start", index=0, content_block={"type": "text", "text": ""}),
        anthropic_event("content_block_delta", index=0, delta={"type": "text_delta", "text": "seed context"}),
        anthropic_event("content_block_stop", index=0),
        anthropic_event(
            "message_delta", delta={"stop_reason": "end_turn", "stop_sequence": None}, usage={"output_tokens": 3}
        ),
        anthropic_event("message_stop"),
    )


def assert_reconstructed_request(intent: IntentSnapshot, expected: dict[str, Any]) -> None:
    assert intent.body == expected, "reconstructed content differs from the captured provider request"
    assert intent.request.get("profile_id"), "request has no stored profile reference"
    assert "body" not in intent.request
    assert "wire_request" not in intent.request
    assert {"authorization", "x-api-key"}.isdisjoint(
        key.lower() for field in ("headers", "extra_headers") for key in intent.request.get(field, {})
    )


@pytest.mark.parametrize("compact", [False, True])
async def test_anthropic_group_switch_replays_signed_window(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path, compact: bool
) -> None:
    native_config(config)
    config.models["replacement"].CopyFrom(with_fields(config.models[ROUTE], provider_model="claude-next"))
    config.context_compatibility_route_groups["fixture"].routes.extend([ROUTE, "replacement"])
    thinking = {"type": "thinking", "thinking": "Fixture reasoning", "signature": "signed-thinking"}
    text_block = {"type": "text", "text": "Saved."}
    expected = [thinking, text_block]

    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        request.session_id = SESSION_ID
        request.spec.model = ROUTE
        request.spec.reasoning_effort = "low"
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=SESSION_ID, command_id="seed", text="Remember violet.")
        async with await endpoint.next() as exchange:
            seed = exchange.request.body
            await exchange.send(
                message_start("msg_seed"),
                anthropic_event("content_block_start", index=0, content_block=thinking),
                anthropic_event("content_block_stop", index=0),
                anthropic_event("content_block_start", index=1, content_block=text_block),
                anthropic_event("content_block_stop", index=1),
                anthropic_event("message_delta", delta={"stop_reason": "end_turn"}, usage={"output_tokens": 3}),
                anthropic_event("message_stop"),
            )
        await wait_for_command(store, SESSION_ID, "seed", sampler_pb2.COMMAND_OUTCOME_APPLIED)
        if compact:
            summary = {"type": "compaction", "content": "Remember violet.", "signature": "signed-compaction"}
            await stub.admin.Compact(sampler_admin_pb2.CompactRequest(session_id=SESSION_ID, command_id="compact"))
            async with await endpoint.next() as exchange:
                await exchange.send(
                    message_start("msg_compact"),
                    anthropic_event("content_block_start", index=0, content_block=summary),
                    anthropic_event("content_block_stop", index=0),
                    anthropic_event("message_delta", delta={"stop_reason": "compaction"}, usage={"output_tokens": 3}),
                    anthropic_event("message_stop"),
                )
            await wait_for_command(store, SESSION_ID, "compact", sampler_pb2.COMMAND_OUTCOME_APPLIED)
            expected = [summary]
        await change_model(stub, session_id=SESSION_ID, command_id="switch", model="replacement", timeout_s=None)
        await submit_input(stub, session_id=SESSION_ID, command_id="recall", text="Which color?")
        async with await endpoint.next() as exchange:
            body = exchange.request.body
            assert body["model"] == "claude-next"
            assert body["system"] == seed["system"]
            assert body["tools"] == seed["tools"]
            assert [m["content"] for m in body["messages"] if m["role"] == "assistant"] == [expected]
            await exchange.send(*end_turn_events("msg_recalled"))
        await wait_for_command(store, SESSION_ID, "recall", sampler_pb2.COMMAND_OUTCOME_APPLIED)


async def test_anthropic_effort_change_during_a_turn_joins_its_next_step(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, tmp_path: Path
) -> None:
    native_config(config).models[ROUTE].anthropic_messages.per_message_effort = True
    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        request.session_id = SESSION_ID
        request.spec.model = ROUTE
        request.spec.reasoning_effort = "low"
        await stub.harness_host.CreateSession(request, timeout=10)
        await submit_input(stub, session_id=SESSION_ID, command_id="turn", text="Use the tool.")
        async with await endpoint.next() as exchange:
            # Admitted while the step samples; it joins after the step's tool result.
            await change_reasoning_effort(stub, session_id=SESSION_ID, command_id="raise", effort="high")
            await exchange.send(
                message_start("msg_tool"),
                anthropic_event(
                    "content_block_start",
                    index=0,
                    content_block={"type": "tool_use", "id": "call_tool", "name": "exec", "input": {}},
                ),
                anthropic_event(
                    "content_block_delta",
                    index=0,
                    delta={"type": "input_json_delta", "partial_json": '{"code":"text(42)"}'},
                ),
                anthropic_event("content_block_stop", index=0),
                anthropic_event("message_delta", delta={"stop_reason": "tool_use"}, usage={"output_tokens": 4}),
                anthropic_event("message_stop"),
            )
        async with await endpoint.next() as exchange:
            body = exchange.request.body
            assert body["output_config"] == {"effort": "low"}
            *_, result, control = body["messages"]
            assert result["role"] == "user"
            assert any(block.get("tool_use_id") == "call_tool" for block in result["content"])
            assert control == {"role": "system", "content": [], "output_config": {"effort": "high"}}
            # The turn ends at this step, so a change admitted now applies after it.
            await change_reasoning_effort(stub, session_id=SESSION_ID, command_id="lower", effort="low")
            await exchange.send(*end_turn_events("msg_done"))
        assert (
            await turn_completed(stub, SESSION_ID, "turn", timeout_s=TIMEOUT_SECONDS)
        ).status == event_pb2.TURN_STATUS_COMPLETED
        await wait_for_command(store, SESSION_ID, "raise", sampler_pb2.COMMAND_OUTCOME_APPLIED)
        await wait_for_command(store, SESSION_ID, "lower", sampler_pb2.COMMAND_OUTCOME_APPLIED)


@pytest.mark.parametrize("operation", ["partial_exec", "failed_compaction"])
async def test_anthropic_truncated_stream_retries_without_committing_partial_data(
    database_url: str, endpoint: Endpoint, config: config_pb2.Settings, store: Store, operation: str, tmp_path: Path
) -> None:
    config = native_config(config)
    async with service(config, database_url) as stub:
        request = create_request(tmp_path)
        request.session_id = SESSION_ID
        request.spec.model = ROUTE
        request.spec.reasoning_effort = "low"
        await stub.harness_host.CreateSession(request, timeout=10)

        if operation == "failed_compaction":
            await submit_input(
                stub, session_id=SESSION_ID, command_id="anthropic-seed", text="Save the pre-compaction context."
            )
            async with await endpoint.next() as exchange:
                assert exchange.request.body["stream"] is True
                assert exchange.headers.get("x-api-key") == "fixture-anthropic-key"
                await exchange.send(*end_turn_events("msg_seed"))
            assert (
                await turn_completed(stub, SESSION_ID, "anthropic-seed", timeout_s=TIMEOUT_SECONDS)
            ).status == event_pb2.TURN_STATUS_COMPLETED
            transcript_before = await store.transcript_items(SESSION_ID)
            active_before = await store.active_context(SESSION_ID)
            await stub.admin.Compact(
                sampler_admin_pb2.CompactRequest(session_id=SESSION_ID, command_id="anthropic-compact-failed"),
                timeout=10,
            )
            compact_request = None
            for attempt in range(3):
                async with asyncio.timeout(15):
                    exchange = await endpoint.next()
                async with exchange:
                    if attempt == 2:
                        await expire_retry_window(store, "anthropic-compact-failed")
                    current_request = exchange.request.body
                    assert current_request["compaction"] == {"type": "summarize"}
                    compact_messages = current_request.get("messages")
                    assert isinstance(compact_messages, list)
                    assert compact_messages
                    if compact_request is None:
                        compact_request = current_request
                    else:
                        assert current_request == compact_request, "compaction retry changed the frozen request"
                    await exchange.send(
                        message_start(f"msg_compaction_incomplete_{attempt + 1}"),
                        anthropic_event(
                            "content_block_start",
                            index=0,
                            content_block={
                                "type": "compaction",
                                "content": "summary that must not be committed",
                                "signature": "fixture-signature",
                            },
                        ),
                        anthropic_event("content_block_stop", index=0),
                        anthropic_event(
                            "message_delta", delta={"stop_reason": "compaction"}, usage={"output_tokens": 5}
                        ),
                    )
                    await exchange.close()
            assert compact_request is not None
            command = await wait_for_command(
                store, SESSION_ID, "anthropic-compact-failed", sampler_pb2.COMMAND_OUTCOME_FAILED
            )
            assert command.failure_reason
            assert await store.transcript_items(SESSION_ID) == transcript_before, (
                "failed compaction changed the transcript"
            )
            assert await store.active_context(SESSION_ID) == active_before, "failed compaction changed active context"
            compaction_intents = await store.assert_abandoned_attempts(
                "anthropic-compact-failed", "compaction", await store.intents(), count=3
            )
            for intent in compaction_intents:
                assert_reconstructed_request(intent, compact_request)
            snapshot = await store.get_session(SESSION_ID)
            assert not snapshot.blocked, "exhausting provider retries blocked the Session"

            await submit_input(
                stub,
                session_id=SESSION_ID,
                command_id="input-after-failed-compaction",
                text="Continue after compaction failure.",
            )
            async with await endpoint.next() as exchange:
                next_body = exchange.request.body
                assert "Continue after compaction failure." in json.dumps(next_body)
                await exchange.send(*end_turn_events("msg_after_compaction_failure"))
            assert (
                await turn_completed(stub, SESSION_ID, "input-after-failed-compaction", timeout_s=TIMEOUT_SECONDS)
            ).status == event_pb2.TURN_STATUS_COMPLETED
            await wait_for_command(
                store, SESSION_ID, "input-after-failed-compaction", sampler_pb2.COMMAND_OUTCOME_APPLIED
            )
        else:
            await submit_input(
                stub, session_id=SESSION_ID, command_id=TURN_ID, text="Ask the eager JSON tool to run once."
            )
            body = None
            for attempt in range(3):
                async with asyncio.timeout(15):
                    exchange = await endpoint.next()
                async with exchange:
                    if attempt == 2:
                        await expire_retry_window(store, TURN_ID)
                    current_body = exchange.request.body
                    assert exchange.headers.get("x-api-key") == "fixture-anthropic-key"
                    assert exchange.headers.get("anthropic-version") == "2023-06-01"
                    assert current_body["tools"][0]["eager_input_streaming"] is True
                    if body is None:
                        body = current_body
                    else:
                        assert current_body == body, "sampling retry changed the frozen request"
                    await exchange.send(
                        message_start(f"msg_tool_incomplete_{attempt + 1}"),
                        anthropic_event(
                            "content_block_start",
                            index=0,
                            content_block={"type": "tool_use", "id": "call_uncommitted", "name": "exec", "input": {}},
                        ),
                        anthropic_event(
                            "content_block_delta",
                            index=0,
                            delta={"type": "input_json_delta", "partial_json": '{"code":"text(\'must not execute\')"}'},
                        ),
                        anthropic_event("content_block_stop", index=0),
                        anthropic_event("message_delta", delta={"stop_reason": "tool_use"}, usage={"output_tokens": 4}),
                    )
                    await exchange.close()
            assert body is not None
            terminal = await turn_completed(stub, SESSION_ID, TURN_ID, timeout_s=TIMEOUT_SECONDS)
            assert terminal.status == event_pb2.TURN_STATUS_FAILED
            command = await wait_for_command(store, SESSION_ID, TURN_ID, sampler_pb2.COMMAND_OUTCOME_FAILED)
            assert command.failure_reason
            assert not (await store.get_session(SESSION_ID)).blocked
            intents = await store.intents()
            sampling_intents = await store.assert_abandoned_attempts(TURN_ID, "sampling", intents, count=3)
            for intent in sampling_intents:
                assert_reconstructed_request(intent, body)
            assert not any(intent.request.get("kind") == "tool" for intent in intents), (
                "partial tool arguments crossed the terminal provider-message boundary"
            )
            assert not any(item.get("role") == "assistant" for item in await store.transcript_items(SESSION_ID)), (
                "an incomplete provider response was appended to canonical context"
            )
            assert not await store.has_live_cell(SESSION_ID), "partial tool call dispatched an executor cell"

            await submit_input(
                stub,
                session_id=SESSION_ID,
                command_id="input-after-truncated-sampling",
                text="Continue after provider failure.",
            )
            async with await endpoint.next() as exchange:
                assert "Continue after provider failure." in json.dumps(exchange.request.body)
                await exchange.send(*end_turn_events("msg_after_sampling_failure"))
            assert (
                await turn_completed(stub, SESSION_ID, "input-after-truncated-sampling", timeout_s=TIMEOUT_SECONDS)
            ).status == event_pb2.TURN_STATUS_COMPLETED
            await wait_for_command(
                store, SESSION_ID, "input-after-truncated-sampling", sampler_pb2.COMMAND_OUTCOME_APPLIED
            )


# gazelle:include_dep @pypi//protobuf

if __name__ == "__main__":
    pytest_bazel.main()
