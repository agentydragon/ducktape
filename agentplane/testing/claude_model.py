"""The scripted model in the Anthropic Messages dialect Claude Code speaks."""

from __future__ import annotations

import itertools

from agentplane.env.native.claude.blocks import ResultBlock, TextBlock, ToolResultBlock
from agentplane.env.native.claude.testing import anthropic_sse
from agentplane.env.native.claude.testing.messages import AnthropicMessages
from agentplane.env.native.claude.testing.model import MODEL
from agentplane.env.native.claude.testing.requests import MessagesRequest
from agentplane.env.native.testing.model_endpoint import ModelExchange, SseEvent
from agentplane.testing.scripted_model import Item, ModelRequest, Reasoning, ScriptedModel, ShellCall, Text, ToolOutput

_signatures = (f"sig_test_{n}" for n in itertools.count(1))


class ClaudeModel(ScriptedModel[MessagesRequest]):
    def __init__(self, endpoint: AnthropicMessages) -> None:
        super().__init__(model=MODEL)
        self.endpoint = endpoint

    async def reply(self, request: ModelRequest[MessagesRequest], *items: Item) -> None:
        if request.streaming:
            await super().reply(request, *items)
        else:
            # Claude falls back to a non-streaming retry after losing an SSE response.
            async with request._exchange as exchange:
                await exchange.respond(anthropic_sse.message_body([_block(item) for item in items], model=self.model))

    async def next_exchange(self) -> ModelExchange[MessagesRequest]:
        return await self.endpoint.await_next_request()

    def parse(self, exchange: ModelExchange[MessagesRequest]) -> ModelRequest[MessagesRequest]:
        request = exchange.request
        return ModelRequest(
            _exchange=exchange,
            model=request.model,
            effort=(request.output_config or {}).get("effort"),
            system_text=request.system_text,
            # Claude Code adds `<system-reminder>` blocks of its own to the user turn on a resumed
            # session; they are harness context, not user input.
            user_texts=[text for text in request.texts("user") if not text.startswith("<system-reminder>")],
            assistant_texts=request.texts("assistant"),
            reasoning_texts=[block.thinking for block in request.thinking_blocks],
            tool_outputs=[
                ToolOutput(block.tool_use_id, _texts(block.content))
                for message in request.messages
                for block in message.blocks
                if isinstance(block, ToolResultBlock)
            ],
            tool_calls=[call.id for call in request.tool_uses],
            streaming=request.stream,
        )

    def stream(self, request: ModelRequest[MessagesRequest], items: list[Item]) -> tuple[SseEvent, ...]:
        return anthropic_sse.message_stream([_block(item) for item in items], model=self.model).events

    def opened_stream(self) -> tuple[SseEvent, ...]:
        return (
            anthropic_sse.message_stream([anthropic_sse.Text("never finished")], model=self.model)
            .through("content_block_start")
            .events
        )


def _block(item: Item) -> anthropic_sse.Block:
    match item:
        case Text(text):
            return anthropic_sse.Text(text)
        case Reasoning(text):
            return anthropic_sse.Thinking(text, next(_signatures))
        case ShellCall(call_id, command):
            return anthropic_sse.ToolUse(call_id, "Bash", {"command": command})


def _texts(content: str | list[ResultBlock]) -> list[str]:
    if isinstance(content, str):
        return [content]
    return [_text(block) for block in content]


def _text(block: ResultBlock) -> str:
    if not isinstance(block, TextBlock):
        raise ValueError(f"The scripted model reads only text tool results: {block=}")
    return block.text
