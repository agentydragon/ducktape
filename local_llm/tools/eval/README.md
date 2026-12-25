# Local coding evaluation tools

Reusable generation, isolation, memory-sampling, and task-verification tools
live here. [Frozen Rugged inputs](fixtures/) include the prompts, cohort and
EvalPlus lock used for the [October trials](../../rugged/history.md).
For the [JSON Lines task](fixtures/selected_task.json), copy the
[starter workspace](fixtures/jsonl_transform/) into scratch and rename
`tests/test_task.py.txt` to `tests/test_task.py` in that copy before running
the agent. Use a clean copy of the tests for verification. Keep outputs
and scores with the run.

The standard-library tools have Bazel targets:

```bash
bb run //local_llm/tools/eval:offline_exec -- --workspace <workspace> -- <command>
bb run //local_llm/tools/eval:run_ollama_cohort -- \
  --base-url http://127.0.0.1:11436 --model <local-model> \
  --cohort <frozen-cohort.json> --prompts <frozen-prompts.jsonl> --output <raw.jsonl>
bb run //local_llm/tools/eval:run_openai_compat_cohort -- \
  --base-url http://127.0.0.1:9379/v1 --model <local-model> \
  --cohort <frozen-cohort.json> --prompts <frozen-prompts.jsonl> --output <raw.jsonl>
bb run //local_llm/tools/eval:verify_generated_coding_task -- \
  <workspace> --result-json <verification.json>
bb run //local_llm/tools/eval:summarize_humaneval_plus -- \
  --raw <humaneval-plus-raw.jsonl> --scores <sample-scores.jsonl> \
  --score-summary <summary.json> --memory <memory-samples.jsonl> \
  --candidate <model-and-backend> --output <performance-summary.json>
```

`offline_exec` starts the command in a fresh `bubblewrap --unshare-net`
namespace. By default, a temporary Unix socket forwards only to one fixed
host-loopback backend; `--no-backend` disables that bridge. Bubblewrap and
socat come from the repository Nix environment. For an offline proof that
includes the model server, start the cached server inside the same outer
network namespace as the launcher, as the rugged run script does.

For interactive use on Rugged, see the [daily OpenCode and evaluation launchers](../../rugged/runtimes/llama_cpp.md#daily-opencode-and-evaluation-harness).
Both use host networking. The [October 13 Ollama run](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_coding/README.md#local-opencode-profile)
records which models were tested, their tool-call results, and how to find the captured requests and generated configuration.

`run_ollama_cohort` records native Ollama `/api/chat` requests and raw
responses, including token counts, durations, stop reasons, model digest,
memory snapshot, and power state. Its prompt and manifest inputs are required
so each run explicitly names the frozen sample and generation settings.
`run_openai_compat_cohort` applies the same frozen chat messages and records
the OpenAI-compatible response, usage, finish reason, requested seed, and
endpoint-returned model metadata. It uses `max_completion_tokens`; whether the
endpoint honored sampling parameters such as `seed` remains unknown unless the
server exposes evidence.
`sample_ollama_memory` records process RSS/HWM and deduplicated DRM client GTT
values. `probe_openai_tool_calls` captures OpenAI-compatible request and
response bodies for bounded tool-call checks.
`summarize_humaneval_plus` reports raw status/reason counts, quality scores,
server timing and token distributions, first-repeat timing, and memory-sampler
peaks/coverage. It labels native Ollama timings separately from GenAI-reported
NPU throughput/TTFT and does not infer client TTFT for non-streaming calls. It
does not infer prompt-processing throughput from total prompt tokens and
prefill time because prefix-cache contribution is not reported separately.

`prepare_evalplus.py` and `score_humaneval_plus_cohort.py` consume the pinned
EvalPlus runtime recorded next to each experiment's data. They are exported in
the Bazel package but deliberately are not Bazel Python targets: EvalPlus's
large dependency graph and Python-version requirements do not belong in the
repository-wide Python lock. Use the experiment's pinned requirements lock and
run the scorer in its dedicated environment, with one worker when measuring a
shared workstation.
