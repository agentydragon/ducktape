# GPT-6 Luna across the paid API and Codex subscription

December 8, 2026 · [Replay index](README.md) · [Two ChatGPT subscriptions](luna_cache_2026_11_28.md)

**Exact recall both ways** with stateless history and with opaque compaction alone.
Neither route reported a hit on its first read of the other route's hot prefix. Scope
limited to `gpt-6-luna`. No `previous_response_id` or server-stored response transfer.

## Routes and method

| Surface            | Request path                                                                 | Credential source                                                      |
| ------------------ | ---------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| Paid API           | `POST https://api.openai.com/v1/responses`                                   | Existing encrypted `cluster/cdk8s/external_creds/openai.sops.yaml` key |
| Codex subscription | LiteLLM `chatgpt-sub/oai-responses/gpt-6-luna` → CLIProxyAPI → Codex backend | Existing in-cluster gateway binding                                    |

Streaming, `store: false`, `reasoning.encrypted_content` requested. Replay the original
user item and every `response.output_item.done`, then ask for the synthetic code.
Both seeds returned encrypted reasoning and a message. Paid API effort low, subscription medium.

| Source → receiver       | Same-surface control | Cross-surface continuation | Direct API request ID                                 |
| ----------------------- | -------------------- | -------------------------- | ----------------------------------------------------- |
| Paid API → subscription | HTTP 200, exact code | HTTP 200, exact code       | Seed `req_e1d54a53d2c34fc5acdc7795fe284072`           |
| Subscription → paid API | HTTP 200, exact code | HTTP 200, exact code       | Receiving call `req_51016b747eda4632b802ccf85f382d33` |

The original user text still held the code. Acceptance of encrypted reasoning leaves its
semantic contribution unresolved.

For compaction, append `compaction_trigger` to the synthetic history. Replay **only** the
returned opaque item and a generic recall question. No original text or code.

| Compaction source → receiver | Source result                    | Same-surface recall  | Cross-surface recall | Direct API request ID                                 |
| ---------------------------- | -------------------------------- | -------------------- | -------------------- | ----------------------------------------------------- |
| Paid API → subscription      | HTTP 200, encrypted `compaction` | HTTP 200, exact code | HTTP 200, exact code | Compaction `req_bc98030d54f740d18ff42e24a5253d15`     |
| Subscription → paid API      | HTTP 200, encrypted `compaction` | HTTP 200, exact code | HTTP 200, exact code | Receiving call `req_c5138f91691540ee9956be20ed7531c8` |

- Trigger with `max_output_tokens: 192` → HTTP 400 on both routes (minimum 20,000 when
  supplied). Omitting the cap worked. Paid API required no private header.
- Subscription used `x-openai-internal-codex-responses-lite: true`,
  `x-codex-beta-features: remote_compaction_v2` and `reasoning.context: all_turns`.
  Omitting the last gave HTTP 400. Ordinary Responses requests for recall.
  [Reasoning](https://developers.openai.com/api/docs/guides/reasoning) · [Compaction](https://developers.openai.com/api/docs/guides/compaction)

## Prompt-cache comparison

New synthetic developer prefix per direction (~4–5k tokens). Fix model, effort, prefix,
`prompt_cache_key`, explicit `input_text` breakpoint and `prompt_cache_options.mode: explicit`.
Change only the trailing question. Require a positive writer control before crossing.
Read `cached_tokens` and `cache_write_tokens` from completed `usage.input_tokens_details`.

| Writer → reader         |           Writer cold write | Writer control before crossing |         Reader first | Reader second, 12 s later | Writer return |
| ----------------------- | --------------------------: | -----------------------------: | -------------------: | ------------------------: | ------------: |
| Paid API → subscription | 0/4816 cached; 4803 written |           **4803/4819 cached** |               0/4817 |                    0/4817 | **4803/4817** |
| Subscription → paid API |               0/4336 cached |           **4096/4339 cached** | 0/4337; 4323 written |      **4323/4337 cached** | **4096/4337** |

The paid API writer/control/return request IDs were `req_2ca7767a0d6c47728601c92005dfc313`, `req_f1f3db823efe43f7b341976dac878baa`, and `req_daac6d8c1de34aa5abb1257225ea1abb`. In the reverse arm, the first paid API reader request was `req_f6dfcad9390849699b54b16acfa6931e` and the second was `req_3ea215edc33747eca97d5acc64f8328b`. LiteLLM did not expose an upstream `x-request-id` for the subscription calls. All tabled calls returned HTTP 200.

The paid reader wrote 4,323 tokens itself before reading 4,323. Subscription writes
reported zero even before a hit. Require positive `cached_tokens` controls. Short implicit
paid API probes lacked one and were excluded.

This [cache comparison](https://developers.openai.com/api/docs/guides/prompt-caching)
cannot distinguish account effects from hidden prefix or routing differences. Subscription
auth file unpinned. No general isolation conclusion. Driver and raw JSONL stayed in scratch.
