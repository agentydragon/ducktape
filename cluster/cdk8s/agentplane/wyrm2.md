# Local models in Agentplane staging

Choose **Central sampler → Basalt** for Wyrm2. New Haku threads start on Qwen4
at high effort. Select a different model when starting a new session. The four
routes have separate histories and no shared context compatibility group.

[Measurements and raw probes](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md)
from Dec 25 on Wyrm2's two RTX 5090s. Rates are median short-prompt decode
and total throughput across four short requests. Each configuration passed a
synthetic tool exchange [through LiteLLM](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#production-verification).
A cold load of abliterated Nano timed out on the public gateway at 300 s and
passed on retry. Staging uses the internal LiteLLM Service. The budgets below
include reasoning in output.

| Model            |     Input + output | Compact at | Effort                         | Single / four tok/s |
| ---------------- | -----------------: | ---------: | ------------------------------ | ------------------: |
| Qwen4 35B        | 1,015,808 + 32,768 |    983,040 | high                           |         486 / 1,142 |
| Muse Glimmer 1.5 |   114,688 + 16,384 |    103,219 | low by default, high available |           307 / 692 |
| Mistral 5 Nano   |   114,688 + 16,384 |    103,219 | high                           |           379 / 732 |
| Nano abliterated |     24,576 + 8,192 |     22,118 | high                           |           350 / 735 |

- **Qwen4** kept four 1M histories on GPU with 84–88 ms cached appends.
  Three [concurrent bursts](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#four-qwen-histories-and-a-replacement)
  delivered 734, 470 and 476 tok/s across four warm histories. All four cold
  reads took 91 s together. A new 1M read can evict a returning agent's prefix.
- **Muse** passed 112K retrieval and replay on the served single card at low effort.
  At 128K, high effort exhausted the 1,024-token reply budget on both placements.
- **Nano** passed [four warm 112K histories](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#nano-with-a-larger-context)
  with a 2,048 MiB display reserve. The larger context tests used a raised server limit.
  The **abliterated** pack passed at 31K with that reserve. Allow minutes for the first load.
  Its coding quality and refusal behavior remain unmeasured.

For coding capability, compare [Meta's benchmarks](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B#benchmarks)
and [Mistral's benchmarks](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview#benchmarks).
Their reference models scored 34.9 (Muse), 32.8 (Nano) and 21.2 (Qwen4) on Terminal-Bench 4.1.
Local quantization, effort and agent harness can change results.

[Selections](model_selections.py) feed the picker and [sampler](staging.py).
All four use Chat Completions through LiteLLM. Only Qwen uses its top-p and top-k overrides.
[Basalt](../ollama/README.md#basalt) loads one model at a time and drains active
requests before switching. A different model can cost minutes to load and evicts
the previous prefix cache. Group work by model. See the [inference notes](../../docs/inference/README.md#current-state)
for earlier runs and alternative backends.
