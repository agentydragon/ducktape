# Local models in Agentplane staging

Choose **Central sampler → Basalt** for Wyrm2. New Haku threads start on
**Muse Glimmer at high effort**. Choose a different model when starting a
session. The three routes have separate histories and no shared context
compatibility group. Old stock Qwen4 and abliterated Nano IDs are absent
from this sampler. Start a new thread to use one of the current routes.

| Model                 |     Input + output | Compact at | Effort                         | Single / four tok/s |
| --------------------- | -----------------: | ---------: | ------------------------------ | ------------------: |
| Muse Glimmer 1.5      |   114,688 + 16,384 |    103,219 | high by default, low available |           307 / 692 |
| Mistral 5 Nano        |   114,688 + 16,384 |    103,219 | high                           |           379 / 732 |
| Qwen4 35B abliterated | 1,015,808 + 32,768 |    983,040 | high                           |         540 / 1,138 |

[December 25 measurements](https://github.com/agentydragon/ducktape/blob/658c68a7c7d/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md) on Wyrm2's two RTX 5090s.
The last column shows short-prompt decode and aggregate throughput over
four requests. The Qwen4 figures come from a single run. Output includes
reasoning. All three packs passed a synthetic tool exchange in isolation.

- **Muse** passed 112K retrieval and replay on one GPU at low effort.
  At 128K, high effort exhausted the 1,024-token reply budget on both
  placements. Select low for short lookups.
- **Nano** passed [four warm 112K histories](https://github.com/agentydragon/ducktape/blob/658c68a7c7d/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md#nano-with-a-larger-context)
  with a 2,048 MiB display reserve. The 512K trials used a raised limit.
- **Abliterated Qwen4** passed [one 985,758-token read](https://github.com/agentydragon/ducktape/blob/658c68a7c7d/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md#smaller-abliterated-option).
  The four concurrent 1M reads used stock Qwen4. We have no corresponding
  concurrency, coding quality or refusal measurements for this variant.

For coding capability, compare [Meta's benchmarks](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B#benchmarks)
and [Mistral's benchmarks](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview#benchmarks).
Their reference models scored 34.9 (Muse), 32.8 (Nano) and 21.2 (stock Qwen4) on Terminal-Bench 4.1.
Local quantization, effort and agent harness can change results.

[Selections](model_selections.py) feed the picker and [sampler](staging.py).
All three use Chat Completions through LiteLLM. Only Qwen uses its top-p and top-k overrides.
[Basalt](../ollama/README.md#basalt) loads one model at a time and drains active
requests before switching. A different model can cost minutes to load and evicts
the previous prefix cache. Group work by model. See the [inference notes](../../docs/inference/README.md#current-state)
for earlier runs and alternative backends.
