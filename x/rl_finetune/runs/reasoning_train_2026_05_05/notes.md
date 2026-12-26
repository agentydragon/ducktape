# Thinking run — startup only, 2026-05-05

[Probe selection](../reasoning_bench/results.md) · [Training guide](../../README.md)

Qwen3-1.7B on `wyrm2`, GPU 0 serving, GPU 1 training. Observed arguments
from `x/rl_finetune/` (batch 1 × accumulation 64).

```bash
CUDA_VISIBLE_DEVICES=0 trl vllm-serve --model Qwen/Qwen3-1.7B \
  --host 127.0.0.1 --port 8000 --max-model-len 16384 --gpu-memory-utilization 0.75

CUDA_VISIBLE_DEVICES=1 uv run wordle_train.py --think \
  --vllm-server-port 8000 --vllm-server-timeout 300 --vllm-max-model-length 16384 \
  --max-completion-length 8192 --batch-size 1 --grad-accum 64 --num-generations 8 \
  --gradient-checkpointing --temperature 1.0 --top-p 1.0 --top-k 0 --min-p 0.0 \
  --metrics-out /tmp/wordle_thinking_train_metrics.json
```

At 04:45:59 local, `VLLM::EngineCore` was present. Of 32607 MiB per GPU,
vLLM used 5536 MiB (73% utilization), the trainer 8762 MiB (0%).
The metrics file was absent. The trainer writes it after `train()` returns.
The snapshot recorded no final outcome.

TensorBoard log under `/tmp/wordle_grpo_output/runs/` —
`May05_03-41-10_wyrm2/events.out.tfevents.1777977670.wyrm2.1929502.0`.

## Reading completion samples

The **8192 probe** motivated this launch. In `completions_00001.parquet`
inspect zero-based rows 23, 33, 62, 9, 12, 16, 3, 34 and 5. Compare
`completion` and `reward_func` with `metric_invalid_length`,
`metric_invalid_word` and `metric_unique_guesses`. Samples included invented
feedback and tags, premature prose answers, invalid words and repeats.

The recorded TRL clipped ratio counted sequences ending without EOS/PAD.
The tool loop could also shorten a continuation or omit feedback to fit
the remaining rollout budget.
