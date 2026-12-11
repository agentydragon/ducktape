# GPT-6 Luna across the paid API and Codex subscription

On 2026-12-08, stateless Responses history and opaque compaction items transferred in both directions between our paid OpenAI API key and the Codex subscription route. Each receiving call returned HTTP 200 and recovered a fresh synthetic code exactly. In the controlled prompt-cache runs, a hot prefix on one route did not produce a cache hit on the other. The receiving route subsequently cached its own copy.

These are results for `gpt-6-luna` on the tested routes. They do not establish portability for other models, server-stored response IDs, or a universal cache boundary. [The earlier subscription-account test](codex_subscription_prompt_cache_across_accounts.md) found cache sharing between two _ChatGPT subscription accounts_; that is a different boundary.

## Routes and method

| Surface            | Request path                                                                 | Credential source                                                    |
| ------------------ | ---------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| Paid API           | `POST https://api.openai.com/v1/responses`                                   | Existing encrypted `cluster/k8s/external-creds/openai.sops.yaml` key |
| Codex subscription | LiteLLM `chatgpt-sub/oai-responses/gpt-6-luna` → CLIProxyAPI → Codex backend | Existing in-cluster gateway binding                                  |

The probe used `store: false`, streaming responses, synthetic codes, and complete `response.output_item.done` items. It requested `reasoning.encrypted_content`. For ordinary continuation, it replayed the original user item and every returned output item, then appended a recall question. Both seed calls used a completed `reasoning` item with nonempty `encrypted_content` and a `message` item. The direct API seed used low effort; the subscription seed with a reasoning item used medium effort.

| Source → receiver       | Same-surface control | Cross-surface continuation | Direct API request ID                                 |
| ----------------------- | -------------------- | -------------------------- | ----------------------------------------------------- |
| Paid API → subscription | HTTP 200, exact code | HTTP 200, exact code       | Seed `req_e1d54a53d2c34fc5acdc7795fe284072`           |
| Subscription → paid API | HTTP 200, exact code | HTTP 200, exact code       | Receiving call `req_51016b747eda4632b802ccf85f382d33` |

The code was still present in the replayed user text. This proves that the receiving route accepted the completed encrypted reasoning item alongside the history and continued the visible conversation. It does **not** isolate the reasoning item's semantic contribution.

For compaction, each source received the original synthetic history plus a final `compaction_trigger`. The replay request contained **only the returned opaque `compaction` item and a generic recall question**. The original user text and code were absent. Both same-surface controls and both cross-surface recalls returned the exact code:

| Compaction source → receiver | Source result                    | Same-surface recall  | Cross-surface recall | Direct API request ID                                 |
| ---------------------------- | -------------------------------- | -------------------- | -------------------- | ----------------------------------------------------- |
| Paid API → subscription      | HTTP 200, encrypted `compaction` | HTTP 200, exact code | HTTP 200, exact code | Compaction `req_bc98030d54f740d18ff42e24a5253d15`     |
| Subscription → paid API      | HTTP 200, encrypted `compaction` | HTTP 200, exact code | HTTP 200, exact code | Receiving call `req_c5138f91691540ee9956be20ed7531c8` |

The paid API accepted the ordinary explicit trigger without a private header. The successful subscription compaction call used `x-openai-internal-codex-responses-lite: true`, `x-codex-beta-features: remote_compaction_v2`, and `reasoning.context: all_turns`. Setting `max_output_tokens` to 192 was rejected on both routes with HTTP 400: `compaction_trigger` requires at least 20000 when a cap is specified. Omitting the cap succeeded. The subscription route also returned HTTP 400 until `reasoning.context: all_turns` was set. These settings applied to the compaction call; the recall calls used ordinary Responses requests.

This probe establishes **stateless item replay**. It did not use `previous_response_id`, whose server-side storage and ownership are a separate mechanism. [OpenAI's reasoning guide](https://developers.openai.com/api/docs/guides/reasoning) describes stateless encrypted reasoning, and its [compaction guide](https://developers.openai.com/api/docs/guides/compaction) describes replaying an opaque compaction item.

## Prompt-cache comparison

Each direction used a new roughly 4–5K-token synthetic developer prefix with an explicit `input_text` cache breakpoint. Within a direction, the prefix, `prompt_cache_key`, `prompt_cache_options.mode: explicit`, model, effort, and request settings stayed fixed; only a short trailing user question changed. We waited for a **positive same-surface cached read** before sending either cross-surface request. `cached_tokens` and `cache_write_tokens` below come from `usage.input_tokens_details` in the completed response.

| Writer → reader         |           Writer cold write | Writer control before crossing |         Reader first | Reader second, 12 s later | Writer return |
| ----------------------- | --------------------------: | -----------------------------: | -------------------: | ------------------------: | ------------: |
| Paid API → subscription | 0/4816 cached; 4803 written |           **4803/4819 cached** |               0/4817 |                    0/4817 | **4803/4817** |
| Subscription → paid API |               0/4336 cached |           **4096/4339 cached** | 0/4337; 4323 written |      **4323/4337 cached** | **4096/4337** |

The paid API writer/control/return request IDs were `req_2ca7767a0d6c47728601c92005dfc313`, `req_f1f3db823efe43f7b341976dac878baa`, and `req_daac6d8c1de34aa5abb1257225ea1abb`. In the reverse arm, the first paid API reader request was `req_f6dfcad9390849699b54b16acfa6931e` and the second was `req_3ea215edc33747eca97d5acc64f8328b`. LiteLLM did not expose an upstream `x-request-id` for the subscription calls. All tabled calls returned HTTP 200.

The direct API cached read of 4323 after its own 4323-token write is evidence of a new local cache entry, not of reuse from the subscription writer. The subscription route reported zero `cache_write_tokens` even when a later same-route read hit; its positive `cached_tokens` control is the useful meter there. Earlier short implicit-cache attempts on the paid API never produced a positive control and were excluded from the boundary inference. An explicit breakpoint did produce a 4803-token write and repeatable 4803-token reads.

**Interpretation:** These requests showed no paid API ↔ subscription cache reuse while both source caches were hot. [OpenAI's prompt-caching guide](https://developers.openai.com/api/docs/guides/prompt-caching) says caches are not shared across organizations and that a hit also depends on matching rendered prefixes and machine routing. We did not observe the backend's rendered hidden prefix or pin the subscription auth file, so the run cannot separate account isolation from route-specific prefix or routing effects. Do not use these misses as a guarantee that no future cross-surface hit is possible.

The probe's code and raw JSON-lines output were kept in temporary task scratch, not in the repository. No credential or user content was copied into this document.
