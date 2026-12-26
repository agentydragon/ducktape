# GRPO follow-ups

## Rollouts and evaluation

- Stop the tool loop on `env.done`. Check [post-game calls](runs/wordle_2026_05_03/notes.md)
  separately from multiple calls in a single turn.
- Build an agentic evaluation harness. At [8192 rollout / 16384 context](runs/reasoning_bench/results.md),
  compare concise-thinking prompts or rewards for distinct valid guesses.
  Track wins, invalid guesses, repeats and clipping. Consider supervised
  warmup if needed.
- Give long completions the full display width. Try one panel per rollout,
  with reward and advantage in the header, in place of TRL's
  `print_prompt_completions_sample` table.

## Training and throughput

- Script Vast.ai dependencies, weights, data mounts and training launch.
  Add checkpoint saving and transfer via Hugging Face Hub or S3.
- Repeat the [baseline](runs/throughput_bench/results.md) with the same
  warmup exclusion and step count as the comparison runs.
- Revisit asynchronous rollouts when the trainer can match LoRA and bf16.
  The May 3 TRL 1.3.0 review found no `peft_config` argument and a hard-coded
  fp32 load. Compare matched configurations before attributing a speedup
  to overlap.
