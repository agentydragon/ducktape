# GRPO training experiments

[`wordle_train.py`](wordle_train.py) trains Qwen3-1.7B with TRL's
`environment_factory`. The [in-process environment](wordle_env.py) uses NLTK
word lists and can download missing data on first use. Six tool iterations
can contain more than six calls. Only valid guesses spend attempts.

## Training

From `x/rl_finetune/`, start vLLM on GPU 0. The trainer's inline dependencies
don't install a global `trl`. The scripts follow Transformers `main`, so reruns
can differ from the May 2026 measurements.

```bash
CUDA_VISIBLE_DEVICES=0 uv run --no-project --with 'trl[vllm]' \
  --with 'transformers @ git+https://github.com/huggingface/transformers.git@main' \
  trl vllm-serve --model Qwen/Qwen3-1.7B
```

Once `http://localhost:8000/health/` is ready, run
`CUDA_VISIBLE_DEVICES=1 uv run wordle_train.py`. For one GPU, skip the server
and use `uv run wordle_train.py --colocate`.

- [Non-thinking sweep](runs/throughput_bench/results.md) ·
  [640-step sample and plots](runs/wordle_2026_05_03/notes.md).
- [Thinking probes](runs/reasoning_bench/results.md) ·
  [two-GPU launch arguments and startup](runs/reasoning_train_2026_05_05/notes.md).
  Match server and trainer context limits. `--max-completion-length` covers
  the full rollout including thinking, tools and continuations.

The trainer uses `/tmp/wordle_grpo_output/`. Watch `runs/` in TensorBoard
and `completions/completions_*.parquet` for samples. Normal GRPO records
`train/env/*` diagnostics with zero reward weights. Use the environment's
win metric for wins. `--metrics-out` writes after training and
`save_strategy="no"` disables periodic checkpoints.

## Benchmarks

**Use an isolated host for live probes.** [`bench.py`](bench.py) starts its
own server and runs `pkill -f VLLM::EngineCore` during teardown. This can
terminate unrelated engines. Probe names reuse files in `/tmp/wordle_bench/`.
Save prior configs, logs and metrics before rerunning.

```bash
uv run bench.py --suite thinking --probes think_8192_mem075 --max-steps 1
```

`uv run bench.py --report-only` rebuilds `results.csv` from local metrics for
all known probes, including historical entries. It starts no training.

[Open work](TODO.md) · [TRL GRPO](https://huggingface.co/docs/trl/main/en/grpo_trainer) ·
[OpenEnv](https://huggingface.co/docs/trl/main/en/openenv) ·
[DeepSeek-R1](https://arxiv.org/abs/2501.12948) · [Earlier inference experiment](../cotrl/)
