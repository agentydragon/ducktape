# Historical quota API observations

These account endpoints are private provider APIs, not stable public contracts. In the deployed Dashboard, Claude and Codex calls use CLIProxyAPI management; local direct mode still reads the credential files below. The current parsers are [`ClaudeProvider`](../../aiquota/providers/claude.py) and [`CodexProvider`](../../aiquota/providers/codex.py).

## Claude Code

Direct mode reads `~/.claude/.credentials.json` → `claudeAiOauth.accessToken` and requests `GET https://api.anthropic.com/api/oauth/usage` with `anthropic-beta: oauth-2025-04-20`.

Captured responses used optional `five_hour` and `seven_day` buckets with numeric `utilization` and ISO 8601 `resets_at`:

```json
{
  "five_hour": { "utilization": 45.0, "resets_at": "2025-05-01T18:00:00Z" },
  "seven_day": { "utilization": 12.0, "resets_at": "2025-05-07T00:00:00Z" }
}
```

Per-model buckets were absent from the retained samples. The current parser maps the two general buckets and does not require either to be present.

## OpenAI Codex

Direct mode reads `~/.codex/auth.json` → `tokens.access_token` and `tokens.account_id`, then calls `GET https://chatgpt.com/backend-api/wham/usage`.

One captured response was:

```json
{
  "plan_type": "pro",
  "rate_limit": {
    "primary_window": {
      "used_percent": 6,
      "limit_window_seconds": 604800,
      "reset_after_seconds": 592777,
      "reset_at": 1784495031
    },
    "secondary_window": null
  }
}
```

Both window slots are optional transport fields. The current parser classifies a window by `limit_window_seconds`, uses `reset_after_seconds` to derive its reset time, and ignores the captured `reset_at`. From 2026-08-28 through 2026-09-30, the retained account samples had only the weekly window.
