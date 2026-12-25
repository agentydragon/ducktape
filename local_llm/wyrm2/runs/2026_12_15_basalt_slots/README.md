# How many requests should Basalt admit on Wyrm2?

**Start with two engines, four slots each and n-grams in RAM.** All
two-engine layouts kept eight long tool conversations warm in this check.
More slots helped sixteen similar requests start together, but did little
for a short request queued behind a long read. On 2×6 with unrelated
tasks, doubling demand from eight to sixteen added only about 6% throughput
in the bursts without IDs. The best slot count remains open.
Only 2×6 ran the unrelated tasks.

All 663 streams completed. All 250 checks for tool calls, replies and
inventory retrieval matched exactly. No container reported an OOM.

## Unrelated work

On two GPUs with six slots each, each request in a burst had a different
subject and opening. The tasks included programming, writing, planning,
translation and math. Every topic began with a distinct label. I rotated
the subset between bursts and changed the label on subsequent uses of a
topic. The first two bursts at each concurrency had no session ID. The
last used a different `session_id` per request.

| Requests |  No ID, tok/s | With IDs, tok/s | No ID, worst first delta | No ID, GPU split | With IDs, GPU split |
| -------- | ------------: | --------------: | -----------------------: | ---------------: | ------------------: |
| 4        | 1,251 / 1,288 |           1,254 |                   0.11 s |     2 + 2, 2 + 2 |               2 + 2 |
| 8        | 1,881 / 1,873 |           1,817 |                   0.19 s |     4 + 4, 4 + 4 |               4 + 4 |
| 16       | 2,006 / 1,972 |           1,963 |                   2.72 s |     8 + 8, 8 + 8 |               8 + 8 |

This is a scaling check on **one** layout. The mix of tasks and the amount
of speculative decoding accepted can change the rate. The session-ID
column has just one burst per size. All 84 streams reported zero cached input tokens.

## Repeated coding workload

The following comparison used variations of the same merge-sort request.
They shared enough text to affect routing even when Basalt reported zero
cached input. Treat this as a test of scheduling for similar prompts.
Each pair of rates shows both bursts. The wait column is the slowest
first delta across the two sixteen-request bursts. Overlap measures the
time from the last first delta to the first completion, taking the smaller
of the two runs. Negative means at least one request had already finished.

| Engines × slots | Solo tok/s | 8 requests, tok/s | 16 requests, tok/s | Worst wait at 16 | Overlap at 16 |
| --------------- | ---------: | ----------------: | -----------------: | ---------------: | ------------: |
| 2×4             |        483 |     1,955 / 2,053 |      2,024 / 2,008 |           2.40 s |       -0.86 s |
| 2×8             |        460 |     1,517 / 1,408 |      2,801 / 2,690 |           0.35 s |        1.64 s |
| 1×4             |        482 |     1,029 / 1,062 |      1,031 / 1,047 |           6.17 s |       -4.51 s |
| 2×4 direct      |        425 |     1,652 / 1,889 |      1,803 / 1,835 |           2.68 s |       -0.62 s |
| 2×6             |        483 |     1,701 / 1,750 |      2,183 / 2,146 |           2.40 s |       -0.44 s |

All 240 short coding requests reported zero cached input tokens.
At eight requests, 2×4 split work 4 + 4 both times. With 2×8 all eight
went to GPU 0 both times. At sixteen both layouts sent eight to each card.
Basalt v0.7.3 [looks for a matching prefix](https://github.com/jesdga95/basalt/blob/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af/serve/router.py#L35-L50)
and [prefers a matching replica with a free slot](https://github.com/jesdga95/basalt/blob/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af/serve/router.py#L503-L542).
A new session ID bypasses prompt matching. It need not be unique on
every turn. Keep it stable for one conversation.

I repeated a shared opening in four waves per row, without IDs, with an
ID per agent, with the same IDs again, then without IDs. GPU counts are
in that order, GPU 0 first. These requests went directly to Basalt. I did
not test whether LiteLLM passes through this field.

| Layout     | Requests | No IDs, tok/s | With IDs, tok/s | Per-GPU split in order     |
| ---------- | -------: | ------------: | --------------: | -------------------------- |
| 2×4 direct |        4 |     916 / 970 |   1,264 / 1,295 | 4 + 0, 2 + 2, 2 + 2, 4 + 0 |
| 2×6        |        4 | 1,035 / 1,035 |   1,393 / 1,359 | 4 + 0, 2 + 2, 2 + 2, 4 + 0 |
| 2×6        |        8 | 1,655 / 1,583 |   1,803 / 2,057 | 6 + 2, 4 + 4, 4 + 4, 6 + 2 |

## Interleaving long reads with short tool calls

I sent eight lookup requests while Basalt was reading one inventory.
Each cell shows how many started streaming in under a second, then the
slowest first delta. The result column measures the median first delta
when returning a synthetic tool result. Each length ran once per layout.

| Layout     |  151K input |  301K input | Result | Exact calls | Exact replies |
| ---------- | ----------: | ----------: | -----: | ----------: | ------------: |
| 2×4        | 4/8, 4.16 s | 4/8, 8.74 s | 0.07 s |       16/16 |         16/16 |
| 2×8        | 4/8, 4.00 s | 4/8, 8.61 s | 0.06 s |       16/16 |         16/16 |
| 1×4        | 0/8, 4.49 s | 0/8, 9.07 s | 0.52 s |       16/16 |         16/16 |
| 2×4 direct | 4/8, 5.04 s | 5/8, 8.75 s | 0.09 s |       16/16 |         16/16 |
| 2×6        | 4/8, 3.96 s | 4/8, 8.65 s | 0.07 s |       16/16 |         16/16 |

Next I sent eight different 60K inventories concurrently. I waited for
all calls to finish and appended a tool result to each unchanged history.
Times are median first deltas except for the slowest follow-up. A cache
hit here means over 59,000 input tokens reused.

| Layout     |  Fresh | Follow-up | Slowest follow-up | Cache hits | Exact calls | Exact replies |
| ---------- | -----: | --------: | ----------------: | ---------: | ----------: | ------------: |
| 2×4        | 4.14 s |    0.13 s |            0.14 s |        8/8 |         8/8 |           8/8 |
| 2×8        | 4.20 s |    0.12 s |            0.13 s |        8/8 |         8/8 |           8/8 |
| 1×4        | 7.33 s |    5.62 s |           10.94 s |        1/8 |         8/8 |           8/8 |
| 2×4 direct | 5.34 s |    0.12 s |            0.13 s |        8/8 |         8/8 |           8/8 |
| 2×6        | 4.18 s |    0.12 s |            0.13 s |        8/8 |         8/8 |           8/8 |

## Memory and storage

All sizes are GiB except the per-card VRAM minima in MiB. The interval
ends after the 60K tool turns, before the extra routing or unrelated
workloads. Host RAM is anonymous plus shared memory. The cgroup peak
also includes file cache. Available RAM is the lowest node-wide
`MemAvailable`. The VRAM delta is the largest simultaneous drop in total
free memory from startup. GPU 0 drove the desktop throughout. I did not
add an artificial graphics load.

| Layout     | Ready RAM | Peak RAM | Cgroup peak | Available | VRAM delta | Free VRAM 0 / 1, MiB | Reads after load |
| ---------- | --------: | -------: | ----------: | --------: | ---------: | -------------------: | ---------------: |
| 2×4        |      33.9 |     34.9 |        35.7 |      31.5 |       52.2 |        3,429 / 5,426 |             0.02 |
| 2×8        |      35.5 |     36.6 |        37.2 |      30.2 |       55.0 |        1,667 / 5,190 |             0.02 |
| 1×4        |      17.0 |     17.6 |        18.3 |      49.8 |       26.6 |       30,972 / 4,934 |             0.00 |
| 2×4 direct |      13.5 |     14.7 |        15.1 |      52.8 |       51.9 |        2,713 / 5,718 |             4.75 |
| 2×6        |      34.7 |     35.7 |        36.0 |      31.4 |       52.4 |        2,457 / 5,438 |             0.05 |

The direct run used the same model on the [SSD-backed games volume](https://github.com/agentydragon/ducktape/blob/aede4e751f/nix/nixos/hosts/wyrm2/default.nix#L306-L312).
The guest reports rotational storage on that virtual device. Direct I/O
saved about 20 GiB of host RAM, with more reads and lower decode throughput.
The RAM runs loaded the n-gram table into memory on each engine.

## Method and data

One isolated container at a time on Wyrm2, using the
[service image recipe](../../../../cluster/cdk8s/inference/basalt-image/Dockerfile),
[Basalt v0.7.3](https://github.com/jesdga95/basalt/tree/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af)
and the [NVFP4 pack](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/tree/fde27ca96fb02865c677d689a453ae23e826ddfb).
Each had 52 GiB of host memory, no swap and 8 GiB available in `/dev/shm`.
The single engine used GPU 1. The two-engine setting used
`--gpu 0,1 --gpu-mode pool`. I changed `--max-running` per engine and used
`--ple-io direct` only for the row marked direct.

```sh
basalt serve /models/Qwen4-35B-A3B-NVFP4.basalt --alias qwen4-35b-a3b-nvfp4-1m \
  --gpu 0,1 --gpu-mode pool --max-running 4 --resident-budget-gib 2 \
  --max-context 1048576 --kv nvfp4 --ple-io ram --drafter dflash2 --answer-room 0
```

I ran 2×4, 2×8, 1×4, 2×4 direct and 2×6 in order. I used streamed Chat
Completions, high effort, temperature 1, top-p 0.95, top-k 20 and min-p 0. I warmed up with two simultaneous 128-token requests, then ran three
solo requests capped at 768 tokens and bursts of 8, 16, 16 and 8 at 512
tokens each. Next came the two mixed loads and the eight longer tool
turns, all capped at 768. Only synthetic data was used. No tool executed.
The extra bursts each used a 512-token cap. The per-request limit was
1,048,576 tokens. KV space is shared within each engine. This sweep did
not exercise that limit in every slot.

- [Requests](samples.csv) include prompt, cache and completion token counts.
  First delta includes reasoning, content or a tool call. Solo speed is
  the median decode rate after that delta. Outputs include reasoning.
  This is a performance probe (`local~`). I did not grade the code.
- [Bursts](waves.csv) include wall time, output tokens and overlap.
  Aggregate rate divides all output tokens by elapsed time from release
  of the requests to the final completion. GPU counts come from the
  engine completion logs for the short bursts.
- [Mixed runs](mixed.csv) include cgroup block reads for the whole
  group. A call passed with a complete stream, one ID and the exact
  lookup arguments. The reply had to contain only the expected value
  after trimming whitespace.
- [Memory](memory.csv) uses cgroup samples about every 250 ms, including
  the change in `io.stat` read bytes from near readiness to the end of
  the common sequence. Node RAM and GPU memory were sampled about once a
  second. Short spikes can be missed.
