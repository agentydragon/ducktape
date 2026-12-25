"""Build the LiteLLM configuration payloads from the shared model rosters."""

from __future__ import annotations

from cluster.cdk8s.litellm.upstreams import UPSTREAM_BINDINGS
from model_catalog.catalog import (
    BASALT_CHAT,
    HIDDEN_ALIASES,
    SERVED_ROUTES,
    TABBYAPI_CHAT,
    ApiShape,
    EmbeddingLimits,
    Provider,
    Route,
    RouteAlias,
    shape_mode,
)


def model_entry(entry: Route | RouteAlias) -> dict:
    """Project a served route into LiteLLM's schema without choosing its identity."""
    route = entry.target if isinstance(entry, RouteAlias) else entry
    upstream = route.upstream
    binding = UPSTREAM_BINDINGS[upstream]
    params: dict = {"model": route.upstream_id}
    if binding.api_base is not None:
        params["api_base"] = binding.api_base
    if binding.api_key is not None:
        params["api_key"] = binding.api_key
    if route.timeout is not None:
        params["timeout"] = route.timeout
    if route.stream_timeout is not None:
        params["stream_timeout"] = route.stream_timeout
    if route.default_reasoning_effort is not None and upstream not in (TABBYAPI_CHAT, BASALT_CHAT):
        # Local OpenAI-compatible model IDs are not in LiteLLM's OpenAI model
        # capability catalog, so drop_params=True would strip a top-level
        # reasoning_effort. extra_body preserves the default at the HTTP boundary.
        # Tabby's and Basalt's Qwen4 backends default to high. An extra_body default
        # there would overwrite the caller's explicit reasoning effort.
        extra_body = params.setdefault("extra_body", {})
        extra_body["reasoning_effort"] = route.default_reasoning_effort
    if upstream.shape == ApiShape.OLM_EMBED:
        # Fail instead of silently embedding a truncated prefix, including Ollama's
        # retry at num_batch after a runner rejects a longer input.
        params["truncate"] = False
    if upstream in (TABBYAPI_CHAT, BASALT_CHAT):
        # Route these local model IDs through Chat Completions and keep reasoning_effort.
        # For the Tabby reasoning_content case, see README.md#tabbyapi-reasoning-replay.
        params.update(
            allowed_openai_params=["reasoning_effort"],
            # Both providers implement Chat Completions; let LiteLLM translate Responses.
            use_chat_completions_api=True,
        )
    elif route.num_ctx is not None:
        params["extra_body"] = {"options": {"num_ctx": route.num_ctx}}
    if upstream == BASALT_CHAT:
        # A cold 1M Muse prefill outlasts the public gateway's 300 s idle timeout.
        # Send an SSE comment even while LiteLLM is waiting for upstream headers.
        params["keepalive_seconds"] = 30
    if upstream.provider == Provider.TANA:
        params.update(
            timeout=60,
            custom_llm_provider=Provider.TANA,
            firebase_api_key="AIzaSyA9LtJM6Ga9VAwCfj9w_mNORdOaq2yLshQ",
            tana_user_context="Generic AI Query",
            tana_tool_user_context="Ask Tana",
            tana_ignore_large_context_warning=True,
            tana_ignore_out_of_credits_warning=False,
        )
    info: dict = {"mode": shape_mode(upstream.shape)}
    supports_function_calling = route.supports_function_calling
    if supports_function_calling is None:
        supports_function_calling = upstream.supports_function_calling
    if supports_function_calling:
        info["supports_function_calling"] = True
    if route.publish_limits:
        if (limits := route.model.limits) is None:
            raise ValueError(f"cannot publish unknown limits for {route.id}")
        info["max_input_tokens"] = limits.max_input_tokens
        if isinstance(limits, EmbeddingLimits):
            if info["mode"] != "embedding":
                raise ValueError(f"embedding limits require an embedding route: {route.id}")
            # Pinned Gemini embedding entries use max_tokens as the input alias,
            # not a generation ceiling; see model_catalog/litellm_metadata.md.
            info["max_tokens"] = limits.max_input_tokens
        else:
            if info["mode"] not in ("chat", "responses"):
                raise ValueError(f"generative limits require a chat or responses route: {route.id}")
            # LiteLLM get_max_tokens() uses max_tokens as the legacy fallback
            # for max_output_tokens. Both come from one declaration.
            info.update(max_output_tokens=limits.max_output_tokens, max_tokens=limits.max_output_tokens)
    return {"model_name": entry.id, "litellm_params": params, "model_info": info}


def main_proxy_config() -> dict:
    """Return the complete main-proxy config from the shared Python roster."""
    return {
        "model_list": [model_entry(route) for route in SERVED_ROUTES],
        "litellm_settings": {
            "drop_params": True,
            # Generic `otel`, not `langfuse_otel`: that preset keeps a console exporter and
            # writes prompts to pod logs (cluster/cdk8s/litellm/docs/langfuse_tracing.md).
            "callbacks": ["otel", "prometheus"],
            "custom_provider_map": [
                {"provider": "tana", "custom_handler": "tana.litellm_proxy.custom_handler.tana_handler"}
            ],
        },
        "callback_settings": {
            "otel": {
                "mapper_names": ["langfuse"],
                "baggage_metadata_keys": [
                    "user_api_key_org_id",
                    "user_api_key_user_id",
                    "user_api_key_alias",
                    "user_api_key_end_user_id",
                    "requester_ip_address",
                    "spend_logs_metadata.agentplane.namespace",
                    "spend_logs_metadata.agentplane.service_account",
                    "spend_logs_metadata.agentplane.pod_name",
                    "spend_logs_metadata.agentplane.pod_uid",
                    "spend_logs_metadata.agentplane.identity",
                    "spend_logs_metadata.agentplane.identity_uid",
                    "spend_logs_metadata.agentplane.session_id",
                    "spend_logs_metadata.agentplane.step_id",
                    "spend_logs_metadata.agentplane.attempt_id",
                    "spend_logs_metadata.agentplane.attempt_no",
                ],
            }
        },
        "router_settings": {
            # Codex 0.153+ bundles metadata for this exact slug (272k base / 872k
            # configurable maximum). Keep the alias hidden so Codex can select the
            # recognized slug while requests still use the Responses-only route above.
            "model_group_alias": {alias.id: {"model": alias.target.id, "hidden": True} for alias in HIDDEN_ALIASES}
        },
        "general_settings": {
            # Forward the client's `anthropic-beta` and `x-*` headers upstream -- never
            # User-Agent, which LiteLLM has no setting for, so CLIProxyAPI cannot confirm a
            # native Claude Code caller and rebuilds the beta set from the request body
            # instead. A few betas are request-only and reach it no other way, above all
            # context-1m-2025-08-07, which nothing in the body implies. Applies to every
            # client and every upstream, not only the Claude lanes.
            "forward_client_headers_to_llm_api": True,
            "store_model_in_db": False,
            # Keep key/team spend counters while avoiding per-request database logs.
            "disable_spend_logs": True,
        },
    }
