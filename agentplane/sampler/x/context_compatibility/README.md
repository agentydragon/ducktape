# Provider context replay

The [2026-12-08 GPT-6 Luna probe](../../../../docs/codex_subscription_openai_api_transfer.md) found exact stateless history and opaque compaction recall in both directions between the paid OpenAI API and the Codex subscription route. Its controlled prompt-cache reads did not cross those surfaces. This is live route evidence, not a change to a sampler model group.

## Claude Messages

The staging sampler's native Messages group contains the direct Anthropic API routes for Haiku 5.5, Sonnet 5.5, Opus 5.5, and Fable 5.2. All four use the same organization connection, adaptive thinking, strict prefix binding and signed on-demand compaction. Anthropic documents that a model switch can replay the original messages. The receiving model may ignore thinking signed by another model for that turn. A model that supports on-demand compaction can consume another such model’s signed summary. [Preserved thinking](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking) · [Compaction and model changes](https://platform.claude.com/docs/en/build-with-claude/compaction-thinking-blocks)

Run these from this directory. The script runs inside the gateway pod and uses its existing binding for the selected endpoint. It sends synthetic text at low effort with a 512-token output cap. The first model gets a random passphrase. Subsequent models receive the original content blocks and must return the exact passphrase. In compaction mode the last model gets only the signed summary and recall question. Output includes block types and binding transformations.

```sh
kubectl -n litellm exec -i deploy/litellm -- python - direct --sampler-options < messages_probe.py
kubectl -n litellm exec -i deploy/litellm -- python - direct --sampler-options --compact < messages_probe.py
kubectl -n litellm exec -i deploy/litellm -- python - proxy < messages_probe.py
kubectl -n litellm exec -i deploy/litellm -- python - proxy --sampler-options --compact < messages_probe.py
```

## December 4, 2026 staging results

| Endpoint and check                                                 | Observed result                                                                                                                                                                                      |
| ------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Direct organization API, staging options                           | HTTP 400 on the first Haiku turn due to insufficient API credits. Direct cross-model inference and signed compaction remain unverified on this account.                                              |
| Subscription gateway, ordinary Messages                            | Haiku → Sonnet → Opus → Fable returned HTTP 200 on all four turns. All three successors recalled the passphrase. Opus returned a signed thinking block and Fable accepted the history containing it. |
| Subscription gateway, staging options and compaction               | Haiku answered the seed. Its compaction request returned HTTP 400 reporting that compaction and context management cannot be combined. The probe sent only the compaction directive.                 |
| Gateway, configured Antigravity Sonnet 4.6 → Opus 4.6 Thinking IDs | Sonnet answered. The configured Opus ID returned HTTP 400, unknown provider. These routes reach Central Sampler through the Responses bridge.                                                        |

The staging declaration covers the direct API connection. The proxy results describe a different provider path. The PostgreSQL-backed sampler regression inspects the outgoing Messages request after switching, with original signed thinking and with a signed summary.

## Antigravity through the Responses bridge

On December 4, 2026 we exercised all five Antigravity route IDs in the live staging sampler ConfigMap. From the LiteLLM pod we called its streaming `/v1/responses` endpoint with low effort and a 512-token output cap. The first assistant invented a call sign with a random prefix. Each successor received the original user messages and all streamed `response.output_item.done` items and had to repeat the first assistant's exact answer. This checks ordinary provider replay. It does not exercise the Agentplane command, tools, or compaction.

```sh
kubectl -n litellm exec -i deploy/litellm -- python - gemini-3.5-flash-lite gemini-3-flash gemini-3.8-flash-high < antigravity_responses.py
kubectl -n litellm exec -i deploy/litellm -- python - claude-sonnet-4-6 claude-opus-4-6-thinking < antigravity_responses.py
kubectl -n litellm exec -i deploy/litellm -- python - gemini-3-flash gemini-3.5-flash-lite claude-sonnet-4-6 gemini-3-flash < antigravity_responses.py
kubectl -n litellm exec -i deploy/litellm -- python - gemini-3.8-flash-high claude-opus-4-6-thinking < antigravity_responses.py
```

- Flash Lite → Flash and Flash → Flash Lite → Sonnet → Flash completed with exact recall at every switch. Both Gemini models emitted reasoning and message items. Sonnet emitted a message.
- `gemini-3.8-flash-high` and `claude-opus-4-6-thinking` returned HTTP 400, “unknown provider for model”, on both replay and fresh input.
- The upstream CLIProxyAPI registry advertised `gemini-3.8-flash-tiered` under `antigravity`. On its Messages endpoint, Flash Lite → that exact ID returned HTTP 200 and recalled the passphrase. Staging has no Responses route for that ID. Reproduce with `kubectl -n litellm exec -i deploy/litellm -- python - proxy gemini-3.5-flash-lite gemini-3.8-flash-tiered < messages_probe.py`.
- The same registry labels both `claude-sonnet-4-6` and `claude-opus-4-6` as `anthropic`. Success through the staging Sonnet route establishes replay through the bridge. The billing account used for inference was not verified.

## GPT-6 Luna synthetic tool replay

[Replay a tool call and its result](luna_responses.py) after replacing the earlier prefix with an encrypted summary. The [December 12 run and instructions](luna_responses_2026_12_12.md) cover exact recall and the separate check for encrypted reasoning in the retained turn.
