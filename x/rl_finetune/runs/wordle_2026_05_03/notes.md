# Non-thinking run — first 640 steps, 2026-05-03

Started 18:33 on `wyrm2` (2× RTX 5090). Qwen3-1.7B, vLLM defaults on GPU 0,
trainer on GPU 1 after the [batch-size fallback](https://github.com/agentydragon/ducktape/commit/10b83406452).
Recorded TensorBoard directory `/tmp/wordle_grpo_output/runs/May03_18-33-12_wyrm2`.

```text
--batch-size 2 --grad-accum 32 --num-generations 16 --no-gradient-checkpointing
--liger-kernel --max-completion-length 1024 --lr 5e-6 --epochs 1000 --n-prompts 512
```

640 steps in ~6.5 hours (~36 s/step), no OOM. Server used 30.9/32 GB,
trainer 31.8/32 GB. For longer sequences, [the May 5 launch](../reasoning_train_2026_05_05/notes.md)
reduced the batch to one and enabled checkpointing.

| Steps   | Mean `train/reward` | Max logged value |
| ------- | ------------------- | ---------------- |
| 1–50    | 0.156               | 0.375            |
| 201–250 | 0.167               | 0.341            |
| 401–450 | 0.179               | 0.306            |
| 601–640 | 0.212               | 0.416            |

The mean rose 36% between the first and last windows. Partial credit
(green 1, yellow 0.5, sum divided by five) can raise this without a win.
Aggregates cannot establish the individual win rate. Reward standard
deviation stayed around 0.20–0.21, gradient norm fell 0.10 → 0.014 and
loss ranged from −0.38 to +0.08.

- Tool calls rose 6.5 → 9.3 per rollout. A turn could include multiple
  calls and the model continued after game over. Post-game calls returned
  text, so zero tool failures hid wasted calls.
- Mean completion length rose 150 → 214 tokens. Clipping peaked at 0.156
  and ended at zero.

[Reward](reward_heatmap.png) · [Invalid guesses](invalid_curve.png) ·
[Calls per turn](calls_per_turn.png) · [Diversity](guess_diversity.png) ·
[Plotter](../../analyze_run.py)
