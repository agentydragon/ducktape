# Qwen4 on Wyrm2 with Basalt peer and pool modes, 2026-12-15

**I would use pool for coding agents and consider peer for long, uncached
inputs.** Pool delivered 42% more tokens per second across eight requests
and 33% more on a single short stream. Peer saved 0.79 s on a fresh
151K-token prompt. Both reused 151,034 of 151,056 input tokens on the next
turn, so that advantage disappeared when we appended the tool result.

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
the pool container recorded 1.89 GiB. The measurements cannot separate
the benefit of spreading the prompt across two GPUs from the cost of the
smaller host cache in pool mode.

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
No other request ran during either 1M check.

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

## Method

On Wyrm2, I ran `peer` first, then `pool`, in separate network-isolated
containers on the same two RTX 5090s. Each used the [Basalt service image
recipe](../../../../cdk8s/ollama/basalt-image/Dockerfile) with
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
The effect of the cache budget alone is unknown.

Stream Chat Completions directly, using high reasoning effort, temperature 1,
top-p 0.95, top-k 20 and min-p 0. After a 128-token warm-up request per
server, run the following in order. See [per-request data](samples.csv).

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
   a 768-token cap. Both inventory sizes use the [earlier generator](../2026-12-15_qwen4_engines/README.md#method)
   with different opening text for the shorter inventory to prevent reuse
   across sizes. Check the ordered result ignoring whitespace.

The CSV uses `solo0`–`solo2` for single requests and `sort0`–`sort7` for the
burst. The first delta is the first nonempty reasoning, answer or tool-call
delta. For sequential requests, `read_bytes` is the change in container
cgroup `io.stat` read bytes across all devices. Blank fields are inapplicable.
I sampled GPU utilization and free memory with `nvidia-smi` roughly once per
second. These samples can miss short peaks.
