# Qwen4-35B-A3B on Wyrm2, 2026-12-15

**Basalt on one RTX 5090 was the most promising alternative.** It read the
million-token prompt in 43.5 seconds, retrieved all three values, and left
the other GPU available. The fork with MTP remains a good default for
Agentplane until we check Basalt on real conversations. QEngine was fast
on two cards, but returned truncated JavaScript as a complete tool call. I would keep it off agent routes
until it handles interrupted calls correctly.

[Per-request measurements](samples.csv) cover synthetic requests only.
The CSV names the fork with grammar disabled `fork-free`, and the Basalt
SSD run without an answer reserve `basalt-zero`. A blank field means the
metric or check did not apply. Retrieval ignores whitespace and lookup
results ignore leading and trailing whitespace. No tool was executed.

## Throughput and latency

These are `local~` measurements of whole configurations. Engines differ in
weight formats, draft models, prompt caching and output controls. The rates
measure generation on a coding task, including thinking. I did
not evaluate finished programs.

| Runtime                     | GPUs | Short tok/s, median (range) | 151K first delta, cold → repeat (s) | 151K total, cold → repeat (s) | 151K repeat tok/s |
| --------------------------- | ---: | --------------------------: | ----------------------------------: | ----------------------------: | ----------------: |
| Tabby fork, EXL3, MTP 3     |    2 |               211 (201–252) |                        16.21 → 0.30 |                  22.46 → 5.23 |               156 |
| Upstream Tabby, EXL3, MTP 3 |    2 |               208 (184–218) |                        23.16 → 0.20 |                  28.66 → 4.51 |               178 |
| Tabby fork, EXL3, DFlash2 7 |    2 |               163 (148–183) |                        15.41 → 0.21 |                  19.75 → 5.62 |               142 |
| QEngine, INT6               |    2 |               478 (466–485) |                         9.30 → 1.13 |                  11.08 → 2.93 |               427 |
| Basalt, NVFP4, auto         |    1 |               454 (448–489) |                         4.13 → 4.20 |                   5.98 → 6.08 |               409 |
| Basalt, NVFP4, no reserve   |    1 |               463 (454–465) |                         4.13 → 4.17 |                   5.70 → 5.80 |               473 |

The repeat extends the last user message. Tabby reused 150,784 of 150,878
tokens and QEngine reused 147,456. Basalt read the full input again.
Upstream Tabby's cold request overlapped high disk contention on the host.
I wouldn't attribute its slower prefill to the absence of the fork patches.

Switching the fork from MTP to DFlash2 cut the median short decode rate
by 22%. It accepted 34–53% of MTP proposals and 15–20% of DFlash2
proposals. The sort requests had no tools, so no grammar was active.

Every request specified high reasoning effort. At the 768-token cap,
14 of 15 Tabby sort requests emitted only reasoning. QEngine forced a
transition after 670 tokens and Basalt after 368 to leave room for an
answer. With Basalt’s automatic reservation disabled (`--answer-room 0`),
all five sort requests ended during reasoning. Short generation still ran
at about 2.2 times the fork's median rate.

### Appending a tool result

On Basalt without the reserve, I sent a 150,989-token lookup request. It
returned the correct call in 4.21 s. I kept the assistant's reasoning and
call in the history and appended a tool result. Basalt reused **151,031 of
151,053 tokens** and returned exactly `Copper-827` in **43 ms**. Editing
the previous turn and appending the next turn gave very different cache
results. This was one uninterrupted session with no intervening requests.

## Retrieval and storage

All five configurations tested on retrieval returned three synthetic values
in order at 151K. Three also got the exact answer at **1,004,870 uncached
input tokens**. Basalt used the automatic reserve for both retrieval tests.

| Run                 | First delta (s) | Total (s) | Output tokens |
| ------------------- | --------------: | --------: | ------------: |
| Tabby fork, DFlash2 |          129.36 |    129.80 |           113 |
| QEngine             |          110.99 |    111.24 |           103 |
| Basalt              |           44.01 |     44.85 |           364 |

The [previous deployed MTP check](../2026_12_14_qwen_sampling/README.md#switching-between-qwen4-and-flash-next-in-tabbyapi)
took 97.44 seconds for prefill. Each retrieval result is one draw with three
markers. This does not measure long-context reasoning quality.

Tabby loaded EXL3 from SSD. QEngine and Basalt took about 304 s and 282 s
respectively to load from HDD. Basalt on SSD was ready in about **41 s**.
Its n-gram table took 5.3 s to load from SSD versus 65.1 s from HDD. The
two runs differed in answer reservation, host load and run order.

Basalt and QEngine kept all routed experts on GPU and the n-gram table in RAM (20.8 GB for QEngine, 10.7 GiB for Basalt).
QEngine used host memory for inter-GPU transfers because peer access was
unavailable. The server containers recorded zero block reads on all short
sorting draws and all 151K repeats. Basalt and QEngine also read zero bytes
on the first 151K sort. This makes storage speed important for switching
models here, with little indication of a disk bottleneck on warm requests. This conclusion
depends on how the model is loaded. Basalt's
[`--ple-io direct` mode](https://github.com/jesdga95/basalt/blob/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af/docs/models/qwen4-35b-a3b.md#L39)
reads n-gram rows from disk. For HDD storage I would keep `--ple-io ram`
and budget the extra 10.7 GiB of host RAM.

## Tool behavior

All six configurations in the speed table, plus the MTP fork with
`constrain_tool_calls` disabled, passed each streamed check once. I assembled
arguments by call index and required a call ID, the expected name and parsed arguments,
`tool_calls` and a complete stream. I supplied a fixed tool result.

- Look up item `AX-618`, then return exactly `Copper-827`.
- Request two parallel lookups for the **strings** `00123` and `true`, in order.
- Put two lines of JavaScript with quotes, a newline and a literal backslash
  escape into a single `exec` argument.

For the cutoff test I required an `exec` call copying 120 lines of
JavaScript. A 256-token cap interrupted it inside the argument.

| Configuration                     | Finish reason | Assembled arguments            |
| --------------------------------- | ------------- | ------------------------------ |
| Fork with grammar, either drafter | `length`      | Partial JSON                   |
| Fork without grammar, MTP         | `length`      | Partial JSON                   |
| Upstream Tabby, MTP               | `tool_calls`  | Invalid JSON                   |
| Basalt                            | `length`      | Partial JSON                   |
| QEngine                           | `tool_calls`  | Valid JSON, incomplete program |

On Basalt without the reserve, both additional draws with `tool_choice`
omitted also ended in `length` with partial JSON. Two earlier automatic
probes queued during the million-token run were interrupted by shutdown
and yielded no result.

The fork's completion checks still mattered with the grammar off. When I
stopped a lookup on `</function>`, the unconstrained fork reported `stop`.
Upstream reported `tool_calls` with invalid JSON. Both reported a complete
call when stopped on the outer `</tool_call>`. These induced failures say
little about the frequency of malformed output in normal conversations.

At the time of the run, Agentplane [checked the finish reason](https://github.com/agentydragon/ducktape/blob/78e195d867/agentplane/sampler/providers/chatcompletions/stream.go#L274-L306)
and [validated the arguments](https://github.com/agentydragon/ducktape/blob/78e195d867/agentplane/sampler/providers/chatcompletions/context.go#L228-L232)
before dispatch. Both a length finish and the upstream invalid JSON became
transient errors. A syntax check cannot detect a shortened program inside
a valid JSON string.

### QEngine truncation

On QEngine I repeated the cutoff twice with `tool_choice` omitted.
One draw queued behind the million-token request and reached the output
limit before calling a tool. The other returned 344
characters of code, an exact prefix ending mid-string on line 13. Only 12
lines were complete. For this call and the required call QEngine logged
`TOOL_PARAM_UNCLOSED` and a length finish. Its HTTP stream said `tool_calls`.

The [Qwen parser](https://github.com/bpx03/QEngine/blob/df5f18d2f4c32adc73c4c0790882c4b6ea7a4cf5/server/app.py#L934-L988)
accepts end of input as a call boundary and keeps the unfinished parameter.
The [streaming endpoint](https://github.com/bpx03/QEngine/blob/df5f18d2f4c32adc73c4c0790882c4b6ea7a4cf5/server/app.py#L4849-L4865)
uses `tool_calls` whenever the parser finds a call. I would require the
provider to preserve the length finish and withhold the entire tool batch
when generation stops inside a call.

## Method

One request at a time on Wyrm2 (two RTX 5090s). I used the servers' local
streaming Chat Completions endpoints directly, with text input, a requested
1,048,576-token window and no external tools connected. Every request set
`reasoning_effort=high`, temperature 1, top-k 20, top-p 0.95 and min-p 0.
Each runtime applied its own chat template, tool parser and defaults for
other fields. No production prefix cache was mounted. The
[earlier Agentplane replay](../2026_12_14_qwen_sampling/README.md#live-qwen4-exl3-replay)
checks a different question.

I measured elapsed time from the request to the first nonempty reasoning,
content or tool delta, then from there to the end of the stream. Decode
rates use (reported completion tokens − 1) divided by that second interval.
Stream batching affects the estimate. The table uses only 768-token outputs for rates.
The sorting task asked for a standard-library Python external merge sort
with bounded file descriptors, atomic output, complexity analysis and ten
tests. I capped it at 768 tokens, including thinking. Most of that time can
be spent reasoning. This measures throughput on the start of an answer.

- **Short** is the median of three draws after tool checks.
- **Long** adds 7,500 numbered rows of synthetic data before the task. The
  first request uses a new inventory. The second appends a sentence asking
  for design decisions. These are single observations.
- **Retrieval** uses rows numbered from zero. A row contains the six-digit
  decimal index, a space, the first 14 hex digits of SHA-256 of the unpadded
  decimal index, and a newline. I replaced rows at 1%, 50% and 94% with
  three labeled values and asked for the exact values in order. The 7,500-row
  check shares most of its prefix with the sort. The 50,000-row version
  changes the first marker's position, so at most a short prefix matches.
- **Storage** uses the change in the server container's Linux cgroup
  `io.stat` read bytes over each request, across all its block devices.
  This excludes model loading and counts reads for code and data together.
  A page-cache hit needs no block read. Startup ran alongside other disk
  activity, so I did not rank servers by load time.

## Builds

- TabbyAPI with ExLlamaV3 1.7.4 in the [same image and EXL3 5.13 bpw
  checkpoint as the deployment](../2026_12_14_qwen_sampling/README.md#switching-between-qwen4-and-flash-next-in-tabbyapi).
  I used [the fork](https://github.com/agentydragon/tabbyAPI/tree/418ca5b61ff5e1cd393fc8bd9208cc3f66959659)
  and [its unmodified upstream base](https://github.com/theroyallab/tabbyAPI/commit/9c601088440e225979cc217473a767878beb024b).
  Both used Q8 KV, 1,056,768 cache tokens, a 22/30 GiB split, 2,048-token
  chunks, host n-gram embeddings and an 8 GiB host prefix cache. MTP used
  three draft tokens. The fork also ran with a separate
  [RadixArk DFlash2](https://huggingface.co/RadixArk/Qwen4-35B-A3B-Dflash2/tree/162f0a55c9d0649a91eaf7d4514df15f6c5c95c8)
  drafter configured for seven.
- [Basalt v0.7.3](https://github.com/jesdga95/basalt/tree/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af)
  with its [NVFP4 pack](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/tree/fde27ca96fb02865c677d689a453ae23e826ddfb),
  GPU 1 alone, NVFP4 KV, built-in DFlash2, and `--ple-io ram`.
- [QEngine 2.3.0](https://github.com/bpx03/QEngine/tree/df5f18d2f4c32adc73c4c0790882c4b6ea7a4cf5)
  on both cards with [INT6 experts and INT8 dense weights](https://huggingface.co/bpx03/Qwen4-35B-A3B-INT6-DenseINT8-QEngine/tree/5381344f217aba6a92bb78e35f27ef30e1932236),
  RadixArk DFlash2 and `FLASH_NGRAM_PIN=1`.
