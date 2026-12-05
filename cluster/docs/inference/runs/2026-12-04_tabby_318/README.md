# Flash-Next EXL3 decode speed on two RTX 5090s

At 261K input tokens with zero prefix-cache hits, 3.18 bpw decoded at
**136.6 tok/s** on wyrm2. The [November cluster check](../2026-11-18_dual_5090_exl3/README.md#live-256k-check-after-rebalancing-the-gpus)
measured **128.0 and 144.8 tok/s** on 2.68 bpw at the same context depth.
All three rates use native decode timing. November used different prompts
and generated 1,024 tokens per request, compared with 512 in December.
The 3.18 result falls within the observed November range.

Select `tabbyapi/oai-chat/qwen3.8-flash-next-exl3-3.18bpw` for 3.18 bpw.
The `-256k` route selects 2.68 bpw.

## December matched prompts

The 2.68 pod measured 35–96 tok/s at 261K before the checkpoint download.
Why it ran slower than in November remains unresolved. The December ratios
therefore give a poor estimate of the speed change from quantization alone.

| Source prefix | 2.68 bpw, tok/s (tasks 1 / 2 / 3) | 3.18 bpw, tok/s (tasks 1 / 2 / 3) | Median, 2.68 → 3.18 |
| ------------- | --------------------------------- | --------------------------------- | ------------------- |
| 32K           | 47.90 / 55.75 / 90.35             | 75.95 / 82.96 / 105.59            | 55.75 → 82.96       |
| 128K          | 43.53 / 42.73 / 80.21             | 171.39 / 89.76 / 120.85           | 43.53 → 120.85      |
| 261K          | 95.52 / 35.29 / 35.50             | 123.85 / 99.29 / 123.62           | 35.50 → 123.62      |

One short Chat Completions request asked for a review and regression test
for a Python mutable-default bug. It used 99 prompt tokens and both models
reached the 512-token cap at temperature zero. Stock decoded at **70.34 tok/s**,
and 3.18 at **111.00 tok/s**.

3.18 was faster on all nine matched text requests. Stock ran first on the
existing pod and 3.18 on its replacement after the download. Both used the
same Tabby and CUDA image digests. Desktop load, file-cache state and the
text each model generated could differ between arms. With one observation
per prompt and checkpoint, these numbers describe the deployed service on
this workload. The run did not score answer quality or language drift.

## Cold prefix and GPU headroom

One additional 3.18 request changed the leading text to prevent prefix reuse.
Tabby reported **261,033 input tokens, zero cached**, and 52.58 s of prefill.
It generated 512 tokens at **136.61 tok/s**, reaching 261,545 total tokens.
During this request, one-second `nvidia-smi` samples showed at least
2,010 MiB and 1,708 MiB free on GPUs 0 and 1 respectively, including
desktop use. Desktop VRAM use can change.

The [staging Job](https://github.com/agentydragon/ducktape/pull/21990)
verified all 24 files before the replacement pod started. Tabby logged
162.7 s to load 3.18 on the first switch, including 123.3 s for warmup.
Switches can dominate time to first output when clients alternate routes.

## Workload

Three source-review completions per checkpoint at each prefix length, in the
order below. Each request went directly to the deployed TabbyAPI on wyrm2,
with the desktop and normal cluster traffic active. The client waited for an
empty job list before each request. Both checkpoints share one generation
slot, a 262,144-token sequence limit, Q8 KV cache, native MTP depth 3 and
an NVMe-backed n-gram table. The serving image used ExLlamaV3 1.6.9
and PyTorch 2.9.0 with CUDA 12.8. The loader budgets in GiB are 22/30 for 2.68
bpw and 26/30 for 3.18 bpw.

Each request to `/v1/completions` used temperature 0 and
`min_tokens = max_tokens = 512`. Output tok/s comes from Tabby's
`usage.completion_tokens_per_sec` and excludes model switching, queueing
and prompt processing. Prefix-cache hits were allowed. The November
[host comparison](../2026-11-18_dual_5090_exl3/README.md) used different
prompts and client-side stream timing. Its separate live 256K check reported
native decode rates, which are the historical reference above.

[Per-request measurements](samples.csv) include prompt hashes, cached tokens,
decode time, and accepted and rejected draft tokens. Each pair matched on
prompt hash and token count. After each timed request, the response model
ID and `GET /v1/model` both matched the requested checkpoint.

### Inputs

At Ducktape commit `e7017d6e8588f1fef952244447333de557d23195`, take regular
`.py` files under `cluster/cdk8s` and `util`, excluding basenames starting
with `test_` and files larger than 32,000 bytes. Sort by full path and
concatenate each as `# {path}\n{contents}\n`. Encode the first 1,500,000
characters with the stock Tabby tokenizer and decode the first 32,000,
128,000 or 261,000 token IDs back to text. Use the same decoded prefixes
for both checkpoints. The exact prompt is `Source files:\n{prefix}\n\n{task}\n\nReview:\n`.

1. Review this Python code for correctness. Give concrete examples from the source and explain fixes.
2. Explain how the components in this source tree fit together. Ground each observation in code.
3. Review the error handling in this code. Identify failure modes and propose focused tests.
