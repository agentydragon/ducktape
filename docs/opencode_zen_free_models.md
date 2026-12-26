# OpenCode Zen — April 2026 snapshot

[Original survey](https://github.com/agentydragon/ducktape/commit/5b6e68560b8)
of `https://opencode.ai/zen/v1/`. The free roster, access and quotas can change.
Recheck them before reuse. The survey considered only optional CI tasks
such as PR summaries. Shared runner IPs can exhaust a daily allowance.

## Recorded free models

| Advertised context | IDs                                                                                             |
| ------------------ | ----------------------------------------------------------------------------------------------- |
| 1M                 | `qwen3.6-plus-free`, `mimo-v2-pro-free`                                                         |
| 400k               | `gpt-5-nano`                                                                                    |
| 262k               | `mimo-v2-flash-free`, `mimo-v2-omni-free`, `kimi-k2.5-free`                                     |
| 256k               | `grok-code`                                                                                     |
| 205k               | `glm-5-free`, `glm-4.7-free`, `minimax-m2.5-free`, `minimax-m2.1-free`, `nemotron-3-super-free` |
| 200k               | `big-pickle`                                                                                    |
| 131k               | `trinity-large-preview-free` (no reasoning listed)                                              |

The survey listed tools and reasoning for all other entries. It recorded
daily per-IP limits, a roughly week-long 2× allowance for new IPs and
token-based promotions. Exact thresholds were unknown.

## Recorded request formats

The survey used the literal `public` without interactive login.

| POST path under `/zen/v1/`       | Header                         |
| -------------------------------- | ------------------------------ |
| `chat/completions`, `responses`  | `Authorization: Bearer public` |
| `messages`                       | `x-api-key: public`            |
| `models/{model}:generateContent` | `x-goog-api-key: public`       |
