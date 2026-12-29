# Wyrm2 models in Agentplane staging and OpenCode

Choose **Central sampler → Basalt** for Wyrm2. New Haku Sessions start on
**Muse Glimmer at high effort**. Choose a different model when starting a
session. The three routes have separate histories and no shared context
compatibility group. OpenCode offers the same models under
[Atlas inference](../../../nix/home/modules/atlas-inference.nix). Start a new
Session or reselect a model if your Session still references a 128K or
32K alias or stock Basalt Qwen4. No Session silently changes checkpoints.

| Model                 |     Input + output | Compact at | Effort                         |
| --------------------- | -----------------: | ---------: | ------------------------------ |
| Muse Glimmer 1.5      | 1,032,192 + 16,384 |    928,972 | high by default, low available |
| Mistral 5 Nano        | 1,032,192 + 16,384 |    928,972 | high                           |
| Qwen4 35B abliterated | 1,015,808 + 32,768 |    983,040 | high                           |

**For Muse, plan on 2 × 1M or 4 × 512K across Wyrm2.** The
[four slots](../inference/README.md#basalt) share one KV pool per GPU.
Four independent 1M histories cannot all stay in GPU memory.

See [Wyrm2 measurements](../../../local_llm/wyrm2/README.md#daily-use) for
cold and cached latency, decode rates and concurrency by model.
[Four live Agentplane Sessions](../../../local_llm/wyrm2/runs/2026_12_25_models/README.md#live-agentplane-sessions-on-muse)
used both GPUs. One Session had to reread 120K tokens when its worker was full.

The compaction thresholds apply to Agentplane. OpenCode has its own
compaction policy. A [large OpenCode paste](../../../local_llm/wyrm2/runs/2026_12_25_models/round4/README.md#opencode-on-the-restored-router)
can trigger an early summary. The [per-command workaround](../../../local_llm/wyrm2/runs/2026_12_25_models/round5/README.md#large-pastes-in-opencode)
passed at 990K. Use it only for bounded requests. See the [cost of
appending 2K–16K to an existing 1M history](../../../local_llm/wyrm2/runs/2026_12_25_models/round5/README.md).
For independent agents with long histories, try **abliterated Qwen4**.
[Start returning agents first](../../../local_llm/wyrm2/runs/2026_12_25_models/round4/README.md#start-returning-agents-first)
to reduce waits when a new history arrives.

For short lookups in a long log, try **Muse at low effort**. In a
[250K-token proxy check](../../../local_llm/wyrm2/runs/2026_12_25_models/README.md#live-muse-through-litellm),
high effort exhausted even a 16,384-token reply budget with no visible answer.
Low effort returned all three labels correctly in 73 tokens.

See [published coding comparisons](../../../local_llm/research/README.md#coding-evidence)
for differences between the reference models.

[Selections](model_selections.py) feed the picker and [sampler](staging.py).
All three use Chat Completions through LiteLLM. Only Qwen uses its top-p and top-k overrides.
[Basalt](../inference/README.md#basalt) loads one model at a time and drains active
requests before switching. A different model can cost minutes to load and evicts
the previous prefix cache. Group work by model.
