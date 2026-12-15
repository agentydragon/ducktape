# Qwen reasoning drift on Wyrm2

December 14, 2026 Pacific. On a 155,727-token Agentplane prefix where
Qwen3.8-Flash-Next previously lost coherence, 3 of 4 unrestricted draws
showed abrupt multilingual word salad. With Qwen's thinking parameters, 0 of
4 did. This is a small, failure-selected replay. It estimates neither
the production incident rate nor the probability of solving the task.

## Request path

The stored Chat Completions profiles omitted sampling parameters. The
running TabbyAPI fork reported no sampler overrides. Its default
`use_generation_config: false` leaves the values in the two checkpoints'
`generation_config.json` unused. On the stock route, two synthetic
requests capped at 13 tokens through the live LiteLLM Chat Completions endpoint
verified that sending `top_k: 20` and `top_p: 0.95` reached Tabby as
request parameters and omitting them left both unset. This check used a
workstation client key and did not run an Agentplane Session.

I repeated that pair after restoring Tabby. A second pair with the
same upstream model via LiteLLM Responses, capped at 17 output tokens,
forwarded only `top_p` in the configured arm. Tabby logged neither option
on the control. Agentplane's `-256k-chat-completions` alias can forward
both parameters on stock when the sampler supplies them. The shorter `-256k` ID in the central sampler
uses Responses. The proxy itself takes the upstream ID ending in `-256k`
on either endpoint.

## Replay method

Three private, previously failed Agentplane Chat Completions prefixes
from the central sampler, all at medium reasoning effort. Restore the
request profile, prefix messages, parent chain in conversation order and
suffix messages. Keep the tools, previous reasoning and tool results.
Send the request to Tabby's streaming Chat Completions endpoint with
the native checkpoint ID and a 1,536-token output cap. Never dispatch
returned tools. Initial prompt counts matched the historical counts.
The examples and generated content stay private. Only aggregate
measurements and per-draw counts are included here.

- A (28,947 tokens) was a code refactor. B (155,727) was a CI investigation.
  Both originally ran on 2.68 bpw. C (58,464) was a documentation search
  originally on 3.18 bpw. The historical C response invented a new task.
- Raw used Tabby's untruncated defaults. Card used
  [Qwen's thinking settings](https://huggingface.co/Qwen/Qwen3.8-Flash-Next)
  with temperature 1, top-k 20, top-p 0.95, min-p 0, presence penalty 0 and
  repetition penalty 1. Only top-k and top-p differed from the defaults.
- Alternate which arm runs first in each pair, starting with raw.
  The client passed a seed per pair, but this version's Chat Completions
  schema does not expose a seed. Treat the samples as unpaired random draws.
- For the same [two 5090s and checkpoints](../2026-12-04_tabby_318/README.md),
  use ExLlamaV3 1.6.9, Q8 KV, one slot and 262,144 context. MTP used depth 3.
  The MTP-off and 3.18 loads skipped startup warmup. The first request
  for each new prefix can include cold prefill.

[Per-request data](samples.csv) counts how many character ranges appear
in each generated reasoning block. Flag three or more of U+4E00–9FA5,
U+0410–044F, U+AC00–D7A3, U+0621–064A, U+3041–30FF, U+05D0–05EA
and U+0900–097F. This proxy misses fluent digressions and single-language
garbage and can flag legitimate multilingual text. A code argument means
the concatenated tool arguments parsed as a JSON object with a string
`code` field. This alone does not establish a useful or safe call.

## Flash-Next results

For B, I reviewed the reasoning for a sustained run of disconnected words
or fragments. A stray foreign word, a short awkward sentence or a wrong
plan alone did not qualify. This was an unblinded review. Counts are
affected draws over total draws. The last two columns use the character
range rule above.

| Prefix | bpw  | MTP | Raw, review | Card, review | Raw, ≥3 ranges | Card, ≥3 ranges |
| ------ | ---- | --- | ----------- | ------------ | -------------- | --------------- |
| B      | 2.68 | on  | 3/4         | 0/4          | 3/4            | 0/4             |
| B      | 2.68 | off | 2/3         | 0/3          | 0/3            | 0/3             |
| B      | 3.18 | on  | 1/4         | 0/4          | 0/4            | 0/4             |
| A      | 2.68 | on  | —           | —            | 0/4            | 0/4             |
| C      | 2.68 | on  | —           | —            | 0/4            | 0/4             |
| C      | 3.18 | on  | —           | —            | 0/2            | 0/2             |

On B the affected raw draws were 2–4 on stock, 1 and 3 without MTP
and 4 on 3.18. Five of the six still emitted a parseable code argument.
On A, one raw and four card draws produced a parseable code argument.
Two raw A draws reached the cap. In C's twelve draws, none mentioned
PostgreSQL, the unrelated task from the original failure. That leaves
the fluent change of topic unexplained.

## What the controls say

- Without MTP, the first raw draw on B lost coherence with zero reported
  cached input tokens. This failure can happen without speculative decoding or
  prefix reuse. Every card draw on B was warm. Comparing warm draws alone
  on stock gives 3/3 raw and 0/4 card.
- As a separate control on 3.18 with MTP, prepend two different run IDs
  to A's system message, then send each variant twice at temperature zero
  with a 128-token cap. Each pair went from 0 to 28,928 cached tokens
  out of 28,956. Both pairs had identical message
  hash prefixes (first 64 bits of SHA-256) after removing generated tool
  call IDs and sorting JSON keys. This
  checks short greedy continuations only. Q8 KV precision stayed fixed.
- Both weight quants failed under raw sampling. With one selected prefix
  and so few draws there is no reliable ranking of the quants. There was
  no full-precision baseline. The lowest-cost intervention is to set both
  request parameters together and keep MTP and prefix caching enabled.

## Separate Qwen4-35B-A3B trial

[Qwen](https://huggingface.co/Qwen/Qwen4-35B-A3B) lists a native
1,048,576-token context. I targeted 524,288 on a single slot to double
the current server's window. [Qwen4 EXL3](https://huggingface.co/turboderp/Qwen4-35B-A3B-exl3)
requires ExLlamaV3 1.7.0. I unloaded idle Tabby weights and ran a
loopback-only llama.cpp server on the same cards.

- [Unsloth UD-Q5_K_XL](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF/tree/3260a77d6f04ad2a5b227b1915b6a1d148140fad/UD-Q5_K_XL),
  43.20 GB total across two SHA-256-verified shards. The 15.36 GB
  per-layer embedding table was mapped on the host. Text only, no MTP.
- llama.cpp build 13258 (`0f8f3d7b9`), image
  `ghcr.io/ggml-org/llama.cpp@sha256:9fc5d9d600536164b454a6594d0444b5264c7fadf97950df5023e78455419f01`.
  With both shards in the same directory, the server arguments were

```sh
-m /weights/Qwen4-35B-A3B-UD-Q5_K_XL-00001-of-00002.gguf \
--host 127.0.0.1 --port 18529 --alias qwen4 \
-ngl all -sm layer -ts 46,54 --fit off --load-mode mmap --lazy-mode off \
-ot per_layer_token_embd=CPU -fa on -ctk q8_0 -ctv q8_0 -c 524288 -np 1 \
--jinja --cache-ram 0 --temp 1.0 --top-p .95 --top-k 20 --min-p 0
```

### Tool and Agentplane checks

The first HDD load took 291 s. It left 12,404 and 12,556 MiB free
according to `nvidia-smi` before the first prompt. The initial tool call
overlapped a sequential read of the second shard to bring the embeddings
into the OS page cache. The first 185-token prompt alone took 45.6 s.
Plan for this cold start when switching backends.

- Qwen4 called the synthetic `lookup` function once with the required
  `item` value. After I returned a synthetic result for that call ID, the
  assistant returned the exact inventory value.
- The server returned HTTP 400 for B's `reasoning_effort=medium`. The
  template accepts `low`, `high` and `xhigh`. A Qwen4 route needs a
  separate effort list. Both replays at high finished with `tool_calls`
  and neither showed sustained word salad. Parsing the concatenated
  argument stream yielded two successive JSON objects with string
  `code` fields on the first draw and one on the second. The capture
  did not preserve call IDs or indices, so it cannot validate parallel
  call assembly.
- Qwen4 rendered B as 154,822 tokens. It processed the cold prompt in
  17.75 s and generated 990 tokens at 169.6 tok/s. On the second draw
  it reused 154,818 tokens and generated 221 tokens at 170.2 tok/s.
  The model, tokenizer, effort, template and runtime changed together.
  These two draws do not establish a quality advantage.

### Synthetic long-context check

For each zero-based row number, print six decimal digits, a space, the
first 14 lowercase hex characters of SHA-256 of the unpadded decimal
number, then a newline. Replace rows at 1%, 50% and 94% with
`Priority ticket A has value cobalt-5426.` and the corresponding B
and C lines (`cedar-1834`, `silver-6239`). Ask for the three values in
order, comma-separated, with no other text. Use a single user message,
no tools, the default reasoning effort and a 768-token output cap.
These are single retrieval checks. Agent tasks require more than locating
three conspicuously marked lines.

| Slot      | Rows   | Prompt    | Cached | Prefill, s | Prefill, tok/s | Output | Decode, tok/s | Correct in order |
| --------- | ------ | --------- | ------ | ---------- | -------------- | ------ | ------------- | ---------------- |
| 524,288   | 21,000 | 422,103   | 0      | 62.79      | 6,723          | 93     | 143.8         | 3/3              |
| 1,048,576 | 50,000 | 1,004,870 | 0      | 204.46     | 4,915          | 107    | 108.1         | 3/3              |

For the second request I restarted the same server with `-c 1048576`
and read the embedding shard sequentially again. With most weights still
in the OS page cache, startup took 23.8 s and the cards had 7,846 and
7,996 MiB free at readiness. Both requests returned all three exact
values in order without extra text. The short outputs make the decode
rates indicative. The million-token prefill cost over three minutes.

For Agentplane, start with a separate Qwen4 route at high effort.
Budget for prompt and output together and check multi-turn reuse and
compaction before advertising the full window. The trial used one
server at a time on the same two GPUs.

After the trial I stopped the temporary server and reloaded
`qwen38-exl3-268` with the deployment defaults. I verified the 262,144
window, Q8 cache, three draft modules, completed warmup, accepted draft
tokens, prefix cache on disk, healthy endpoint and one ready replica.

## DeepSeek feasibility on the same machine

[DeepSeek-V4.1-Flash-1214](https://huggingface.co/deepseek-ai/DeepSeek-V4.1-Flash-1214)
reports 61.1 on Terminal-Bench 4.1, up from 39.2 for 1017. Those are
vendor results for the released models. The runtime and quantization
below have no equivalent agent score.

- [Abyss v1.3.266](https://github.com/zephel01/Abyss/releases/tag/v1.3.266)
  reports 45 tok/s after a 9K prompt on one RTX 5090 with a drafter,
  121 GB host RAM and an 87 GB RAM tier. Its pinned 231 GB IQ1_M includes
  a 110.6 GB SSD-backed Engram table. This is a beta runtime measurement.
- [AtomicChat's current quants](https://huggingface.co/AtomicChat/DeepSeek-V4.1-Flash-1214-GSQ-RCO-GGUF)
  retire that IQ1_M in favor of a 222.88 GB IQ2_XXS with an 84.48 GB
  Q3_K table. The reported 90.06% code top-1 agreement measures next-token
  agreement with the reference. Neither the performance of the older
  pack nor the vendor's task scores can be assumed for this build.
- The workstation had 94 GiB of host RAM, about 65 GiB available even
  after unloading Tabby, and 59 GiB free on `/games`. Even the 84.48 GB
  table alone needs about 79 GiB. The spare space in `/tmp` is on an HDD.
  I deferred the download until there is SSD space and a way to hold
  the active experts within the shared memory budget.
