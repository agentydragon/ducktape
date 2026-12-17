# LLM gateway replacement requirements

Use these criteria to repeat the [October 2026 candidate comparison](llm_gateway_candidates.md).
The scores use [LiteLLM 1.103.0 at the time of the comparison][pin]. The
[original inventory][october] records the endpoints, key names, consumers and evidence used
then. The [later inventory][december] includes changes through December 6, including the
Codex Pod retirement and BuildBuddy sync migration. Both inventories describe past states.

Before proposing a cutover, refresh the [consumer inventory](#consumer-inventory) against
the target revision and deployment. Preserve the behavior below even if the gateway uses a
different control plane or trace backend.

## Requirements

The IDs correspond to the [score columns](llm_gateway_candidates.md#api-and-upstream-compatibility).
Each **Must** is required for the replacement. **Should** covers desired future use.
The comparison omits the optional features below.

| Must                    | What to verify                                                                                                                                                                                                                                        |
| ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| M1 Endpoints            | Internal workloads can use the in-cluster service and external clients can use the public HTTPS endpoint. Account for both in a migration.                                                                                                            |
| M2 Models               | Keep ChatGPT/Codex through CLIProxyAPI, direct Anthropic and Gemini, Ollama chat and embeddings, and Rugged's OpenAI-compatible route. Check the caller's model picker, allowlist and actual request.                                                 |
| M3 Upstream auth        | Keep subscription OAuth and refresh with CLIProxyAPI, provider keys for direct APIs, bearer auth where required and in-cluster Ollama access. Keep upstream credentials separate from scoped client keys.                                             |
| M4 ChatGPT subscription | Exercise both Codex Responses and Claude Code Messages, including CLIProxyAPI tool-call translation. Test the `chatgpt-sub/oai-responses/*` and `chatgpt-sub/ant-messages/*` lanes separately.                                                        |
| M5 Evaluation           | Preserve run attribution for Loom Gym and planned [skills evaluation traffic](https://github.com/agentydragon/ducktape/issues/4999), including callers that use provider keys directly.                                                               |
| M6 Client APIs          | Serve POST requests to `/v1/responses`, `/v1/chat/completions`, `/v1/messages` and `/v1/embeddings`, plus GET `/v1/models`. Check inbound requests independently of the route's upstream wire format.                                                 |
| M7 Streaming            | Carry long streaming requests through ingress and rolling updates. The comparison used a 2,400 s public route timeout, 90 s termination grace and zero unavailable replicas.                                                                          |
| M8 Tool use             | Preserve function calls, tool results and supported reasoning options. Check what happens to unsupported parameters and per-route defaults.                                                                                                           |
| M9 Names                | Keep [stable aliases](https://github.com/agentydragon/ducktape/issues/4823) or migrate callers, key allowlists and stored names together. OpenClaw's durable index records `gemini-embedding-2`. Check hidden aliases as well as discoverable models. |
| M10 Client keys         | Issue, import and rotate scoped keys declaratively. Preserve consumer attribution, model restrictions and delivery to stable Secrets across namespaces. Authorize every fallback target.                                                              |
| M11 BuildBuddy          | Deliver the live-test key to BuildBuddy as `OPENAI_API_KEY`. Reseal on either client key rotation or BuildBuddy public-key ID change. Check a real invocation separately from in-cluster Secret delivery.                                             |
| M12 Traces              | Retain [structured traces](#trace-fields-and-paths) in one in-cluster store through a node outage. Keep prompt and output bodies out of gateway logs and Loki.                                                                                        |
| M13 Monitoring          | Keep authenticated Prometheus scrapes working through the ServiceMonitor.                                                                                                                                                                             |
| M14 Health              | Keep startup, readiness, liveness and Gatus checks responsive during model requests. Preserve the lightweight check. Inference probes can evict the resident Ollama model.                                                                            |
| M15 Availability        | Keep routes and keys usable during a home-site outage. Check both gateway replicas, failover of key storage, backups and recovery.                                                                                                                    |

- **S1** Support an opt-in [traced Claude subscription route](https://github.com/agentydragon/ducktape/issues/4997)
  for workstation and agent-box clients. Direct official Claude Code Web and CLI use can continue.
- **S2** Allow friendly or purpose-specific model slugs to select an upstream independently
  of compatibility aliases. Clients select the route in the model field.

## Trace fields and paths

Follow a streamed request from the client to stored observations. Check the fields below
in the destination, inspect both replicas' logs for duplicate content and separately verify
retention during a node outage. [The original probe](llm_gateway_candidates.md#keys-traces-and-operations)
covered only part of this contract.

- Keep input and output, selected model, provider-reported input and output token counts,
  and at least key-level attribution. [Usage attribution](https://github.com/agentydragon/ducktape/issues/4992)
  should distinguish estimated cost from settlement on flat-rate subscription, free and local routes.
- Preserve caller metadata when supplied. An allowlist is acceptable. Check Loom's
  `trace_user_id`, `session_id`, tags and evaluation fields, Props' run and parent IDs,
  agent type, API shape and logical/upstream model, and Agentplane's workload, Identity
  and Session attribution. Check [Props correlation](../../../cdk8s/litellm/docs/langfuse_tracing.md#open-props-correlation-keys)
  explicitly. A client sending a field does not establish that the exporter stored it.
- See [tracing and storage costs](../../../cdk8s/litellm/docs/langfuse_tracing.md) for the
  console exporter hazard, content duplication, [Responses root observations](https://github.com/agentydragon/ducktape/issues/5761)
  and the older z.ai Responses-to-chat gap. Test each bridge separately.
- Langfuse is optional. If retained, check [v4 ingestion and recovery](../../lessons_learned/2026_10_22_langfuse_v4_migration.md#recovery-material),
  [configured write mode](../../../cdk8s/langfuse.py) and [ClickHouse replica and Keeper placement](../../../k8s/clickhouse/cluster/README.md).
  Distinguish continued service during an outage from rebuilding a permanently lost disk.

## Consumer inventory

Start with the [proxy pin](../../../../tana/litellm_proxy/requirements.in),
[deployment and probes](../../../cdk8s/litellm/proxy.py), [router](../../../cdk8s/litellm/config.py),
[model and client policies](../../../../model_catalog/README.md) and [subscription bridge](../../../k8s/cli-proxy-api/README.md).
Compare to the [historical caller list][callers] and check both repositories for new clients.

- Check Agentplane ingress, restricted egress, staging and tests, Props backend and proxy,
  Public Coder's OpenClaw and Haku shells, workspace Codex, the Claude sandbox web profile,
  workstation and agent-box wrappers, BuildBuddy live tests, Gatus and Prometheus.
  Distinguish configured opt-ins from the operator's normal direct logins.
- Include [Loom Gym](../../../../x/loom/gym/agent_eval.py), its Kubernetes job and skills
  evaluation tools. Separate probes, benchmarks, statusline display, recovery jobs,
  [Haku Runtime C](../../../../haku/plans/runtime_options.md#runtime-c--provider-agnostic-self-hosted-loop)
  and parked manifests from deployed inference clients. Check direct Ollama access separately.
- Trace [key ownership](../../../cdk8s/litellm/crossplane_keys.py) through ESO and
  [BuildBuddy delivery](../../../cdk8s/litellm/buildbuddy_crossplane.py). Review
  [client key rotation](../../../cdk8s/litellm/README.md#rotating-client-supplied-keys)
  before changing write-only key inputs. A Secret edit alone can leave the old key active.
  The [Crossplane handoff](../../../debug/2026_10_22_litellm_crossplane.md) records the
  Team deletion cascade, provider patch and ordering constraints.
- Include the [provider-prefix liveness regression](../../lessons_learned/2026_10_22_litellm_chatgpt_alias_liveness.md)
  in a cutover review. A stale `chatgpt/` alias triggered synchronous interactive auth
  before routing and stalled health checks. The mitigation used `chatgpt-sub/`.

## Optional features and scope

No owner decision blocks evaluation. Revisit the [open questions](llm_gateway_candidates.md#open-questions-carried-from-the-fixed-plan)
when choosing a candidate.

- Retain Groq, Mistral, [z.ai/GLM](../../../../openai_utils/zai/README.md), Antigravity, Tana and
  transcription when cost-effective. Verify Antigravity tool behavior before reactivation.
  Tana can stay behind a separate LiteLLM instance.
- A [workstation Codex profile](https://github.com/agentydragon/ducktape/issues/4996) with
  request visibility and native [CLI model catalogs](llm_gateway_candidates.md#client-model-catalog-compatibility)
  would help. Verify authorized models, limits, reasoning and function-calling metadata per client.
- Retries, ordered fallbacks and per-key limits are optional. If limits are used, block
  requests at a meaningful token threshold over a chosen time window. Dollar placeholders
  misrepresent subscription and local usage.
- The baseline excludes the admin UI, organization and Team model, team budgets, RPM/TPM
  rules, semantic cache, guardrail chain, exact database schema, spend history portability,
  Gmail classification, completion-only models, image or speech generation and reranking.

[pin]: https://github.com/agentydragon/ducktape/blob/dde6abdbaa5d51a9688a378d6c7827193287b69f/tana/litellm_proxy/requirements.in#L6
[october]: https://github.com/agentydragon/ducktape/blob/dde6abdbaa5d51a9688a378d6c7827193287b69f/cluster/docs/plans/x/llm_gateway_replacement.md
[december]: https://github.com/agentydragon/ducktape/blob/ba28b5e865946b25365ce8f4e3d92fc332b91565/cluster/docs/plans/x/llm_gateway_replacement.md
[callers]: https://github.com/agentydragon/ducktape/blob/ba28b5e865946b25365ce8f4e3d92fc332b91565/cluster/docs/plans/x/llm_gateway_replacement.md#consumer-inventory
