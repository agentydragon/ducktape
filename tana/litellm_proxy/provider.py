from __future__ import annotations

import asyncio
import time
from collections import OrderedDict
from collections.abc import AsyncIterator, Callable, Iterator, Mapping, Sequence
from dataclasses import replace
from typing import Any, Protocol, cast

import httpx
import litellm
from litellm import CustomLLM
from litellm.types.utils import GenericStreamingChunk, ModelResponse
from litellm.utils import custom_llm_setup

from tana.litellm_proxy.config import TANA_PROVIDER, TanaProxyConfig, TanaProxyError
from tana.litellm_proxy.credentials import (
    read_refresh_token_from_config,
    refresh_id_token_once,
    refresh_id_token_once_sync,
)
from tana.litellm_proxy.request import (
    basic_chat_args,
    dynamic_tools,
    has_tools,
    normalize_messages,
    reject_unsupported,
    tana_options,
)
from tana.litellm_proxy.response import (
    TanaChatResult,
    filter_stream_chunks,
    is_empty_nonterminal_stream_chunk,
    is_terminal_stream_chunk,
    model_response,
    parse_tana_response,
    parse_tana_stream_lines,
    parse_tana_stream_lines_async,
    raise_for_status,
)


class _CredentialAwareChatClient(Protocol):
    async def chat_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str,
    ) -> TanaChatResult: ...

    def stream_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str,
    ) -> Iterator[GenericStreamingChunk]: ...

    def astream_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str,
    ) -> AsyncIterator[GenericStreamingChunk]: ...


class TanaProxyClient:
    def __init__(
        self,
        cfg: TanaProxyConfig | None = None,
        *,
        http_client: httpx.AsyncClient | None = None,
        sync_http_client: httpx.Client | None = None,
        refresh_token_reader: Callable[[TanaProxyConfig], str] = read_refresh_token_from_config,
        now: Callable[[], float] = time.time,
    ) -> None:
        self._cfg = cfg or TanaProxyConfig.from_env()
        self._http_client = http_client
        self._sync_http_client = sync_http_client
        self._refresh_token_reader = refresh_token_reader
        self._now = now
        self._id_token: str | None = None
        self._id_token_expires_at = 0.0
        self._id_token_refresh_token: str | None = None
        self._refresh_token: str | None = self._cfg.refresh_token

    async def chat_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str | None = None,
    ) -> TanaChatResult:
        if self._http_client is not None:
            return await self._chat_completion(self._http_client, model, messages, optional_params or {}, refresh_token)

        async with httpx.AsyncClient(timeout=self._cfg.request_timeout_seconds) as http:
            return await self._chat_completion(http, model, messages, optional_params or {}, refresh_token)

    async def _chat_completion(
        self,
        http: httpx.AsyncClient,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any],
        refresh_token: str | None,
    ) -> TanaChatResult:
        reject_unsupported(optional_params)
        id_token = await self._id_token_for_request(http, refresh_token)
        url, endpoint, body = self._build_request(model, messages, optional_params, streaming=False)
        response = await http.post(
            url,
            json=body,
            headers={
                "Authorization": f"Bearer {id_token}",
                "Accept": "application/json",
                "Content-Type": "application/json",
            },
        )
        raise_for_status(response, endpoint, model)
        return parse_tana_response(response)

    async def _id_token_for_request(self, http: httpx.AsyncClient, refresh_token: str | None = None) -> str:
        cache_key = refresh_token or self._refresh_token
        if (
            self._id_token is not None
            and self._id_token_refresh_token == cache_key
            and self._now() < self._id_token_expires_at - 60
        ):
            return self._id_token

        token_to_exchange = cache_key or self._refresh_token_reader(self._cfg)
        fresh = await refresh_id_token_once(http, self._cfg.firebase_api_key, token_to_exchange)
        self._id_token = fresh.id_token
        self._id_token_expires_at = self._now() + fresh.expires_in
        self._id_token_refresh_token = cache_key
        return fresh.id_token

    def stream_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str | None = None,
    ) -> Iterator[GenericStreamingChunk]:
        if self._sync_http_client is not None:
            yield from self._stream_completion(
                self._sync_http_client, model, messages, optional_params or {}, refresh_token
            )
            return

        with httpx.Client(timeout=self._cfg.request_timeout_seconds) as http:
            yield from self._stream_completion(http, model, messages, optional_params or {}, refresh_token)

    def _stream_completion(
        self,
        http: httpx.Client,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any],
        refresh_token: str | None,
    ) -> Iterator[GenericStreamingChunk]:
        reject_unsupported(optional_params)
        id_token = self._id_token_for_request_sync(http, refresh_token)
        url, endpoint, body = self._build_request(model, messages, optional_params, streaming=True)
        headers = {
            "Authorization": f"Bearer {id_token}",
            "Accept": "text/event-stream, application/json",
            "Content-Type": "application/json",
        }
        with http.stream("POST", url, json=body, headers=headers) as response:
            if response.status_code >= 400:
                response.read()
                raise_for_status(response, f"{endpoint} streaming", model)
            yield from parse_tana_stream_lines(response.iter_lines())

    async def astream_completion(
        self,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any] | None = None,
        *,
        refresh_token: str | None = None,
    ) -> AsyncIterator[GenericStreamingChunk]:
        if self._http_client is not None:
            async for chunk in self._astream_completion(
                self._http_client, model, messages, optional_params or {}, refresh_token
            ):
                yield chunk
            return

        async with httpx.AsyncClient(timeout=self._cfg.request_timeout_seconds) as http:
            async for chunk in self._astream_completion(http, model, messages, optional_params or {}, refresh_token):
                yield chunk

    async def _astream_completion(
        self,
        http: httpx.AsyncClient,
        model: str,
        messages: Sequence[Mapping[str, Any]],
        optional_params: Mapping[str, Any],
        refresh_token: str | None,
    ) -> AsyncIterator[GenericStreamingChunk]:
        reject_unsupported(optional_params)
        id_token = await self._id_token_for_request(http, refresh_token)
        url, endpoint, body = self._build_request(model, messages, optional_params, streaming=True)
        headers = {
            "Authorization": f"Bearer {id_token}",
            "Accept": "text/event-stream, application/json",
            "Content-Type": "application/json",
        }
        async with http.stream("POST", url, json=body, headers=headers) as response:
            if response.status_code >= 400:
                await response.aread()
                raise_for_status(response, f"{endpoint} streaming", model)
            async for chunk in parse_tana_stream_lines_async(response.aiter_lines()):
                yield chunk

    def _build_request(
        self, model: str, messages: Sequence[Mapping[str, Any]], optional_params: Mapping[str, Any], *, streaming: bool
    ) -> tuple[str, str, dict[str, Any]]:
        if has_tools(optional_params):
            endpoint = "llmProxyNext"
            body = {
                "isStreaming": streaming,
                "args": {
                    "userContext": self._cfg.tool_user_context,
                    "messages": normalize_messages(messages),
                    "options": tana_options(_strip_tana_prefix(model), optional_params, self._cfg),
                },
                "dynamicTools": dynamic_tools(optional_params),
            }
        else:
            endpoint = "llmProxy"
            body = {
                "isStreaming": streaming,
                "args": basic_chat_args(
                    self._cfg.user_context, _strip_tana_prefix(model), messages, optional_params, self._cfg
                ),
            }
        url = f"{self._cfg.functions_base_url.rstrip('/')}/{endpoint}"
        return url, endpoint, body

    def _id_token_for_request_sync(self, http: httpx.Client, refresh_token: str | None = None) -> str:
        cache_key = refresh_token or self._refresh_token
        if (
            self._id_token is not None
            and self._id_token_refresh_token == cache_key
            and self._now() < self._id_token_expires_at - 60
        ):
            return self._id_token

        token_to_exchange = cache_key or self._refresh_token_reader(self._cfg)
        fresh = refresh_id_token_once_sync(http, self._cfg.firebase_api_key, token_to_exchange)
        self._id_token = fresh.id_token
        self._id_token_expires_at = self._now() + fresh.expires_in
        self._id_token_refresh_token = cache_key
        return fresh.id_token


class TanaLiteLLM(CustomLLM):
    def __init__(self) -> None:
        super().__init__()
        self._base_config = TanaProxyConfig.from_env(include_refresh_token=False)
        self._clients_by_config: OrderedDict[TanaProxyConfig, _CredentialAwareChatClient] = OrderedDict()

    def _make_client(self, config: TanaProxyConfig) -> _CredentialAwareChatClient:
        """Build the Tana transport for one resolved model configuration."""
        return TanaProxyClient(config)

    def _client_for_request(
        self, optional_params: Mapping[str, Any], *, api_base: Any = None, timeout: Any = None
    ) -> tuple[_CredentialAwareChatClient, dict[str, Any]]:
        config, provider_options = _litellm_request_config(
            self._base_config, optional_params, api_base=api_base, timeout=timeout
        )
        client = self._clients_by_config.get(config)
        if client is None:
            client = self._make_client(config)
            self._clients_by_config[config] = client
            if len(self._clients_by_config) > 16:
                self._clients_by_config.popitem(last=False)
        else:
            self._clients_by_config.move_to_end(config)
        return client, provider_options

    def completion(self, *args: Any, **kwargs: Any) -> ModelResponse:
        try:
            asyncio.get_running_loop()
        except RuntimeError:
            return asyncio.run(self.acompletion(*args, **kwargs))
        raise TanaProxyError("Use litellm.acompletion() when calling TanaLiteLLM from an active event loop")

    async def acompletion(self, *args: Any, **kwargs: Any) -> ModelResponse:
        model = _required_kwarg("model", kwargs)
        messages = _required_kwarg("messages", kwargs)
        refresh_token = _refresh_token_from_api_key(kwargs.get("api_key"))
        client, optional_params = self._client_for_request(
            kwargs.get("optional_params") or {}, api_base=kwargs.get("api_base"), timeout=kwargs.get("timeout")
        )
        result = await client.chat_completion(model, messages, optional_params, refresh_token=refresh_token)
        return model_response(model, result)

    def streaming(self, *args: Any, **kwargs: Any) -> Iterator[GenericStreamingChunk]:
        model = _required_kwarg("model", kwargs)
        messages = _required_kwarg("messages", kwargs)
        refresh_token = _refresh_token_from_api_key(kwargs.get("api_key"))
        client, optional_params = self._client_for_request(
            kwargs.get("optional_params") or {}, api_base=kwargs.get("api_base"), timeout=kwargs.get("timeout")
        )
        yield from filter_stream_chunks(
            client.stream_completion(model, messages, optional_params, refresh_token=refresh_token)
        )

    # LiteLLM's base type annotates this as a coroutine, but the streaming
    # dispatcher consumes the returned object as an async iterator.
    async def astreaming(  # type: ignore[override]
        self,
        model: str,
        messages: list[Any],
        api_base: str,
        custom_prompt_dict: dict[Any, Any],
        model_response: ModelResponse,
        print_verbose: Callable[..., Any],
        encoding: Any,
        api_key: Any,
        logging_obj: Any,
        optional_params: dict[Any, Any],
        acompletion: Any = None,
        litellm_params: Any = None,
        logger_fn: Any = None,
        headers: Any = None,
        timeout: Any = None,  # noqa: ASYNC109 - LiteLLM's override signature includes timeout.
        client: Any = None,
    ) -> AsyncIterator[GenericStreamingChunk]:
        del custom_prompt_dict, model_response, print_verbose, encoding
        del logging_obj, acompletion, litellm_params, logger_fn, headers, client
        refresh_token = _refresh_token_from_api_key(api_key)
        tana_client, provider_options = self._client_for_request(optional_params, api_base=api_base, timeout=timeout)
        async for chunk in tana_client.astream_completion(
            model, cast(Sequence[Mapping[str, Any]], messages), provider_options, refresh_token=refresh_token
        ):
            if is_empty_nonterminal_stream_chunk(chunk):
                continue
            yield chunk
            if is_terminal_stream_chunk(chunk):
                break


def register_litellm_provider(handler: TanaLiteLLM) -> TanaLiteLLM:
    custom_handler = handler
    litellm.custom_provider_map = [
        item for item in litellm.custom_provider_map if item.get("provider") != TANA_PROVIDER
    ]
    litellm.custom_provider_map.append({"provider": TANA_PROVIDER, "custom_handler": custom_handler})
    custom_llm_setup()
    ensure_tana_custom_provider_dispatch()
    return custom_handler


def ensure_tana_custom_provider_dispatch() -> None:
    if TANA_PROVIDER not in litellm.provider_list:
        litellm.provider_list.append(TANA_PROVIDER)
    if TANA_PROVIDER not in litellm._custom_providers:
        litellm._custom_providers.append(TANA_PROVIDER)
    litellm.model_list_set.add(TANA_PROVIDER)


def _required_kwarg(name: str, kwargs: Mapping[str, Any]) -> Any:
    if name not in kwargs:
        raise TanaProxyError(f"LiteLLM did not pass required argument {name!r}")
    return kwargs[name]


def _refresh_token_from_api_key(api_key: Any) -> str:
    if not isinstance(api_key, str) or not api_key.strip():
        raise TanaProxyError("Tana Firebase refresh token is missing from LiteLLM api_key")
    refresh_token = api_key.strip()
    if refresh_token.startswith("os.environ/"):
        raise TanaProxyError("LiteLLM did not resolve Tana Firebase refresh token from the environment")
    return refresh_token


def _litellm_request_config(
    base_config: TanaProxyConfig, optional_params: Mapping[str, Any], *, api_base: Any, timeout: Any
) -> tuple[TanaProxyConfig, dict[str, Any]]:
    config_fields = {
        "firebase_api_key": ("firebase_api_key", str),
        "tana_user_context": ("user_context", str),
        "tana_tool_user_context": ("tool_user_context", str),
        "tana_ignore_large_context_warning": ("ignore_large_context_warning", bool),
        "tana_ignore_out_of_credits_warning": ("ignore_out_of_credits_warning", bool),
    }
    overrides: dict[str, Any] = {}
    provider_options = dict(optional_params)
    for option_name, (field_name, expected_type) in config_fields.items():
        if option_name not in provider_options:
            continue
        value = provider_options.pop(option_name)
        if not isinstance(value, expected_type):
            raise TanaProxyError(f"LiteLLM model parameter {option_name!r} must be {expected_type.__name__}")
        if isinstance(value, str) and not value.strip():
            raise TanaProxyError(f"LiteLLM model parameter {option_name!r} must not be empty")
        if isinstance(value, str) and value.startswith("os.environ/"):
            raise TanaProxyError(f"LiteLLM did not resolve model parameter {option_name!r} from the environment")
        overrides[field_name] = value

    if api_base == "":
        api_base = None
    if api_base is not None:
        if not isinstance(api_base, str) or not api_base.strip():
            raise TanaProxyError("LiteLLM api_base for Tana must be a non-empty string")
        overrides["functions_base_url"] = api_base

    if isinstance(timeout, (int, float)) and not isinstance(timeout, bool):
        if timeout <= 0:
            raise TanaProxyError("LiteLLM timeout for Tana must be greater than zero")
        overrides["request_timeout_seconds"] = float(timeout)

    return replace(base_config, **overrides), provider_options


def _strip_tana_prefix(model: str) -> str:
    if model.startswith("tana/"):
        return model.removeprefix("tana/")
    return model
