# Published coding evidence for the fifth window

## Cost of generating a patch

[Capy-flash's agentic benchmark](https://github.com/ValerioDolci/capy-flash/blob/e77ee4aebbdb30a17b763fd6170436d2c28f7582/docs/reports/agentic-bench.md)
has something that short decode tests miss. Its author counted generated
tokens including reasoning on nine C++ and CUDA regressions. Each OpenCode
row below has 27 runs, three per task. The author averages each task's
median count. Scores give partial credit and have wide 95% intervals.

| Checkpoint             |   OpenCode score | No patch | Output tokens/task | pi score | pi tokens/task |
| ---------------------- | ---------------: | -------: | -----------------: | -------: | -------------: |
| Muse Glimmer 1.5 NVFP4 | 0.65 (0.48–0.81) |     0/27 |                27K |     0.62 |            31K |
| Nano MXFP4             | 0.56 (0.38–0.73) |     1/27 |                39K |     0.67 |            46K |
| Stock Qwen4 NVFP4, 1M  | 0.41 (0.19–0.62) |     9/27 |               108K |        — |              — |
| OpenUncensored Qwen4   | 0.35 (0.14–0.58) |    11/27 |                78K |        — |              — |
| yanauto Heretic Qwen4  | 0.34 (0.11–0.59) |    12/27 |                94K |        — |              — |

Muse used about 69% as many output tokens as Nano in OpenCode and 67% in
pi. On a job with that ratio Muse can generate its answer faster even
if Nano decodes up to 1.44 times as fast. Both models were at high
effort. The Qwen4 runs used other defaults and none used our Shockem
weight edit. The two modified Qwens also used a different server setup
from the stock 1M run. Treat these rows as examples of plausible
workloads, especially given the runs that produced no patch.

The author reports tool output per step around 8K characters for Muse and
13.5–14.1K for Nano. Tool volume matters alongside decode. The reported
prompts for Muse reached roughly 164–170K at the median of run maxima.
These are different tokenizers, quantizations, harnesses and server builds.
The absolute task minutes on the author's cards also mix different
parallelism. They do not transfer to Wyrm2.

## What to test

- [L3Digital Muse Heretic NVFP4](https://huggingface.co/L3Digital/Muse-Glimmer-1.5-30B-Heretic-NVFP4-Basalt/blob/762acd38f8354eca533ed634a9222c243ddf0774/README.md)
  reports 164/164 HumanEval and 198/200 GSM8K on both NVFP4 and MXFP8
  versions of the edit. The 0.0436 mean KL and 93.5% top-1 agreement
  measure quantization against the **edited BF16 parent**. They cannot
  establish how much coding quality the edit retained relative to Meta.
  The author also saw only 7/10 successes requesting two calls in one
  reply. Our sequential tool tests ask a different question.
- [Huihui Qwen4 NVFP4](https://huggingface.co/SWAG456/Huihui-Qwen4-35B-A3B-abliterated-Basalt/blob/786a646b06eb71cc5be93eb1edc8c195c57015e1/README.md)
  has the more useful paired comparison. The pack author reports 151/164
  HumanEval+ against 150/164 stock, 83/90 AIME on both and 497/600
  MMLU-Pro against 506/600. The refusal sample is just ten borderline
  prompts. Neither the paired results nor that small sample ranks it
  against our current abliterated model. HumanEval+ and HumanEval have
  different tests. Avoid comparing those raw scores between packs.
- [Nano FITQ2 3.15 bpw](https://huggingface.co/abliter8-ai/Mistral5-Nemochonk-Nano-FITQ2-3.15bpw-BASALT)
  is 42.73 GiB and requires a third-party runtime patch. Its author
  tested CPU expert offload. It would change the runtime and execution
  path together. The [released Basalt build](https://github.com/jesdga95/basalt/releases/tag/v0.11.0)
  supports switching Nano's attention cache between FP8 and INT8 at the
  [same size](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/models/mistral5.md).
  These are cache formats. Both runs keep Mistral's MXFP4 experts.

## What those output lengths would cost on Wyrm2

Apply the [short high-effort medians](README.md#reproduce) to the OpenCode
counts above. As a sensitivity check, add a single fresh 128K or 1M
read from the measured runs. This deliberately holds decode speed fixed
and counts the initial time to first output once. The long Muse prompts
used low effort. No external task was replayed on Wyrm2.

| Length scenario and server                          | Short single tok/s | Generation | With 128K read | With 1M read |
| --------------------------------------------------- | -----------------: | ---------: | -------------: | -----------: |
| Muse 27K on Basalt                                  |                317 |       85 s |          103 s |        747 s |
| Muse 27K on vLLM                                    |                250 |      108 s |          123 s |        448 s |
| Nano 39K on Basalt                                  |                398 |       98 s |          115 s |        240 s |
| Stock Qwen4's 108K at the abliterated route's speed |                458 |      236 s |          239 s |        259 s |

For this output mix on an already loaded server, Basalt Muse's generation
advantage over Nano is about 13 s. A single 128K read consumes only about
1 s of it. A single 512K read costs Muse about 129 s more than Nano.
In contrast, the 1M cold read costs Qwen4 about 119 s less than Nano.
At 458 tok/s Qwen4 could spend roughly 99K output tokens before reaching
Nano's 240 s total. Treat this as a break-even calculation. We lack a
matching published output count for the deployed Qwen4 edit.

These scenarios omit tool latency, time spent reading further additions,
queueing and model switches. Generation also slows in long sessions.
Use the measured per-turn times when those effects dominate. For a
short coding task the harness can change the result as much as the server.
