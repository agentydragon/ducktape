# Muse on patched vLLM

A candidate for sustained long-input work. On one RTX 5090 the first delta
for a cold 1M prompt took 340 s versus 661 s on Basalt. A warm restart still
took 79 s versus 28 s on Basalt. Both 512K histories stayed warm.
These tests ran on an isolated server. The daily router still uses Basalt.

- [Patch and launch conditions](../runs/2026_12_25_models/round4/README.md#a-faster-million-token-read)
- [Persistent caches and matched timings](../runs/2026_12_25_models/round5/README.md#persistent-caches-for-muse-on-vllm)
- [Open two-GPU comparison](../TODO.md#can-muse-use-both-rtx-5090s-to-speed-up-a-single-agent)
- [Older Qwen3-Coder memory investigation](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/vllm_history.md) and [VRAM calculations](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/qwen3_coder_vram_analysis.md)
