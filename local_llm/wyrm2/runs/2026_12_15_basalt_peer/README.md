# Qwen4 on Wyrm2 with Basalt peer and pool modes, 2026-12-15

**Use pool for concurrent agents. Peer is faster for one long, fresh input.**
Across two starts, pool generated 1,892 and 1,853 tok/s with eight requests
versus 1,328 and 1,491 for peer. Neither consistently won the solo test.
Peer saved about a second on a fresh 150K prompt and about 17 seconds near
1M. Both reused 151,034 of 151,056 tokens when we appended a tool result.

## First comparison

| Direct streaming check                                  | Peer, 8 slots | Pool, 2 × 4 slots |
| ------------------------------------------------------- | ------------: | ----------------: |
| Solo decode, median of 3 (range), tok/s                 | 340 (321–358) |     452 (427–468) |
| Eight streams, median decode per stream, tok/s          |           181 |               295 |
| Eight streams, aggregate including initial waits, tok/s |         1,328 |             1,892 |
| Wall time for 6,144 output tokens across eight streams  |        4.63 s |            3.25 s |
| First delta, 150,992 fresh input tokens                 |        3.42 s |            4.21 s |
| First delta, cached tool follow-up                      |         59 ms |             44 ms |
| First delta, 1,004,870 fresh input tokens               |       27.58 s |           44.14 s |
| All three values retrieved, total time                  |       27.81 s |           45.14 s |
| Lowest sampled free VRAM on GPU 0 / GPU 1, MiB          |  811 / 14,138 |     1,177 / 9,852 |

Peer cut the wait for a first delta by 38% at 1M tokens. Both replies were
correct. They generated different amounts of reasoning (99 vs 479 total
completion tokens), so compare the first delta for prompt processing.
The peer container recorded zero block reads during the 1M request and
the pool container recorded 1.89 GiB. The [cache sweep](#does-a-larger-host-cache-help-pool)
below checks whether more host RAM closes this gap.

Basalt logged 10,240 expert copies on GPU 1 in peer mode. During both
long prompt reads, GPU 1 processed layers 20–39. The 1M read sent it 25
chunks. During the eight-way coding burst, its utilization read 0% in
all five samples. Pool gave GPU 1 its own requests during that burst.

The eight short tool calls, their eight follow-ups and the separate long
tool turn all matched exactly in both configurations. All coding prompts
hit the token cap. One pooled request started its answer and decoded
faster (471 tok/s). The other 21 across both modes ended in reasoning.
These `local~` checks measure speed and tool handling. Code quality was
not evaluated. Each burst and each long prompt ran once per configuration.
No other request ran during either 1M check in this first comparison.

## Memory on Wyrm2

| Measurement in GiB                                         | Peer, 8 slots | Pool, 2 × 4 slots |
| ---------------------------------------------------------- | ------------: | ----------------: |
| Host RAM when ready                                        |          37.3 |              33.9 |
| Host RAM after the 1M request                              |          38.1 |              34.9 |
| Minimum host RAM available to the node                     |          25.1 |              30.6 |
| Combined VRAM above baseline during the eight-stream burst |          40.1 |              43.2 |
| Combined VRAM above baseline during the 1M request         |          47.0 |              50.4 |
| Free VRAM on GPU 0 / GPU 1 during the 1M request           |  0.79 / 13.81 |      1.15 / 10.03 |

Peer held 17.55 GiB of expert copies in host RAM. Pool held 2 GiB per
engine and two 10.7 GiB n-gram tables. Basalt reported an elastic KV ceiling
of 3,602,944 cells on GPU 0 for peer, and 3,661,568 plus 3,853,056 cells
in separate pools for pool mode. Approaching these ceilings displaces GPU
experts. They are capacity estimates, not measured throughput at saturation.

Host RAM is container `anon + shmem` from `memory.stat`, excluding disk
page cache. Node availability is the minimum `MemAvailable` across the run.
For combined VRAM, take the largest simultaneous drop in total free VRAM
relative to the start of that run. Per-card free VRAM is the sampled
minimum on each card. Measurements include other activity such as the display.

## Does a larger host cache help pool?

**Keep 2 GiB per engine for now.** Extra copies of experts in host RAM
reduced disk reads on the first large prompt. They barely changed the
wait for that prompt and cost 4 to 12 GiB more RAM across the two GPUs.
An isolated read at each budget cannot establish small speed differences.

| Cache per engine | Host RAM ready → after 1M, GiB | Min available on node, GiB | Peak combined VRAM above baseline, GiB | First delta 151K / 1M, s | Block reads at 1M | Eight streams, tok/s |
| ---------------- | -----------------------------: | -------------------------: | -------------------------------------: | -----------------------: | ----------------: | -------------------: |
| 2 GiB            |                    33.9 → 34.9 |                       30.6 |                                   50.4 |             4.21 / 44.14 |          1.89 GiB |                1,892 |
| 4 GiB            |                    37.9 → 39.0 |                       27.4 |                                   50.4 |             4.44 / 44.15 |                 0 |                1,893 |
| 6 GiB            |                    41.9 → 43.0 |                       21.7 |                                   50.5 |             4.29 / 43.57 |                 0 |                1,852 |
| 8 GiB            |                    45.9 → 47.1 |                       17.8 |                                   50.7 |             4.21 / 43.87 |             4 KiB |                1,809 |

I repeated the original pool sequence below in fresh containers, changing
only `--resident-budget-gib` to 6, 8, then 4. Both engines confirmed the
requested allocation on each start. All 57 tool, reply and retrieval checks
in these [three additional runs](cache_samples.csv) matched exactly. The
first large retrieval ends the measurement interval for each row.

Basalt uses space in the GPU expert cache for KV and prompt buffers.
It can [refill borrowed slots from the model file](https://github.com/jesdga95/basalt/blob/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af/src/models/qwen4exp/serve/prompt_read.cpp#L321-L329)
when no other request is decoding. All experts fit on each card at startup.
With 4 GiB, the next two near-million-token prompts after the shorter probes
read **1.41 and 4.26 GiB**. The first zero therefore does not generalize to a
busy server. The cgroup counts storage reads from all sources and does not
tell us how many were expert refills.

## Repeated prompts and concurrency

The solo result changed across starts. Peer moved from 340 to 481 tok/s
and pool from 452 to 462 (medians of three). Pool won both eight-stream
bursts. Those two bursts per mode are too few to estimate a tail latency.

For a single request at a time, the table gives seconds to the first
nonempty delta, **median (min–max), three matched inputs per cell**. All
reported zero cached input. The gap was negligible at 16–18K. Peer was
consistently faster from 60K through 1M in this set.

| Input tokens      |                   Peer |            Pool, 2 GiB |            Pool, 4 GiB |
| ----------------- | ---------------------: | ---------------------: | ---------------------: |
| 16,061–18,402     |    0.452 (0.402–0.457) |    0.453 (0.404–0.466) |    0.592 (0.576–0.798) |
| 60,073–60,870     |    1.173 (1.170–1.217) |    1.535 (1.525–1.541) |    1.564 (1.563–1.645) |
| 150,057–153,698   |    3.201 (3.148–3.232) |    4.070 (4.023–4.137) |    4.162 (4.150–4.193) |
| 999,335–1,029,029 | 27.166 (25.064–27.582) | 44.141 (43.172–47.048) | 44.145 (42.973–47.039) |

I started one fresh server per mode, peer then pool with 2 GiB. Each ran
the same warm-up, solo and eight-stream code prompts as before. I then ran
the following [additional checks](context_samples.csv). Pool with 4 GiB
ran only the length probes, after the retrieval test in the cache sweep.
Its cache history differed. Each CSV names the original two modes `peer`
and `pool`. A numeric suffix on `pool` gives the GiB per engine.

- Each `probe` requested only “OK” with a 16-token cap. The name gives the
  format (0 for hash rows, 1 for validation calls, 2 for log entries),
  target token count and row count. Each input began with a different
  label. For the first three sizes I used all three formats, rotating the
  order. For 1M I used hash rows and validation calls and included the
  original 1,004,870-token retrieval as the third observation. This
  measures first-token latency. Only that retrieval tested correctness.
- I sent eight independent 7,500-row inventories concurrently, each with
  the merge-sort task capped at 768 tokens. Row `j` in session `i` used the
  first 14 hex digits of SHA-256 of the decimal string `i-j`. Once all
  eight streams finished, I repeated them with the same inventory and
  changed the instruction immediately after it, within the user message.
  The CSV calls that second batch `reuse`. No session ID was specified.

| Eight simultaneous prompts | Cached tokens / input | First delta, median (range), s | Total wall time |
| -------------------------- | --------------------: | -----------------------------: | --------------: |
| Peer, fresh                |         0 / 1,205,321 |             29.78 (5.18–29.79) |         35.10 s |
| Peer, edited               |         0 / 1,205,329 |             26.19 (3.21–26.19) |         31.27 s |
| Pool, fresh                |         0 / 1,205,321 |             17.82 (4.16–32.80) |         42.62 s |
| Pool, edited               |         0 / 1,205,329 |             14.75 (4.04–26.79) |         36.11 s |

Both modes reprocessed the entire changed message. That is a different
cache test from appending a tool result to unchanged history, where both
reused nearly all the input. In this batch, pool showed the first token
sooner for the median request, but peer finished the last stream sooner.
The requests arrived together. Their generation phases did not all overlap
in pool mode. These timings include waiting for the other long prompts.

The longer sequence also stressed memory more than the first comparison.
The peaks below span the entire second start, including both waves of eight.
The cgroup peak includes reclaimable file cache. I sampled `anon + shmem`
every 250 ms. No request failed and neither cgroup reported an OOM.

| Second start                                     |         Peer | Pool, 2 GiB |
| ------------------------------------------------ | -----------: | ----------: |
| Peak cgroup memory, GiB                          |         49.7 |        52.0 |
| Highest sampled anonymous and shared memory, GiB |         49.0 |        45.0 |
| Anonymous and shared memory at end, GiB          |         47.7 |        42.6 |
| Minimum available on node, GiB                   |         17.5 |        22.0 |
| Peak combined VRAM above baseline, GiB           |         47.1 |        56.2 |
| Minimum free on GPU 0 / GPU 1, MiB               | 759 / 14,140 | 792 / 2,982 |

Pool reached its cgroup limit during the first eight long requests.
The kernel recorded `memory.events max` increments and reclaimed memory.
The 6 and 8 GiB budgets did not run this longer sequence. A successful
isolated 1M request at those budgets says little about headroom under load.

## Method

On Wyrm2, I ran `peer` first, then `pool`, in separate network-isolated
containers on the same two RTX 5090s. Each used the [Basalt service image
recipe](../../../../cluster/cdk8s/inference/basalt-image/Dockerfile) with
[Basalt v0.7.3](https://github.com/jesdga95/basalt/tree/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af)
and the [Qwen4-35B-A3B NVFP4 pack](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/tree/fde27ca96fb02865c677d689a453ae23e826ddfb)
mounted read-only on NVMe. Both had a 52 GiB host memory limit, no swap and
8 GiB of shared memory available at `/dev/shm`. GPU 0 also drove the display.

Append one row of flags to the common command.

```sh
basalt serve /models/Qwen4-35B-A3B-NVFP4.basalt --alias qwen4-35b-a3b-nvfp4-1m \
  --host 0.0.0.0 --port 8080 --allowed-host basalt.ollama.svc \
  --allowed-host basalt.ollama.svc.cluster.local --gpu 0,1 \
  --max-context 1048576 --kv nvfp4 --ple-io ram --drafter dflash2 --answer-room 0
```

| Layout                           | Extra arguments                                           |
| -------------------------------- | --------------------------------------------------------- |
| One engine with eight slots      | `--gpu-mode peer --max-running 8`                         |
| Two engines with four slots each | `--gpu-mode pool --max-running 4 --resident-budget-gib 2` |

The slot count is per engine. I used the automatic host expert cache for
the single engine. With two engines I kept the 2 GiB per-engine cap to
leave room for two n-gram tables. This compares two deployable configurations.
The follow-up runs used the same image, hardware and sampling settings.

Stream Chat Completions directly, using high reasoning effort, temperature 1,
top-p 0.95, top-k 20 and min-p 0. For the first comparison and cache sweep,
start with one 128-token warm-up per server, then run the following in order. See [per-request data](samples.csv).

1. Ask for an external merge sort in Python three times sequentially, then
   issue eight requests together with different filenames. Cap each at 768
   tokens. Count reasoning in throughput. Measure individual decode rates
   from the first nonempty delta to stream end, excluding its first token.
   For the burst, divide total completion tokens by wall time from launching
   the clients to the last stream finishing, including all initial waits.
2. Send eight simultaneous lookup requests with different zero-padded IDs.
   Check the streamed call ID, function, parsed arguments and finish reason.
   Return a distinct synthetic value per call and check the trimmed reply.
   No tool was executed.
3. Append a lookup to a new 7,500-row inventory, then send the assistant
   message and tool result back. Allow 1,536 tokens per turn.
4. In isolation, ask for three values in a fresh 50,000-row inventory with
   a 768-token cap. Both inventory sizes use the [earlier generator](../2026_12_15_qwen4_engines/README.md#method)
   with different opening text for the shorter inventory to prevent reuse
   across sizes. Check the ordered result ignoring whitespace.

The CSV uses `solo0`–`solo2` for single requests and `sort0`–`sort7` for the
burst. The first delta is the first nonempty reasoning, answer or tool-call
delta. For sequential requests, `read_bytes` is the change in container
cgroup `io.stat` read bytes across all devices. Blank fields are inapplicable.
I sampled GPU utilization and free memory with `nvidia-smi` roughly once per
second. These samples can miss short peaks.
