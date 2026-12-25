# Qwen reasoning drift on Wyrm2

December 14, 2026 Pacific. On a 155,727-token Agentplane prefix where
Qwen3.8-Flash-Next previously lost coherence, 3 of 4 unrestricted draws
showed abrupt multilingual word salad. With Qwen's thinking parameters, 0 of
4 did. This is a small, failure-selected replay. It estimates neither
the production incident rate nor the probability of solving the task.

On the same conversation, the [deployed Qwen4 EXL3 replay](#live-qwen4-exl3-replay)
produced 43 distinct continuations. The multilingual detector flagged
none of the 42 nonempty reasoning blocks. I scored those draws
automatically. The Flash-Next comparison above also used manual review.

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
- For the same [two 5090s and checkpoints](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-12-04_tabby_318/README.md),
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

## Choosing a server for Wyrm2

### Tested on this machine

With both Q5 shards staged on the model NVMe, I ran the
[initial GPU router](https://github.com/agentydragon/ducktape/blob/0b2cf81473c68436d434c6e65e5ee9f7abb1b74b/cluster/cdk8s/ollama/gpu_router.py)
in an isolated container with both 5090s and the pod's 48 GiB RAM limit.
It serialized requests through the last streaming chunk. Switching from
stock Flash-Next to Qwen4 took 46.6 s and switching back took 57.8 s,
including a short answer each way. A two-turn lookup on Qwen4 returned
the requested arguments and exact tool result. The million-token run
above used the same llama.cpp build and quant directly. Neither run
went through Agentplane.

The initial Qwen4 trial used GGUF. Running both families under TabbyAPI
requires a separate Qwen4 EXL3 checkpoint.
[ExLlamaV3 1.7.0](https://github.com/turboderp-org/exllamav3/releases/tag/v1.7.0)
introduced Qwen4 support. [1.7.4](https://github.com/turboderp-org/exllamav3/releases/tag/v1.7.4)
corrected multi-GPU sparse cache offload. The
[5.13 bpw EXL3 checkpoint](https://huggingface.co/turboderp/Qwen4-35B-A3B-exl3/tree/34fe0e015c89c25f80704ef724f48934e90dca70)
has 42.1 GiB of weight files. About 18 GiB remained on the NVMe after
staging Q5, so I used a scratch HDD for the EXL3 test.

I rebased the three constrained tool-call commits onto upstream
[9c60108](https://github.com/theroyallab/tabbyAPI/commit/9c601088440e225979cc217473a767878beb024b).
The [v4 branch](https://github.com/agentydragon/tabbyAPI/tree/418ca5b61ff5e1cd393fc8bd9208cc3f66959659)
ran with upstream's Linux amd64 CUDA 12 image
`ghcr.io/theroyallab/tabbyapi@sha256:bcfbac0187f251985230c0c5530223e6d9db46bbfb5c0a03e3a172a33fc181f3`
and ExLlamaV3 1.7.4. All 582 tests passed, including one interface test
run separately on a Docker bridge. For each checkpoint I set
`TABBY_TEST_MODEL_DIR` to its tokenizer and configuration directory.
Both the stock Flash-Next and Qwen4 tokenizers selected the Qwen3-Coder
parser and passed 146 tool and grammar tests, including EOS masking.
On the GPUs, stock Flash-Next with MTP completed a two-turn lookup and
streamed the string `00123` with its leading zeroes.

### Switching between Qwen4 and Flash-Next in TabbyAPI

The same fork ran Qwen4 EXL3 and stock Flash-Next in sequence on both
5090s with the deployment's 48 GiB host RAM limit. I mounted the two
checkpoints and the Flash-Next template, omitted the startup model, and
selected each checkpoint through Chat Completions. Qwen4 used its native
template. I verified all 27 files against the pinned Hugging Face tree.

- Qwen4 used a 1,048,576-token context, a 1,056,768-token Q8 cache,
  one generation slot, 2,048-token chunks, a 22/30 GiB GPU split and
  three draft tokens from its MTP head. The 19.4 GiB n-gram table lived
  in host RAM. I sent `top_k=20` and `top_p=0.95` on the requests.
- The two-turn lookup returned the expected argument and exact tool
  result. Combining tool constraints and a response grammar gave HTTP
  400 as expected. A streamed required call finished with `tool_calls`,
  one `lookup` argument `{"item":"00123"}` and `[DONE]`. A short arithmetic
  prompt worked with omitted effort, `low` and `xhigh`.
- On the same 50,000-row prompt as above, Qwen4 returned the three
  exact values in order. All 1,004,870 input tokens were uncached.
  Prefill took 97.44 s (10,313 tok/s) and generation took 4.10 s
  (352 tokens at 85.9 tok/s). It accepted 230 of 366 draft tokens.
  The request took 102.92 s end to end with the model already loaded.
  At two-second intervals, the minimum free memory during the request
  was 4,454 MiB on GPU 0 and 14,640 MiB on GPU 1.
- The llama.cpp trial took 204.46 s for prefill and decoded at
  108.1 tok/s. The quant, runtime, MTP and generated lengths differ.
  These single runs establish that the full input fits and retrieval
  worked. They cannot isolate the cause of the speed difference.

The initial Qwen4 load took 299.7 s from a scratch HDD. Switching away
after the long prompt took 73.4 s just to unload Qwen4, including saving
3,927 pages and 33 recurrent checkpoints to the same HDD. The deployment
stores both the weights and the persistent prefix cache on NVMe.

The next request named `qwen38-exl3-268` on the same server. The full
switch including unload, a 63.6 s model load and the first short answer
took 141.32 s. The active profile returned to 262,144 tokens with a
270,336-token Q8 cache. Flash-Next passed the same conflicting-grammar
and streamed `00123` checks.

### All four checkpoints on NVMe

I removed the two trial GGUF shards and verified all 27 EXL3 files
again on NVMe before renaming the staging directory into place.
An isolated server used the unmodified deployment config, the four
read-only NVMe checkpoints and a separate scratch prefix cache.
It listed all four IDs and loaded stock Flash-Next at startup.
I asked for seven times nine after each switch.

| Checkpoint in request order | Context   | Model load, s | Request including switch, s |
| --------------------------- | --------- | ------------- | --------------------------- |
| Flash-Next 2.68 bpw         | 262,144   | 88.8          | 2.57 (already loaded)       |
| Qwen4 5.13 bpw              | 1,048,576 | 64.4          | 69.35                       |
| Flash-Next 3.18 bpw         | 262,144   | 34.3          | 39.08                       |
| Flash-Next 2.50 bpw ablated | 262,144   | 32.6          | 36.45                       |

All four returned 63 with Q8 cache and active MTP. I repeated the
conflicting-grammar and streamed string checks after each of the three
switches. All passed. These requests used short prompts. A large cache
flush, cold files or other GPU activity can change the timings.
The 3.18 bpw variant had just 1,124 and 812 MiB free on GPUs 0 and 1
at the lowest two-second samples during loading and warmup. This run
did not retest full-context Flash-Next generation on the new runtime.
I stopped the isolated server and restored the deployed stock checkpoint.

Use one TabbyAPI service and switch by model ID. This keeps the fork's
tool constraints for both families and avoids another model router.
The test used sequential requests. Concurrent switches can still race
between prompt preparation and generation. The test bypassed Agentplane
and did not exercise compaction near the context limit.

### Live Qwen4 EXL3 replay

After rollout I replayed prefix B directly against the deployed TabbyAPI
pod on Wyrm2. Qwen4-35B-A3B EXL3 5.13 bpw rendered the same conversation
as 154,822 tokens. I used high reasoning effort, temperature 1, top-k 20,
top-p 0.95 and a 1,536-token cap per draw. The other sampling parameters
matched the [card settings](#replay-method). The model was
already loaded. The first draw had zero cached input tokens and the
remaining 42 reused 154,624 tokens each.

In 120.1 s the server generated 13,649 tokens across 43 sequential draws.
All 43 continuations were distinct when comparing reasoning, answer
text, function names and arguments. I excluded generated tool call IDs.

| Finish reason | Nonempty reasoning | Empty reasoning | Draws |
| ------------- | -----------------: | --------------: | ----: |
| `tool_calls`  |                 41 |               1 |    42 |
| `length`      |                  1 |               0 |     1 |
| Total         |                 42 |               1 |    43 |

- **Drift.** The [three-range detector](#replay-method) flagged 0/42
  nonempty reasoning blocks. Their median length was 250 characters.
  The detector missed three failures found by eye in the
  [Flash-Next controls](#flash-next-results).
  I did not review the Qwen4 continuations for fluent digressions.
  One selected prefix and no unrestricted Qwen4 arm give no basis for
  ranking the two models or isolating the effect of quantization.
- **Tools.** I assembled streamed arguments by call index. Of 43 draws,
  37 returned one `exec` call, five returned two and one reached the cap
  without a call. All 47 argument objects parsed as JSON with a string
  `code` field. I did not run or grade the proposed code.

### Live LiteLLM tool check

Before the replay I sent two synthetic streaming requests through LiteLLM
Chat Completions with the Wyrm2 workstation key and the
`tabbyapi/oai-chat/qwen4-35b-a3b-exl3-5.13bpw-1m` route. The first
request switched from stock Flash-Next to Qwen4 and returned one required
`lookup` call with `{"item":"00123"}` in 89.87 s. I passed a synthetic
tool result back with the same call ID. The warm second turn returned
exactly `Copper-827` in 1.17 s with no further calls. Neither check ran
an Agentplane session. After the replay I restored stock Flash-Next and
verified its 262,144-token window, Q8 cache and empty queue.

### Other candidates

These are published results under different conditions. They are useful
for choosing a trial. They do not rank quality or predict Wyrm2 throughput.

- [Basalt](https://github.com/jesdga95/basalt/blob/main/docs/models/qwen4-35b-a3b.md)
  supports both model families and lists a 1M option for Qwen4. On one
  400 W RTX 5090 at 262K configured context, its authors report 313 tok/s
  on conversation prompts with drafting off, 392 with MTP and 445 with
  DFlash 2. Its own model packs and tool constraints need separate checks.
- [QEngine](https://github.com/bpx03/QEngine/blob/main/docs/models/qwen4-35b-a3b.md)
  reports retrieving a marker from 1,040,380 tokens with a 123 s prefill
  and 236 tok/s decode on two RTX 3090s with GPU peer access.
- [Paralon's FP8 vLLM run](https://paraloncloud.com/resources/qwen4-35b-a3b-h200-rtx-5090-vllm-benchmark)
  on two RTX 5090s reached 259 tok/s after 120K input tokens. Its reported
  cache capacity was about 629K tokens on this pair. The longer prompt
  measurements used an H200.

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
