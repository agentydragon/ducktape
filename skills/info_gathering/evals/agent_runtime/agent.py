from __future__ import annotations

import json
from collections.abc import Iterable, Sequence
from typing import Any, Literal

import pydantic_core

from openai_utils.model import (
    AssistantMessage,
    AssistantMessageOut,
    FunctionCallItem,
    FunctionCallOutputItem,
    FunctionToolParam,
    InputItem,
    Model,
    ReasoningItem,
    ResponseOutItem,
    ResponsesRequest,
    SystemMessage,
    UserMessage,
)
from openai_utils.pydantic_strict_mode import validate_openai_strict_mode_schema
from skills.info_gathering.evals.agent_runtime.events import AssistantText, ToolCall
from skills.info_gathering.evals.agent_runtime.handler import BaseHandler
from skills.info_gathering.evals.agent_runtime.tool_provider import (
    ImageContent,
    ResultContent,
    TextContent,
    ToolOutputData,
    ToolProvider,
    ToolResult,
)


def _make_strict_function_tool(tool_name: str, description: str, input_schema: dict[str, Any]) -> FunctionToolParam:
    validate_openai_strict_mode_schema(input_schema, tool_name)
    return FunctionToolParam(name=tool_name, description=description, parameters=input_schema, strict=True)


MAX_TOOL_RESULT_BYTES = 10 * 1024 * 1024  # 10 MiB


def _check_size(result: str) -> None:
    if len(result) > MAX_TOOL_RESULT_BYTES:
        raise RuntimeError(f"Tool output too large: {len(result)} > {MAX_TOOL_RESULT_BYTES}")


def _content_is_redundant(content: list[ResultContent], sc: ToolOutputData) -> bool:
    if len(content) != 1:
        return False
    block = content[0]
    if not isinstance(block, TextContent):
        return False
    try:
        return bool(json.loads(block.text) == sc)
    except json.JSONDecodeError, AttributeError:
        return False


def _tool_result_to_openai(result: ToolResult) -> str:
    """Encode a tool result as the Responses API string output; prefix errors with `ERROR`."""
    sc = result.structured_content
    content = list(result.content) if result.content else []
    is_error = result.is_error

    if sc is not None and (not content or _content_is_redundant(content, sc)):
        json_str = pydantic_core.to_json(sc, fallback=str).decode("utf-8")
        _check_size(json_str)
        if is_error:
            return f"ERROR\n{json_str}"
        return json_str

    if content:
        parts = []
        if is_error:
            parts.append("ERROR")
        for block in content:
            if isinstance(block, TextContent):
                parts.append(block.text)
            elif isinstance(block, ImageContent):
                raise NotImplementedError(
                    f"Image content ({block.mime_type}) cannot be serialized as a function call output string"
                )
        text = "\n".join(parts)
        _check_size(text)
        return text

    return "ERROR" if is_error else ""


def _sanitize_tool_result(result: ToolResult) -> ToolResult:
    """Strip NUL bytes from the result's text and structured content, and prepend a note counting them."""
    null_count = 0

    def sanitize(value: Any) -> Any:
        nonlocal null_count
        if isinstance(value, str):
            if "\x00" in value:
                null_count += value.count("\x00")
                return value.replace("\x00", "")
            return value
        if isinstance(value, dict):
            return {k: sanitize(v) for k, v in value.items()}
        if isinstance(value, list):
            return [sanitize(item) for item in value]
        return value

    new_content: list[ResultContent] = []
    for block in result.content:
        if isinstance(block, TextContent):
            new_content.append(TextContent(text=sanitize(block.text)))
        else:
            new_content.append(block)

    # Sanitize structured_content if present (use `is not None` — empty list [] is valid)
    new_sc = sanitize(result.structured_content) if result.structured_content is not None else None

    if null_count > 0:
        warning = f"NOTE: {null_count} null byte(s) removed from tool output"
        if new_content and isinstance(new_content[0], TextContent):
            new_content[0] = TextContent(text=f"{warning}\n{new_content[0].text}")
        else:
            new_content.insert(0, TextContent(text=warning))

    return ToolResult(content=new_content, structured_content=new_sc, is_error=result.is_error)


class Agent:
    def __init__(
        self,
        *,
        tool_provider: ToolProvider,
        client: Model,
        handlers: Iterable[BaseHandler],
        tool_choice: Literal["auto", "required"],
    ) -> None:
        """Keep `tool_choice` fixed for the agent's lifetime."""
        self._tool_provider = tool_provider
        self._client = client
        self._tool_choice = tool_choice
        self._transcript: list[InputItem] = []
        self._handlers = list(handlers)

    def process_message(self, message: UserMessage | SystemMessage) -> None:
        self._transcript.append(message)

    def to_openai_messages(self) -> list[InputItem]:
        """Snapshot the transcript for a stateless Responses request."""
        # Preserve message isolation. Pydantic deepcopy has hung under pytest-xdist -n16.
        return [
            type(item).model_validate_json(item.model_dump_json())
            if isinstance(item, UserMessage | AssistantMessage | SystemMessage)
            else item
            for item in self._transcript
        ]

    async def step(self) -> None:
        """Record the complete response before running calls that still need an output."""
        tool_schemas = await self._tool_provider.list_tools()
        req = ResponsesRequest(
            input=self.to_openai_messages(),
            tool_choice=self._tool_choice,
            store=True,
            parallel_tool_calls=False,
            tools=[_make_strict_function_tool(t.name, t.description, t.input_schema) for t in tool_schemas],
        )
        response = await self._client.sample(self._client.prepare(req))
        pending = self._record_output(response.output)
        for handler in self._handlers:
            handler.on_response(self._client.model)
        for call in pending:
            result = await self._invoke(call)
            output = _tool_result_to_openai(_sanitize_tool_result(result))
            self._transcript.append(FunctionCallOutputItem(call_id=call.call_id, output=output))

    async def _invoke(self, call: FunctionCallItem) -> ToolResult:
        try:
            arguments = json.loads(call.arguments) if call.arguments else {}
        except json.JSONDecodeError as e:
            return ToolResult.error(f"Invalid JSON in tool arguments: {e!s}")
        if not isinstance(arguments, dict):
            return ToolResult.error(f"Tool arguments must be a JSON object, got {type(arguments).__name__}")
        return await self._tool_provider.call_tool(call.name, arguments)

    def _record_output(self, items: Sequence[ResponseOutItem]) -> list[FunctionCallItem]:
        seen_ids = {
            item.id for item in self._transcript if isinstance(item, ReasoningItem | FunctionCallItem) and item.id
        }
        answered = {item.call_id for item in self._transcript if isinstance(item, FunctionCallOutputItem)}
        calls: list[FunctionCallItem] = []
        for item in items:
            if isinstance(item, ReasoningItem | FunctionCallItem) and item.id in seen_ids:
                continue
            if isinstance(item, AssistantMessageOut):
                self._transcript.append(item.to_input_item())
                # TODO: Preserve part boundaries in handler events. Empty parts still contribute newlines.
                text = AssistantText(text="\n".join(part.text for part in item.content))
                for handler in self._handlers:
                    handler.on_assistant_text_event(text)
            elif isinstance(item, FunctionCallItem):
                if not item.call_id:
                    raise RuntimeError("FunctionCallItem missing call_id")
                self._transcript.append(item)
                calls.append(item)
                for handler in self._handlers:
                    handler.on_tool_call_event(ToolCall(name=item.name, args_json=item.arguments, call_id=item.call_id))
            elif isinstance(item, FunctionCallOutputItem):
                if not item.call_id:
                    raise ValueError(f"FunctionCallOutputItem has invalid call_id: {item.call_id!r}")
                _check_size(item.output)
                self._transcript.append(item)
                answered.add(item.call_id)
            else:
                self._transcript.append(item)

        # A response can supply the output before or after the corresponding call.
        return [call for call in calls if call.call_id not in answered]
