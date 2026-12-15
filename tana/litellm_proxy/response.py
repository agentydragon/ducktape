"""Parse Tana chat responses and streams into LiteLLM results."""

from __future__ import annotations

import json
from collections.abc import AsyncIterator, Iterator, Mapping
from dataclasses import dataclass
from typing import Any, cast

import httpx
import litellm
from litellm.types.llms.openai import ChatCompletionToolCallChunk
from litellm.types.utils import GenericStreamingChunk, ModelResponse, Usage

from tana.litellm_proxy.config import TANA_PROVIDER, TanaProxyError
from tana.litellm_proxy.credentials import body_snippet
from tana.litellm_proxy.request import copy_if_set


@dataclass(frozen=True)
class TanaChatResult:
    text: str
    tool_calls: list[dict[str, Any]] | None = None
    tool_results: list[Any] | None = None
    usage: dict[str, int] | None = None
    raw: Any | None = None


def _display_model(model: str) -> str:
    if model.startswith("tana/"):
        return model
    return f"tana/{model}"


def parse_tana_response(response: httpx.Response) -> TanaChatResult:
    content_type = response.headers.get("content-type", "")
    if "json" not in content_type:
        return TanaChatResult(text=response.text)
    data = response.json()
    usage: dict[str, int] | None = None
    if isinstance(data, Mapping):
        raw_usage = data.get("usage")
        if isinstance(raw_usage, Mapping):
            usage = _normalize_usage(raw_usage)
        tool_calls = _list_of_mappings(data.get("toolCalls"))
        tool_results = data.get("toolResults") if isinstance(data.get("toolResults"), list) else None
        if "text" in data:
            return TanaChatResult(
                text=str(data["text"] or ""), tool_calls=tool_calls, tool_results=tool_results, usage=usage, raw=data
            )
        result = data.get("result")
        if isinstance(result, Mapping) and "text" in result:
            return TanaChatResult(text=str(result["text"] or ""), usage=usage, raw=data)
    if isinstance(data, str):
        return TanaChatResult(text=data, usage=usage, raw=data)
    return TanaChatResult(text=json.dumps(data, ensure_ascii=False), usage=usage, raw=data)


def parse_tana_stream_lines(lines: Iterator[str]) -> Iterator[GenericStreamingChunk]:
    parser = _TanaStreamParser()
    for line in lines:
        yield from parser.parse_line(line)
    yield from parser.finish()


async def parse_tana_stream_lines_async(lines: AsyncIterator[str]) -> AsyncIterator[GenericStreamingChunk]:
    parser = _TanaStreamParser()
    async for line in lines:
        for chunk in parser.parse_line(line):
            yield chunk
    for chunk in parser.finish():
        yield chunk


def filter_stream_chunks(chunks: Iterator[GenericStreamingChunk]) -> Iterator[GenericStreamingChunk]:
    for chunk in chunks:
        if is_empty_nonterminal_stream_chunk(chunk):
            continue
        yield chunk
        if is_terminal_stream_chunk(chunk):
            break


def is_empty_nonterminal_stream_chunk(chunk: GenericStreamingChunk) -> bool:
    return (
        not is_terminal_stream_chunk(chunk)
        and chunk.get("text") == ""
        and chunk.get("tool_use") is None
        and chunk.get("usage") is None
        and chunk.get("provider_specific_fields") is None
    )


def is_terminal_stream_chunk(chunk: GenericStreamingChunk) -> bool:
    return bool(chunk.get("is_finished") or chunk.get("finish_reason"))


class _TanaStreamParser:
    def __init__(self) -> None:
        self._pending_tool_calls: dict[str, dict[str, Any]] = {}
        self._emitted_tool_calls = False
        self._finished = False

    def finish(self) -> list[GenericStreamingChunk]:
        if self._finished:
            return []
        tool_chunks = self._flush_tool_call_chunks()
        if not tool_chunks:
            return []
        self._finished = True
        return [*tool_chunks, _stream_chunk(is_finished=True, finish_reason="tool_calls")]

    def parse_line(self, line: str) -> list[GenericStreamingChunk]:
        stripped = line.strip()
        if not stripped:
            return []
        if self._finished:
            return []

        if stripped.startswith("data:"):
            payload = stripped.removeprefix("data:").strip()
            if payload == "[DONE]":
                return []
            try:
                data = json.loads(payload)
            except json.JSONDecodeError:
                return []
            if isinstance(data, Mapping):
                return self._stream_chunks_from_event(data)
            return []

        if stripped.startswith(("d:", "e:")):
            try:
                data = json.loads(stripped[2:])
            except json.JSONDecodeError:
                return []
            if not isinstance(data, Mapping):
                return []
            return self._finish_chunks(str(data.get("finishReason") or "stop"), _normalize_stream_usage(data))

        if stripped.startswith("0:"):
            try:
                text = json.loads(stripped[2:])
            except json.JSONDecodeError:
                return []
            if isinstance(text, str) and text:
                return [_stream_chunk(text=text)]

        return []

    def _stream_chunks_from_event(self, data: Mapping[str, Any]) -> list[GenericStreamingChunk]:
        event_type = data.get("type")
        chunks: list[GenericStreamingChunk] = []
        emitted_tools = False

        if event_type == "text-delta":
            delta = data.get("delta")
            if isinstance(delta, str) and delta:
                chunks.append(_stream_chunk(text=delta))

        if event_type in {"tool-input-available", "tool-input-error"}:
            self._remember_tool_calls([data])
            emitted_tools = True

        if event_type == "error":
            error_text = data.get("errorText") or data.get("message") or data.get("error")
            raise TanaProxyError(f"Tana streaming error: {error_text or json.dumps(data, ensure_ascii=False)}")

        if event_type == "finish":
            message_metadata = data.get("messageMetadata")
            if isinstance(message_metadata, Mapping):
                self._remember_tool_calls(message_metadata.get("toolCalls"))
                provider_fields: dict[str, Any] = {}
                copy_if_set(message_metadata, provider_fields, "providerMetadata", "tana_providerMetadata")
                copy_if_set(message_metadata, provider_fields, "warnings", "tana_warnings")
                copy_if_set(message_metadata, provider_fields, "response", "tana_response")
                chunks.extend(
                    self._finish_chunks(
                        str(data.get("finishReason") or message_metadata.get("finishReason") or "stop"),
                        _normalize_stream_usage(message_metadata),
                        provider_specific_fields=provider_fields or None,
                    )
                )
            else:
                chunks.extend(
                    self._finish_chunks(str(data.get("finishReason") or "stop"), _normalize_stream_usage(data))
                )
            return chunks

        if not emitted_tools:
            self._remember_tool_calls([data])
        self._remember_tool_calls(data.get("toolCalls"))
        return chunks

    def _remember_tool_calls(self, value: Any) -> None:
        if value is None:
            return
        raw_tool_calls = value if isinstance(value, list) else list(value) if isinstance(value, tuple) else [value]
        for raw_tool_call in raw_tool_calls:
            if not isinstance(raw_tool_call, Mapping):
                continue
            normalized = _normalize_tana_tool_call(raw_tool_call)
            if normalized is None:
                continue
            tool_call_id = str(normalized["toolCallId"])
            self._pending_tool_calls[tool_call_id] = _merge_tana_tool_call(
                self._pending_tool_calls.get(tool_call_id), normalized
            )

    def _flush_tool_call_chunks(self) -> list[GenericStreamingChunk]:
        chunks: list[GenericStreamingChunk] = []
        for index, tool_call in enumerate(self._pending_tool_calls.values()):
            chunk = _openai_tool_call_chunk(tool_call, index)
            if chunk is not None:
                chunks.append(_stream_chunk(tool_use=chunk))
        self._pending_tool_calls.clear()
        if chunks:
            self._emitted_tool_calls = True
        return chunks

    def _finish_chunks(
        self, finish_reason: str, usage: dict[str, int] | None, provider_specific_fields: dict[str, Any] | None = None
    ) -> list[GenericStreamingChunk]:
        if self._finished:
            return []
        tool_chunks = self._flush_tool_call_chunks()
        self._finished = True
        return [
            *tool_chunks,
            _stream_chunk(
                is_finished=True,
                finish_reason=_stream_finish_reason(finish_reason, bool(tool_chunks) or self._emitted_tool_calls),
                usage=usage,
                provider_specific_fields=provider_specific_fields,
            ),
        ]


def _merge_tana_tool_call(existing: Mapping[str, Any] | None, new: Mapping[str, Any]) -> dict[str, Any]:
    merged = dict(existing or {})
    for key, value in new.items():
        if value is None:
            continue
        if key == "input" and key in merged and _is_empty_json_object(value) and not _is_empty_json_object(merged[key]):
            continue
        merged[key] = value
    if "input" not in merged:
        merged["input"] = {}
    return merged


def _stream_finish_reason(finish_reason: str, has_tool_calls: bool) -> str:
    if has_tool_calls and finish_reason in {"", "stop", "end_turn"}:
        return "tool_calls"
    return finish_reason


def _openai_tool_call_chunk(tool_call: Mapping[str, Any], index: int) -> ChatCompletionToolCallChunk | None:
    normalized = _normalize_tana_tool_call(tool_call)
    if normalized is None:
        return None
    arguments = normalized["input"]
    if not isinstance(arguments, str):
        arguments = json.dumps(arguments if arguments is not None else {}, ensure_ascii=False)
    return cast(
        ChatCompletionToolCallChunk,
        {
            "id": str(normalized["toolCallId"]),
            "type": "function",
            "function": {"name": str(normalized["toolName"]), "arguments": arguments},
            "index": index,
        },
    )


def _normalize_tana_tool_call(tool_call: Mapping[str, Any]) -> dict[str, Any] | None:
    raw_function_call = tool_call.get("functionCall")
    function_call: Mapping[str, Any] = raw_function_call if isinstance(raw_function_call, Mapping) else {}
    raw_provider_metadata = tool_call.get("providerMetadata")
    provider_metadata: Mapping[str, Any] = raw_provider_metadata if isinstance(raw_provider_metadata, Mapping) else {}
    raw_provider_options = tool_call.get("providerOptions")
    provider_options: Mapping[str, Any] = raw_provider_options if isinstance(raw_provider_options, Mapping) else {}
    raw_google_metadata = provider_metadata.get("google")
    google_metadata: Mapping[str, Any] = raw_google_metadata if isinstance(raw_google_metadata, Mapping) else {}
    raw_google_options = provider_options.get("google")
    google_options: Mapping[str, Any] = raw_google_options if isinstance(raw_google_options, Mapping) else {}

    tool_call_id = _first_non_none(tool_call.get("toolCallId"), tool_call.get("id"), tool_call.get("tool_call_id"))
    tool_name = _first_non_none(tool_call.get("toolName"), function_call.get("name"), tool_call.get("name"))
    if not tool_call_id or not tool_name:
        return None
    return {
        "toolCallId": tool_call_id,
        "toolName": tool_name,
        "input": _first_non_none(tool_call.get("input"), function_call.get("arguments"), tool_call.get("args")),
        "providerExecuted": tool_call.get("providerExecuted"),
        "thoughtSignature": (
            _first_non_none(
                tool_call.get("thoughtSignature"),
                tool_call.get("thought_signature"),
                function_call.get("thoughtSignature"),
                google_metadata.get("thoughtSignature"),
                google_options.get("thoughtSignature"),
            )
        ),
        "thought": (
            _first_non_none(
                tool_call.get("thought"),
                function_call.get("thought"),
                google_metadata.get("thought"),
                google_options.get("thought"),
            )
        ),
    }


def _first_non_none(*values: Any) -> Any:
    for value in values:
        if value is not None:
            return value
    return None


def _is_empty_json_object(value: Any) -> bool:
    if value == {}:
        return True
    if not isinstance(value, str):
        return False
    stripped = value.strip()
    if stripped == "{}":
        return True
    try:
        decoded = json.loads(stripped)
    except json.JSONDecodeError:
        return False
    return decoded == {} or (isinstance(decoded, str) and decoded.strip() == "{}")


def _stream_chunk(
    *,
    text: str = "",
    tool_use: ChatCompletionToolCallChunk | None = None,
    is_finished: bool = False,
    finish_reason: str = "",
    usage: dict[str, int] | None = None,
    provider_specific_fields: dict[str, Any] | None = None,
) -> GenericStreamingChunk:
    chunk = GenericStreamingChunk(
        text=text,
        tool_use=tool_use,
        is_finished=is_finished,
        finish_reason=finish_reason,
        usage=cast(Any, usage),
        index=0,
    )
    if provider_specific_fields:
        chunk["provider_specific_fields"] = provider_specific_fields
    return chunk


def _normalize_stream_usage(data: Mapping[str, Any]) -> dict[str, int] | None:
    raw_usage = data.get("usage")
    if isinstance(raw_usage, Mapping):
        return _normalize_usage(raw_usage)
    return _normalize_usage(data)


def _list_of_mappings(value: Any) -> list[dict[str, Any]] | None:
    if not isinstance(value, list):
        return None
    mappings = [dict(item) for item in value if isinstance(item, Mapping)]
    return mappings or None


def _normalize_usage(usage: Mapping[str, Any]) -> dict[str, int] | None:
    normalized: dict[str, int] = {}
    aliases = {
        "prompt_tokens": ("prompt_tokens", "input_tokens", "inputTokens", "promptTokens"),
        "completion_tokens": ("completion_tokens", "output_tokens", "outputTokens", "completionTokens"),
        "total_tokens": ("total_tokens", "totalTokens"),
    }
    for dest, keys in aliases.items():
        for key in keys:
            if key in usage and usage[key] is not None:
                normalized[dest] = int(usage[key])
                break
    if "total_tokens" not in normalized and {"prompt_tokens", "completion_tokens"} <= normalized.keys():
        normalized["total_tokens"] = normalized["prompt_tokens"] + normalized["completion_tokens"]
    return normalized or None


def model_response(model: str, result: TanaChatResult) -> ModelResponse:
    usage = Usage(**cast(Any, result.usage)) if result.usage is not None else None
    tool_calls = _openai_tool_calls(result.tool_calls)
    provider_fields: dict[str, Any] = {}
    if result.tool_results:
        provider_fields["tana_toolResults"] = result.tool_results
    return ModelResponse(
        model=_display_model(model),
        choices=[
            {
                "index": 0,
                "finish_reason": "tool_calls" if tool_calls else "stop",
                "message": {
                    "role": "assistant",
                    "content": result.text or None,
                    **({"tool_calls": tool_calls} if tool_calls else {}),
                    **({"provider_specific_fields": provider_fields} if provider_fields else {}),
                },
            }
        ],
        usage=usage,
    )


def _openai_tool_calls(tool_calls: list[dict[str, Any]] | None) -> list[dict[str, Any]] | None:
    if not tool_calls:
        return None
    converted: list[dict[str, Any]] = []
    for index, tool_call in enumerate(tool_calls):
        chunk = _openai_tool_call_chunk(tool_call, index)
        if chunk is None:
            continue
        converted.append({"id": chunk["id"] or f"call_{index}", "type": chunk["type"], "function": chunk["function"]})
    return converted or None


def raise_for_status(response: httpx.Response, endpoint: str, model: str) -> None:
    """Raise a LiteLLM exception that preserves Tana's upstream HTTP status.

    A bare ``TanaProxyError`` carries no status, so LiteLLM's ``exception_type``
    maps it to a 500 ``APIConnectionError`` — hiding quota exhaustion (429) and
    auth failures (401/403) from the client and from LiteLLM's retry/backoff.
    """
    status = response.status_code
    if status < 400:
        return
    message = f"Tana {endpoint} failed with HTTP {status}: {body_snippet(response)}"
    if status == 429:
        raise litellm.RateLimitError(message=message, model=model, llm_provider=TANA_PROVIDER)
    if status in (401, 403):
        raise litellm.AuthenticationError(message=message, model=model, llm_provider=TANA_PROVIDER)
    raise TanaProxyError(message)
