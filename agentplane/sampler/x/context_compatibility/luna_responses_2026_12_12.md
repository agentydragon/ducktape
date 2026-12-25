# GPT-6 Luna synthetic tool replay

On December 12, 2026 (Pacific time), Luna recalled both random codes exactly with the original prefix and with its encrypted replacement. We used only `chatgpt-sub/oai-responses/gpt-6-luna` through the LiteLLM Responses bridge. All five requests returned HTTP 200.

The tool call completed 2.12 seconds after dispatch, while compaction was still running. Compaction took 3.01 seconds. The harness supplied a fresh code in a synthetic result with the returned call ID. Both replays used the same later user message, tool call and result. None contained the first code.

| Request                        | Output items                  | Encrypted reasoning items |
| ------------------------------ | ----------------------------- | ------------------------: |
| Seed                           | Reasoning, message            |                         1 |
| Compaction                     | One encrypted compaction item |                         0 |
| Tool                           | Custom tool call              |                         0 |
| Control with original prefix   | Reasoning, message            |                         1 |
| Replay with replacement prefix | Message                       |                         0 |

**Reasoning retention is still unverified.** The only reasoning item before the replays belonged to the summarized prefix. The original logger saw no prefix mismatch and reported an empty `input_transformations` field throughout. It treated `null` and `[]` alike. We kept no raw responses.

## Reproduce

Use [the gateway helper](README.md#run-one-probe) with [`luna_responses.py`](luna_responses.py).
Choose one mode. At most five subscription requests, no retries or execution of model-generated code.

```bash
replay_probe luna_responses.py --mode tool-only
replay_probe luna_responses.py --mode reasoning-suffix
```

`tool-only` repeats the observed experiment. The untried `reasoning-suffix` mode requires
encrypted reasoning before replay. Reported reasoning removal (including a prefix mismatch)
fails even with exact recall. Missing, null or invalid transformations also fail the check
and leave retention inconclusive. An empty list
means no reported removals. It cannot establish use of the reasoning.
