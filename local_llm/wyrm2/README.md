# Wyrm2 · two RTX 5090s

## Daily use

Start with **Muse** for coding, **Nano** for faster ingestion with a stock
checkpoint, or **abliterated Qwen4** for multiple long sessions. Use
[Agentplane or OpenCode](../../cluster/cdk8s/agentplane/wyrm2.md).
[Basalt](../../cluster/cdk8s/inference/README.md#basalt) loads one model at a time.
Switching evicts the prompt cache.

| Model                 | Decode tok/s, single / four combined | Cold 1M | Cached +2K | Independent histories demonstrated                                                                                                                                                        |
| --------------------- | -----------------------------------: | ------: | ---------: | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Muse Glimmer 1.5      |                            317 / 632 |   661 s |     2.80 s | [2 × 1M](runs/2026_12_25_models/round4/README.md#two-1m-muse-histories-on-separate-workers) or [4 × 512K](runs/2026_12_25_models/README.md#muse-with-one-worker-per-gpu) on fixed workers |
| Mistral 5 Nano        |                            398 / 688 |   142 s |     1.65 s | [2 × 1M with host restores](runs/2026_12_25_models/round4/README.md#nano-can-resume-two-1m-conversations-with-host-memory)                                                                |
| Qwen4 35B abliterated |                          458 / 1,009 |    24 s |     0.28 s | [4 × 1M warm](runs/2026_12_25_models/round4/README.md#four-million-token-histories-on-abliterated-qwen4)                                                                                  |

[December 25 matched trials](runs/2026_12_25_models/round5/README.md) measured
median short-prompt decode across three samples and time to first streamed
delta on one already loaded model. Output includes reasoning. Muse used one
worker for speeds and low effort for long reads. All passed the dependent tool
chain. The concurrency column comes from separate runs.

**Four Muse slots cannot keep four independent 1M histories in VRAM.**
The 1,048,576-token ceiling applies per request. Each GPU shares its KV pool
between two slots. [Live Agentplane traffic](runs/2026_12_25_models/README.md#live-agentplane-sessions-on-muse)
confirmed cache reuse and a cold read after spillover. The longest observed
Agentplane prompt was 127,454 tokens.

## Experiments

- [Basalt placement](runtimes/basalt.md) and [patched vLLM](runtimes/vllm.md)
- [Storage and staging](storage.md) · [next experiments](TODO.md) · [earlier Wyrm2 deployments](history.md)
- [December 25 run log](runs/2026_12_25_models/README.md) · [all retained runs](runs/) · [model comparisons](../research/README.md)
