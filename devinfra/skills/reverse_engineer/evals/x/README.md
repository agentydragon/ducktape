# Reverse-engineering eval — Inspect AI

Inspect AI port of the manually-scored Agent Framework eval at
`../agent_framework/`. A `react` agent recovers Go source from a
`garble`-obfuscated binary; an LLM judge grades it against
`../tasks/go_crypto_server/RUBRIC.yaml` in a separate grader container.

The grader runs in a separate container with read-only mounts for the
recovered source, reference source, specimen spec, and rubric. The agent
container never receives the reference, spec, or rubric. The empty-work
and reference-work validation targets check the judge's floor and ceiling
before trusting eval scores.

## Files

| File                | Purpose                                                                                                          |
| ------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `task.py`           | `@task reverse_engineer_go_crypto`, `validate_empty_work`, `validate_reference_work`, the `rubric_judge` scorer. |
| `run.py`            | `bb run :run_bin` entry — runs the agent eval against `--model`.                                                 |
| `validate_judge.py` | `bb run :validate_empty` / `:validate_reference` — judge floor/ceiling sanity checks (no agent).                 |
| `_runner.py`        | Shared CLI: credential check, log-dir defaulting, `inspect_eval()` call.                                         |
| `compose.yaml`      | Agent docker sandbox: `python:3.14-slim`, `working_dir=/work`.                                                   |
| `BUILD.bazel`       | `:task` library + `:run_bin` / `:validate_judge_bin` / `:validate_empty` / `:validate_reference` binaries.       |

## Run

```bash
# Eval — Haiku (default model)
bb run //devinfra/skills/reverse_engineer/evals/x:run_bin

# Eval — Sonnet
bb run //devinfra/skills/reverse_engineer/evals/x:run_bin -- --model anthropic/claude-sonnet-5

# OpenAI-compatible
bb run //devinfra/skills/reverse_engineer/evals/x:run_bin -- --model openai/gpt-4o-mini

# Watch the conversation in realtime instead of the plain summary
bb run //devinfra/skills/reverse_engineer/evals/x:run_bin -- --display conversation

# Judge floor (empty /grade/recovered/) — expected score ~0.0
bb run //devinfra/skills/reverse_engineer/evals/x:validate_empty

# Judge ceiling (reference *.go in /grade/recovered/) — expected score >0.85
bb run //devinfra/skills/reverse_engineer/evals/x:validate_reference
```

`bb run` builds on RBE and runs the binary locally. The Python process
needs to talk to a local docker daemon, which is why we use `bb run`
(not `bbr`) — the binary runs on the host where Docker is available.

Eval logs land in `./eval_logs/<utc-stamp>/`; judge-validation logs in
`./validate_judge_logs/<case>/<utc-stamp>/`. Both relative to
`BUILD_WORKING_DIRECTORY`.

## Inspecting logs

```bash
env -u PYTHONPATH uvx --from inspect-ai inspect view start --log-dir eval_logs
```

`uvx` resolves Inspect into a one-shot venv. The `env -u PYTHONPATH`
prefix is the same NixOS dodge the [archived Inspect sweep](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/run_inspect_sweep.py)
uses — without it the Nix-store `pydantic` leaks into the uv venv and
clashes with the venv's `pydantic_core`. If `inspect-ai` is installed
globally (`uv tool install inspect-ai`), `inspect view start --log-dir …`
works the same way.

There is no Bazel `:view` target — Inspect's view server mounts its
frontend `dist/` via Starlette `StaticFiles`, which `realpath`s every
request and rejects runfiles symlinks. The `.eval` files are
self-contained; serve them with `uvx` instead.

## Status (2026-04-29)

- **Agent eval**: end-to-end runnable. Verified against
  `anthropic/claude-haiku-4-5-20251001` (last full run: 6:34 wall, 131
  messages, 2.3M tokens, cache-read:input ratio ~14000:1).
- **Rubric judge**: drives a second react loop in its own grader
  docker container; reads recovered/reference/spec/rubric over `bash`,
  emits a schema-validated `submit_grade` tool call. Per-item grades +
  justifications land in `Score.metadata['per_item']`.
- **Floor/ceiling validation**: the previous 11-item, 94-weight rubric
  yielded empty → 0.000 and reference `*.go` → 0.940 (both high confidence).
  These historical scores do not validate the current 13-item rubric; both
  validation targets remain available.
- **Rubric**: 13 items, weights sum to 108. The original
  `mac_security_analysis` item (which asked whether the agent reasoned
  about a length-extension vulnerability) was removed — the rubric is
  now scoped to source reconstruction only.

## Followups

See <../TODO.md> for open eval work.
