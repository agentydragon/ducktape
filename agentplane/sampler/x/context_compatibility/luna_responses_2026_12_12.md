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

Choose one command from this directory. Each run uses up to five subscription requests with no retries. The script runs inside the LiteLLM pod using its existing binding. It never executes model-generated code.

```sh
kubectl -n litellm exec -i deploy/litellm -c litellm -- python - --mode tool-only < luna_responses.py
kubectl -n litellm exec -i deploy/litellm -c litellm -- python - --mode reasoning-suffix < luna_responses.py
```

Use `tool-only` to repeat the observed experiment. The untried `reasoning-suffix` mode adds a reasoning task and stops before either replay if the tool turn lacks encrypted reasoning. It reports recall separately from transformations. A reported reasoning removal fails the check even with perfect recall. Missing or null transformation data leaves the result inconclusive. An empty list means the provider reported no removals. It cannot prove the model used that reasoning.
