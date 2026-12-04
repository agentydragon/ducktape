"""Translate LiteLLM chat requests into Tana core-message arguments."""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from typing import Any

from tana.litellm_proxy.config import TanaProxyConfig, TanaProxyError


def reject_unsupported(optional_params: Mapping[str, Any]) -> None:
    for key in ("function_call",):
        if optional_params.get(key):
            raise NotImplementedError(f"Tana LiteLLM provider does not support {key!r} yet")


def has_tools(optional_params: Mapping[str, Any]) -> bool:
    if optional_params.get("tool_choice") == "none":
        return False
    tools = optional_params.get("tools")
    functions = optional_params.get("functions")
    return bool(tools or functions)


def basic_chat_args(
    user_context: str,
    model: str,
    messages: Sequence[Mapping[str, Any]],
    optional_params: Mapping[str, Any],
    cfg: TanaProxyConfig,
) -> dict[str, Any]:
    return {
        "userContext": user_context,
        "messages": normalize_messages(messages),
        "options": tana_options(model, optional_params, cfg),
    }


def dynamic_tools(optional_params: Mapping[str, Any]) -> list[dict[str, Any]]:
    dynamic_tools: list[dict[str, Any]] = []
    for tool in optional_params.get("tools") or []:
        if not isinstance(tool, Mapping):
            raise TanaProxyError(f"expected tool mapping, got {type(tool).__name__}")
        if tool.get("type") != "function":
            raise NotImplementedError("Tana LiteLLM provider only supports OpenAI function tools")
        function = tool.get("function")
        if not isinstance(function, Mapping):
            raise TanaProxyError(f"tool is missing function definition: {tool!r}")
        dynamic_tools.append(_dynamic_tool_from_function(function))
    for function in optional_params.get("functions") or []:
        if not isinstance(function, Mapping):
            raise TanaProxyError(f"expected function mapping, got {type(function).__name__}")
        dynamic_tools.append(_dynamic_tool_from_function(function))
    if not dynamic_tools:
        raise TanaProxyError("tool request did not include any function tools")
    return dynamic_tools


def _dynamic_tool_from_function(function: Mapping[str, Any]) -> dict[str, Any]:
    name = function.get("name")
    if not isinstance(name, str) or not name:
        raise TanaProxyError(f"function tool is missing a non-empty name: {function!r}")
    parameters = function.get("parameters")
    if parameters is None:
        parameters = {"type": "object", "properties": {}}
    if not isinstance(parameters, Mapping):
        raise TanaProxyError(f"function tool {name!r} parameters must be a JSON object")
    description = function.get("description")
    return {
        "name": name,
        "description": str(description) if description else f"Execute {name}",
        "kind": "mcpTool",
        "runtime": "client",
        "schema": parameters,
    }


def normalize_messages(messages: Sequence[Mapping[str, Any]]) -> list[dict[str, Any]]:
    normalized: list[dict[str, Any]] = []
    tool_names_by_id: dict[str, str] = {}
    for message in messages:
        if not isinstance(message, Mapping):
            raise TanaProxyError(f"expected LiteLLM message mappings, got {type(message).__name__}")
        role = message.get("role")
        if role is None:
            raise TanaProxyError(f"message is missing required role: {message!r}")
        content = _normalize_content(message.get("content", ""))
        system_provider_options: dict[str, Any] | None = None
        if role == "system":
            content, system_provider_options = _normalize_system_content(content)
        if role == "user" and _content_has_tool_result(content):
            role = "tool"
            content = _tool_result_parts(content)
        tool_calls = message.get("tool_calls")
        if tool_calls is None:
            tool_calls = message.get("toolCalls")
        if tool_calls is not None:
            content = _append_content_parts(content, _normalize_tool_call_parts(tool_calls))
        if role == "tool":
            content = _normalize_tool_result_content(message, content, tool_names_by_id)
        normalized_message = {"role": role, "content": content}
        if system_provider_options is not None:
            _merge_provider_options(normalized_message, system_provider_options)
        _merge_first_set_provider_options(message, normalized_message, ("providerOptions", "provider_options"))
        _copy_first_set(message, normalized_message, ("cache_control", "cacheControl"), "cache_control")
        _move_anthropic_cache_control(normalized_message)
        normalized.append(normalized_message)
        _remember_tool_call_names(content, tool_names_by_id)
    return normalized


def _normalize_system_content(content: Any) -> tuple[str, dict[str, Any] | None]:
    if isinstance(content, str):
        return content, None
    if not isinstance(content, Sequence) or isinstance(content, (bytes, bytearray)):
        return str(content or ""), None

    text_blocks: list[str] = []
    provider_options: dict[str, Any] = {}
    for part in content:
        if isinstance(part, str):
            text_blocks.append(part)
            continue
        if not isinstance(part, Mapping):
            continue
        part_provider_options = part.get("providerOptions")
        if isinstance(part_provider_options, Mapping):
            _merge_provider_options_value(provider_options, part_provider_options)
        part_text = part.get("text")
        if isinstance(part_text, str):
            text_blocks.append(part_text)
    return "\n".join(text_blocks), provider_options or None


def _normalize_content(content: Any) -> Any:
    if isinstance(content, Sequence) and not isinstance(content, (bytes, bytearray, str)):
        return [_normalize_content_part(part) for part in content]
    return content


def _normalize_content_part(part: Any) -> Any:
    if not isinstance(part, Mapping):
        return part
    normalized = dict(part)
    if normalized.get("type") == "input_text":
        normalized["type"] = "text"
    if normalized.get("type") == "tool_use":
        normalized["type"] = "tool-call"
        _move_alias(normalized, "id", "toolCallId")
        _move_alias(normalized, "name", "toolName")
    if normalized.get("type") == "tool_result":
        normalized["type"] = "tool-result"
        _move_alias(normalized, "tool_use_id", "toolCallId")
    _move_alias(normalized, "provider_options", "providerOptions")
    _move_alias(normalized, "tool_call_id", "toolCallId")
    _move_alias(normalized, "tool_name", "toolName")
    _move_anthropic_cache_control(normalized)
    if normalized.get("type") == "tool-call":
        arguments = normalized.pop("arguments", None)
        if arguments is not None and normalized.get("input") is None:
            normalized["input"] = _parse_tool_arguments(arguments)
    if normalized.get("type") == "tool-result":
        result_content = normalized.pop("content", None)
        if result_content is not None and normalized.get("output") is None:
            normalized["output"] = _normalize_tool_result_output(result_content, bool(normalized.get("is_error")))
        normalized.pop("is_error", None)
    return normalized


def _normalize_tool_call_parts(tool_calls: Any) -> list[dict[str, Any]]:
    if not isinstance(tool_calls, Sequence) or isinstance(tool_calls, (bytes, bytearray, str)):
        raise TanaProxyError(f"expected tool_calls sequence, got {type(tool_calls).__name__}")
    parts: list[dict[str, Any]] = []
    for tool_call in tool_calls:
        if not isinstance(tool_call, Mapping):
            raise TanaProxyError(f"expected tool_call mapping, got {type(tool_call).__name__}")
        normalized = dict(tool_call)
        _move_alias(normalized, "tool_call_id", "toolCallId")
        _move_alias(normalized, "tool_name", "toolName")
        function = normalized.get("function")
        if isinstance(function, Mapping):
            name = function.get("name")
            arguments = function.get("arguments")
            if name is not None and normalized.get("toolName") is None:
                normalized["toolName"] = name
            if arguments is not None and normalized.get("input") is None:
                normalized["input"] = _parse_tool_arguments(arguments)
            normalized.pop("function", None)
        if normalized.get("id") is not None and normalized.get("toolCallId") is None:
            normalized["toolCallId"] = normalized["id"]
        if normalized.get("name") is not None and normalized.get("toolName") is None:
            normalized["toolName"] = normalized["name"]
        tool_call_id = normalized.get("toolCallId")
        tool_name = normalized.get("toolName")
        if not isinstance(tool_call_id, str) or not tool_call_id:
            raise TanaProxyError(f"assistant tool call is missing toolCallId/id: {tool_call!r}")
        if not isinstance(tool_name, str) or not tool_name:
            raise TanaProxyError(f"assistant tool call is missing toolName/function.name: {tool_call!r}")
        part = {
            "type": "tool-call",
            "toolCallId": tool_call_id,
            "toolName": tool_name,
            "input": normalized.get("input", normalized.get("args", {})),
        }
        copy_if_set(normalized, part, "providerOptions", "providerOptions")
        copy_if_set(normalized, part, "providerExecuted", "providerExecuted")
        copy_if_set(normalized, part, "thoughtSignature", "thoughtSignature")
        copy_if_set(normalized, part, "thought", "thought")
        parts.append(part)
    return parts


def _append_content_parts(content: Any, parts: Sequence[dict[str, Any]]) -> Any:
    if not parts:
        return content
    if content in (None, ""):
        return list(parts)
    if isinstance(content, Sequence) and not isinstance(content, (bytes, bytearray, str)):
        return [*content, *parts]
    if isinstance(content, str):
        return [{"type": "text", "text": content}, *parts]
    return [content, *parts]


def _content_has_tool_result(content: Any) -> bool:
    return (
        isinstance(content, Sequence)
        and not isinstance(content, (bytes, bytearray, str))
        and any(isinstance(part, Mapping) and part.get("type") == "tool-result" for part in content)
    )


def _tool_result_parts(content: Any) -> list[Any]:
    if not isinstance(content, Sequence) or isinstance(content, (bytes, bytearray, str)):
        return [content]
    return [part for part in content if isinstance(part, Mapping) and part.get("type") == "tool-result"]


def _normalize_tool_result_content(
    message: Mapping[str, Any], content: Any, tool_names_by_id: Mapping[str, str]
) -> Any:
    tool_call_id = message.get("toolCallId") or message.get("tool_call_id")
    tool_name = message.get("toolName") or message.get("name")
    if isinstance(content, Sequence) and not isinstance(content, (bytes, bytearray, str)):
        normalized_parts = []
        has_tool_result = False
        for part in content:
            normalized_part = _normalize_content_part(part)
            if isinstance(normalized_part, Mapping) and normalized_part.get("type") == "tool-result":
                has_tool_result = True
                normalized_part = dict(normalized_part)
                if tool_call_id is not None and normalized_part.get("toolCallId") is None:
                    normalized_part["toolCallId"] = tool_call_id
                part_tool_call_id = normalized_part.get("toolCallId")
                part_tool_name = tool_name
                if not isinstance(part_tool_name, str) and isinstance(part_tool_call_id, str):
                    part_tool_name = tool_names_by_id.get(part_tool_call_id)
                if isinstance(part_tool_name, str) and normalized_part.get("toolName") is None:
                    normalized_part["toolName"] = part_tool_name
            normalized_parts.append(normalized_part)
        if has_tool_result:
            return normalized_parts
    if not isinstance(tool_call_id, str) or not tool_call_id:
        raise TanaProxyError(f"tool message is missing tool_call_id/toolCallId: {message!r}")
    result_part: dict[str, Any] = {
        "type": "tool-result",
        "toolCallId": tool_call_id,
        "output": _normalize_tool_result_output(content),
    }
    if not isinstance(tool_name, str):
        tool_name = tool_names_by_id.get(tool_call_id)
    if isinstance(tool_name, str) and tool_name:
        result_part["toolName"] = tool_name
    return [result_part]


def _normalize_tool_result_output(output: Any, is_error: bool = False) -> Any:
    if isinstance(output, Mapping) and isinstance(output.get("type"), str):
        return output
    if isinstance(output, str):
        return {"type": "error-text" if is_error else "text", "value": output}
    if isinstance(output, Sequence) and not isinstance(output, (bytes, bytearray, str)):
        return {"type": "content", "value": [_normalize_content_part(part) for part in output]}
    return {"type": "error-json" if is_error else "json", "value": output}


def _remember_tool_call_names(content: Any, tool_names_by_id: dict[str, str]) -> None:
    if not isinstance(content, Sequence) or isinstance(content, (bytes, bytearray, str)):
        return
    for part in content:
        if not isinstance(part, Mapping) or part.get("type") != "tool-call":
            continue
        tool_call_id = part.get("toolCallId")
        tool_name = part.get("toolName")
        if isinstance(tool_call_id, str) and isinstance(tool_name, str):
            tool_names_by_id[tool_call_id] = tool_name


def _parse_tool_arguments(arguments: Any) -> Any:
    if not isinstance(arguments, str):
        return arguments
    try:
        return json.loads(arguments)
    except json.JSONDecodeError:
        return arguments


def tana_options(model: str, optional_params: Mapping[str, Any], cfg: TanaProxyConfig) -> dict[str, Any]:
    options: dict[str, Any] = {
        "model": model,
        "ignoreLargeContextWarning": cfg.ignore_large_context_warning,
        "ignoreOutOfCreditsWarning": cfg.ignore_out_of_credits_warning,
    }
    copy_if_set(optional_params, options, "temperature", "temperature")
    copy_if_set(optional_params, options, "top_p", "topP")
    copy_if_set(optional_params, options, "frequency_penalty", "frequencyPenalty")
    copy_if_set(optional_params, options, "presence_penalty", "presencePenalty")
    max_tokens = optional_params.get("max_tokens", optional_params.get("max_completion_tokens"))
    if max_tokens is not None:
        options["maxOutputTokens"] = max_tokens
    stop = optional_params.get("stop")
    if stop is not None:
        options["stopStrings"] = [stop] if isinstance(stop, str) else list(stop)
    provider_options = optional_params.get("provider_options") or optional_params.get("providerOptions")
    if provider_options is not None:
        options["providerOptions"] = provider_options
    return options


def copy_if_set(source: Mapping[str, Any], dest: dict[str, Any], source_key: str, dest_key: str) -> None:
    value = source.get(source_key)
    if value is not None:
        dest[dest_key] = value


def _copy_first_set(source: Mapping[str, Any], dest: dict[str, Any], source_keys: Sequence[str], dest_key: str) -> None:
    for source_key in source_keys:
        value = source.get(source_key)
        if value is not None:
            dest[dest_key] = value
            return


def _merge_first_set_provider_options(
    source: Mapping[str, Any], dest: dict[str, Any], source_keys: Sequence[str]
) -> None:
    for source_key in source_keys:
        value = source.get(source_key)
        if value is not None:
            _merge_provider_options(dest, value)
            return


def _merge_provider_options(mapping: dict[str, Any], provider_options: Any) -> None:
    if not isinstance(provider_options, Mapping):
        mapping["providerOptions"] = provider_options
        return

    merged = dict(mapping["providerOptions"]) if isinstance(mapping.get("providerOptions"), dict) else {}
    _merge_provider_options_value(merged, provider_options)
    mapping["providerOptions"] = merged


def _merge_provider_options_value(dest: dict[str, Any], provider_options: Mapping[str, Any]) -> None:
    for provider, options in provider_options.items():
        current = dest.get(provider)
        if isinstance(current, Mapping) and isinstance(options, Mapping):
            dest[provider] = {**current, **options}
        else:
            dest[provider] = options


def _move_alias(mapping: dict[str, Any], source_key: str, dest_key: str) -> None:
    value = mapping.pop(source_key, None)
    if value is not None and mapping.get(dest_key) is None:
        mapping[dest_key] = value


def _move_anthropic_cache_control(mapping: dict[str, Any]) -> None:
    cache_control = mapping.pop("cache_control", None)
    if cache_control is None:
        cache_control = mapping.pop("cacheControl", None)
    if cache_control is None:
        return

    provider_options = mapping.get("providerOptions")
    if not isinstance(provider_options, dict):
        provider_options = {}
    anthropic_options = provider_options.get("anthropic")
    if not isinstance(anthropic_options, dict):
        anthropic_options = {}
    anthropic_options["cacheControl"] = cache_control
    provider_options["anthropic"] = anthropic_options
    mapping["providerOptions"] = provider_options
