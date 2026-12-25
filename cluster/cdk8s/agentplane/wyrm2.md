# Wyrm2 models in Agentplane staging and OpenCode

Choose **Central sampler → Basalt** for Wyrm2. New Haku threads start on
**Muse Glimmer at high effort**. Choose a different model when starting a
session. The three routes have separate histories and no shared context
compatibility group. OpenCode offers the same models under
[Atlas inference](../../../nix/home/modules/atlas-inference.nix). Start a new
thread or reselect a model if your session still references a 128K or
32K alias or stock Basalt Qwen4. No session silently changes checkpoints.

| Model                 |     Input + output | Compact at | Effort                         | Single / four tok/s |
| --------------------- | -----------------: | ---------: | ------------------------------ | ------------------: |
| Muse Glimmer 1.5      | 1,032,192 + 16,384 |    928,972 | high by default, low available |           307 / 692 |
| Mistral 5 Nano        | 1,032,192 + 16,384 |    928,972 | high                           |           379 / 732 |
| Qwen4 35B abliterated | 1,015,808 + 32,768 |    983,040 | high                           |         540 / 1,138 |

**For Muse, plan on 2 × 1M or 4 × 512K across Wyrm2.** The
[four slots](../inference/README.md#basalt) share one KV pool per GPU.
Four independent 1M histories cannot all stay in GPU memory.

[December 25 measurements](https://github.com/agentydragon/ducktape/blob/c6e9c4c34c9/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md) on Wyrm2's two RTX 5090s.
The last column shows short-prompt decode and aggregate throughput over
four requests. The Muse figures used a single worker. The
[Basalt pool](../inference/README.md#basalt) now uses one worker per GPU
and prefers the same worker on a Session's later turns.
[Four live Agentplane Sessions](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#live-agentplane-sessions-on-muse)
used both GPUs. Follow-ups reused cached prompts, but one Session moved
to the other GPU when its worker was full and had to reread 120K tokens.
The Qwen4 figures come from a single run. Output includes
reasoning. All three packs passed a synthetic tool exchange in isolation.

The compaction thresholds apply to Agentplane. OpenCode has its own
compaction policy. A [large OpenCode paste](../../docs/inference/runs/2026-12-25_wyrm2_models/round4/README.md#opencode-on-the-restored-router)
can trigger an early summary. The [per-command workaround](../../docs/inference/runs/2026-12-25_wyrm2_models/round5/README.md#large-pastes-in-opencode)
passed at 990K. Use it only for bounded requests. See the [cost of
appending 2K–16K to an existing 1M history](../../docs/inference/runs/2026-12-25_wyrm2_models/round5/README.md).
The 1M window is per request. Keep a model loaded
between turns to reuse the prompt cache. At [one million tokens](https://github.com/agentydragon/ducktape/blob/c6e9c4c34c9/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md#one-million-tokens-on-muse-and-nano),
Muse took 666 s to first output and 621 ms on a cached follow-up.
Nano took 138 s and 90 ms. For faster cold reads, try [abliterated Qwen4](https://github.com/agentydragon/ducktape/blob/c6e9c4c34c9/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md#smaller-abliterated-option)
at 21.6 s for 985,758 tokens. These times exclude checkpoint loading.

For independent agents with long histories, [abliterated Qwen4](../../docs/inference/runs/2026-12-25_wyrm2_models/round4/README.md#four-million-token-histories-on-abliterated-qwen4)
kept four 1M prompts warm. Replacing one made another wait 45 s for
its first delta. [Starting the warm turns first](../../docs/inference/runs/2026-12-25_wyrm2_models/round4/README.md#start-returning-agents-first)
kept all three below 730 ms in one repeat. [Nano](../../docs/inference/runs/2026-12-25_wyrm2_models/round4/README.md#nano-can-resume-two-1m-conversations-with-host-memory)
resumed two 1M histories with host restores. These checks test capacity.
We did not measure how ablation affected coding or refusal rates.

For short lookups in a long log, try **Muse at low effort**. In a
[250K-token proxy check](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#live-muse-through-litellm),
high effort exhausted even a 16,384-token reply budget with no visible answer.
Low effort returned all three labels correctly in 73 tokens.

For coding capability, compare [Meta's benchmarks](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B#benchmarks)
and [Mistral's benchmarks](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview#benchmarks).
Their reference models scored 34.9 (Muse), 32.8 (Nano) and 21.2 (stock Qwen4) on Terminal-Bench 4.1.
Local quantization, effort and agent harness can change results.

[Selections](model_selections.py) feed the picker and [sampler](staging.py).
All three use Chat Completions through LiteLLM. Only Qwen uses its top-p and top-k overrides.
[Basalt](../inference/README.md#basalt) loads one model at a time and drains active
requests before switching. A different model can cost minutes to load and evicts
the previous prefix cache. Group work by model. See the [inference notes](../../docs/inference/README.md#current-state)
for earlier runs and alternative backends.
