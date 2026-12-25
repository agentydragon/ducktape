# Basalt on two Wyrm2 GPUs, 2026-12-15

**Try two engines with four slots each.** All eight streams overlapped, and a
single 1,004,870-token prompt still worked. A big prefill delayed short calls
on the same card. This was a synthetic smoke test (`local~`).

## Setup

On the two RTX 5090s, run the [service image](../../../../cluster/cdk8s/inference/basalt-image/Dockerfile)
built locally with [Basalt v0.7.3](https://github.com/jesdga95/basalt/tree/fc721dec25adfb0ea7fb1dcbc2bd05c6508599af)
and the [NVFP4 pack](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/tree/fde27ca96fb02865c677d689a453ae23e826ddfb)
mounted read-only from NVMe. The isolated container had a 52 GiB memory
limit and no swap. Its entrypoint runs `basalt serve` with these arguments.

```sh
/models/Qwen4-35B-A3B-NVFP4.basalt --alias qwen4-35b-a3b-nvfp4-1m \
  --host 0.0.0.0 --port 8080 --allowed-host basalt.ollama.svc \
  --allowed-host basalt.ollama.svc.cluster.local --gpu 0,1 --gpu-mode pool \
  --max-running 4 --resident-budget-gib 2 --max-context 1048576 \
  --kv nvfp4 --ple-io ram --drafter dflash2 --answer-room 0
```

Both engines were ready after 55.6 s according to Basalt. The generated
probe rejected the intermediate `idle, loading` state and accepted the
loaded pair while idle, reading and generating.

## Requests

Stream Chat Completions directly at high effort, temperature 1, top-p 0.95,
top-k 20, min-p 0. Each request had a 768-token output cap.

- Eight 88-token prompts asked for an external merge sort in Python, with
  distinct filenames. Both engines ran slots 1–4. The eight streams overlapped
  for 2.51 s. They returned 6,144 tokens in 5.64 s from launch to last finish
  (1,089 tok/s aggregate). Median per-stream decode after the first token
  was 279 tok/s. All eight hit the cap in reasoning. This measures throughput
  only.
- Eight parallel lookups used different zero-padded item IDs. All eight
  returned a call ID, the exact parsed arguments and a complete tool stream.
  Each received a synthetic result. Six echoed just the value after trimming
  whitespace. The other replies were longer (189 and 23 characters versus 10).
  We retained lengths and exact-match flags, so correctness within those two
  replies is unknown.
- The [inventory check](../2026_12_15_qwen4_engines/README.md#retrieval-and-storage)
  retrieved all three values in 47.46 s. During that prefill we sent eight
  more lookups with distinct values. All eight calls and all eight replies
  matched exactly. Four calls took 0.30–0.32 s to first token and the other
  four took 18.31–18.56 s. No real tools ran.

## Memory and storage

The original engine allocated a 17.28 GiB host copy of experts. Limiting
that to 2 GiB per engine kept all 10,240 experts on each GPU at startup and
the two 10.7 GiB n-gram tables in RAM. Together the engines used 31.8 GiB
of anonymous memory when ready and 32.9 GiB after the run, plus about
2.2 GiB of shared memory. The node retained at least 28 GiB available in
one-second samples. The lowest sampled free VRAM was 1,959 MiB on GPU 0
and 8,498 MiB on GPU 1.

The cgroup recorded zero block reads during the short burst and first lookup
batch, then 1.88 GiB over the million-token request and overlapping lookups.
The two elastic KV pools reported ceilings of 3,666,944 and 3,853,056 cells.
Long prompts compete for memory with other slots and experts on the same
card. Eight concurrent full windows remain untested.
