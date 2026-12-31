# Provider context replay

[Sampler switch rules](../../SPEC.md#model-changes) · [Staging routes](../../../../cluster/cdk8s/agentplane/staging.py) · [Background compaction checks](../../plans/background_compaction.md#proof-and-rollout)

Probes exercise provider paths directly. Sampler switch eligibility depends on the configured route group and API contract.

## GPT-6 Luna

- [Two subscription accounts, November 28](luna_cache_2026_11_28.md) — identical cached counts on retries. Reader-side warming remains possible.
- [Paid API ↔ subscription, December 8](luna_transfer_2026_12_08.md) — exact stateless and compacted recall both ways. First cross-route cache reads missed.
- [Encrypted summary plus later tool result, December 12](luna_responses_2026_12_12.md) — exact recall. No encrypted reasoning in the retained tool turn.

## Run one probe

From this directory, choose a script and arguments below. Each invocation sends live synthetic requests through the [gateway Pod's bindings](../../../../cluster/cdk8s/litellm/proxy.py). Check route availability and spend first. Route names below identify the tested configurations.

```bash
replay_probe() {
  local script=$1
  shift
  kubectl -n litellm exec -i deploy/litellm -c litellm -- python - "$@" < "$script"
}
```

## Claude Messages

December 4, 2026. [`messages_probe.py`](messages_probe.py) · Low effort, 512 output tokens. Haiku 5.5 → Sonnet 5.5 → Opus 5.5 → Fable 5.2. Require exact passphrase recall from the original blocks. With `--compact`, ask the last model using only the first model's signed summary and the question.

| Arguments after `replay_probe messages_probe.py`                   | Result                                                                                                                            |
| ------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------- |
| `direct --sampler-options` or `direct --sampler-options --compact` | Haiku seed failed, HTTP 400, insufficient organization API credits. Neither direct switch nor compaction verified.                |
| `proxy`                                                            | Four HTTP 200s. Three exact recalls. Fable accepted Opus's signed thinking in history.                                            |
| `proxy --sampler-options --compact`                                | Haiku seed succeeded. HTTP 400 on compaction, incompatible with context management despite sending only the compaction directive. |
| `proxy gemini-3.5-flash-lite gemini-3.8-flash-tiered`              | Exact recall, HTTP 200. CLIProxyAPI listed `tiered` under `antigravity`. No corresponding staging Responses route at inspection.  |

`--sampler-options` tests adaptive thinking, strict prefix binding, cache controls, tools and diagnostics. The [Anthropic adapter tests](../../providers/anthropic/anthropic_test.go) check outbound signed thinking and compaction replay. Acceptance alone leaves [use of another model's thinking](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking) unresolved. [Compaction and model changes](https://platform.claude.com/docs/en/build-with-claude/compaction-thinking-blocks)

## Antigravity through the Responses bridge

December 4, 2026. [`antigravity_responses.py`](antigravity_responses.py) · Streaming `/v1/responses`, low effort, 512 output tokens. Replay user messages and every `response.output_item.done` item. Require exact recall of the first assistant's random call sign. No Agentplane commands, tools or compaction.

| Arguments after `replay_probe antigravity_responses.py`                 | Result                                      |
| ----------------------------------------------------------------------- | ------------------------------------------- |
| `gemini-3.5-flash-lite gemini-3-flash gemini-3.8-flash-high`            | Flash recalled. Flash High rejected replay. |
| `claude-sonnet-4-6 claude-opus-4-6-thinking`                            | Sonnet answered. Opus rejected replay.      |
| `gemini-3-flash gemini-3.5-flash-lite claude-sonnet-4-6 gemini-3-flash` | All three switches recalled exactly.        |
| `gemini-3.8-flash-high claude-opus-4-6-thinking`                        | Both rejected fresh input.                  |

All four rejections were HTTP 400, unknown provider. Flash and Flash Lite emitted reasoning and messages, Sonnet a message. The registry labeled `claude-sonnet-4-6` and `claude-opus-4-6` as `anthropic`. Billing account unverified.
