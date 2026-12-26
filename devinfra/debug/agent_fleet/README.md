# Codex worker feasibility, 2026-08-28

A Claude Code Web orchestrator drove two GPT-5.6 Luna tasks through LiteLLM
with Codex CLI 0.150.1. Both passed independent checks, including one across
compaction. The separate `claude -p` trial never completed. These are historical
results on retired `chatgpt/` routes.

[Worker runbook](codex_orchestration_runbook.md) · [Routing and cost survey](prior_art.md)
· [Current client budgets](../../../model_catalog/client_budgets.md)

## Responses via Codex

The operator authorized the test key for this run. `/v1/models` returned 17
models. A single turn on `chatgpt/oai-responses/gpt-5.6-luna` returned
`TRACE_OK` and `turn.completed` with 13,083 input and six output tokens.

- **Implementation.** After four commands the worker reported
  `DRIVE_A_GREEN` for `wordfreq.py`. All three tests passed on rerun.
  Independently, `top_words("The cat, the DOG! the bird. cat dog", 3)`
  returned `[("the",3),("cat",2),("dog",2)]` and empty input returned `[]`.
- **Compaction.** With `model_context_window = 24000` and a ~25k-token
  file, the event stream warned of multiple compactions. The completed
  result matched the precomputed first-line marker `QUACK-7731-ZULU` and
  tally `WIDGET=517`.
- **Metadata.** Codex warned about missing model metadata and continued.
  Strict config accepted `model_context_window` but rejected
  `model_max_output_tokens`. Setting the window to 372000 left the warning
  in place. The run did not verify accounting at that size.

## Messages via Claude Code

Claude Code 2.1.251 assumed 200k tokens for the unrecognized
`chatgpt/ant-messages/gpt-5.6-luna`. The [July probe](../../../model_catalog/client_budgets.md)
accepted 370,629 input tokens and rejected 372,194. The warning appeared
on stderr before authentication. Capture both streams to a file to avoid
losing buffered output on timeout.

| Startup setting                                          | Observation                                                                                                   |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| Default                                                  | 200k warning, `effectiveWindow=180000`                                                                        |
| `CLAUDE_CODE_MAX_CONTEXT_TOKENS=372000`                  | No window warning, `effectiveWindow=352000`. The title subprocess without the override still reported 180000. |
| `CLAUDE_CODE_DISABLE_UNKNOWN_MODEL_WINDOW_ENFORCEMENT=1` | No warning, deferred to the API                                                                               |

The override changed the client estimate. A real compaction with that
override remains unverified. For wrapper configuration see the
[generated budgets](../../../model_catalog/client_budgets.md#claude-code-wrappers).

**Two failures prevented isolation.**

1. LiteLLM returned `401 token_not_found_in_db` for a token differing from
   the supplied one. The client's OAuth recovery waited up to 60 s for a
   rotated token on a static-key route.
2. Later, direct `/v1/messages` received zero bytes in 35 s while
   `/v1/models` and `/v1/responses` worked. A fresh `CLAUDE_CONFIG_DIR`
   also hung. That timeout left the earlier 401 unexplained. A healthy
   direct request with the same authorized key would be needed to compare
   reused and fresh client configurations.

## Scope of the result

The [August survey](prior_art.md) compared delegation costs, including the
orchestrator's reading and review overhead. These two tasks measured
correctness only. They established neither fleet economics nor a production
launcher. The [former Haku sandbox](codex_orchestration_runbook.md#running-the-fleet-as-cluster-pods)
was a separate transport trial.
