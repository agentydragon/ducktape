# Rugged · Core Ultra 7 268V

Use `rugged-opencode` for local coding on the Arc iGPU. Start with
**MiniCPM5** for edits. Keep **Qwen4** warm for long conversations.
**Qwen3.5 9B** is the lower-memory fallback with a verified two-turn edit.
The CPU, iGPU and desktop share about 30 GiB of RAM. The router keeps
one model loaded at a time.

## Configured and measured context

The [six configured profiles](runtimes/llama_cpp.md#opencode-model-choices-after-activation)
include space for output. The observations below come from separate
[December 23–25 experiments](runs/2026_12_23_coding/README.md). They describe
specific requests. Prompt lengths vary, and the longest successful read gives a lower bound.

| Profile          | Configured total | Observed behavior                                                                                                                                                                                                                      |
| ---------------- | ---------------: | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| MiniCPM5         |          163,840 | [122,883 input tokens](runs/2026_12_23_coding/README.md#22032216--minicpm5-through-120k) at 13.1 tok/s. Further growth hit memory pressure.                                                                                            |
| Flint 1.1        |          163,840 | [Cached 64K turns](runs/2026_12_23_coding/README.md#0137-onward--flint-with-a-growing-prompt) ran at 16.8–18.5 tok/s. At 80K the rate fell and pressure stopped the next extension.                                                    |
| Qwen4            |          139,264 | [131,115 fresh code tokens](runs/2026_12_23_coding/README.md#04020416--fresh-128k-code-after-clearing-the-slot) took 775 s to first reasoning. Cached additions reached visible text after 5.57 and 7.16 s.                            |
| Muse Glimmer 1.5 |           32,768 | [4.3–5.2K code prompts](runs/2026_12_23_coding/README.md#0830--muse-glimmer-15-on-arc) ran at 4.76–6.37 tok/s. The tool check passed.                                                                                                  |
| Neutrino-2       |           65,536 | [Short code requests](runs/2026_12_23_coding/README.md#0855--neutrino-2-inference-on-arc) ran at 21.07–21.40 tok/s with drafting off. The tool check passed.                                                                           |
| Qwen3.5 9B       |          139,264 | [OpenCode edits](runs/2026_12_23_coding/README.md#15401543--opencode-250) passed independent verification. The [Nix router](runs/2026_12_23_coding/README.md#20062011--qwen35-through-the-nix-router) resumed a 16K history in 3.01 s. |

Generation speed includes reasoning. Muse and Neutrino both used the 160-token
budget without showing code. On [restored 64K histories](runs/2026_12_23_coding/README.md#07110715--sustained-decode-after-restoring-64k),
MiniCPM5 returned visible text on all three turns while Flint used its entire budget for reasoning.

## Operating the laptop

- [Launcher, router and provisioning](runtimes/llama_cpp.md) · [OpenVINO driver investigation](runtimes/openvino.md)
- [Power and memory controls](power.md) · [next experiments](TODO.md) · [October baselines](history.md)
- [NixOS router](../../nix/nixos/hosts/rugged/local_llm_router.nix) · [Home Manager launcher](../../nix/home/hosts/rugged-opencode.nix)

The [December installation check](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/rugged_local_llm.md#december-2325-coding-experiments)
found b13676 and twelve cached artifacts. It ran on battery without generation.
The six-profile configuration and isolated measurements alone do not verify
that every profile served a turn after activation.
