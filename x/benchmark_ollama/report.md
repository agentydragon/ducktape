# Ollama benchmark summary

Historical runs on `talos-pve-gpu-worker-0`, a VM with two 32 GiB RTX 5090s and
28 GiB RAM. Both used Ollama with `OLLAMA_FLASH_ATTENTION=1` and
`OLLAMA_KV_CACHE_TYPE=q8_0`. Detailed measurements and run-specific caveats are
in [`results_num_ctx_131072.md`](results_num_ctx_131072.md) and
[`results_num_ctx_1048576.md`](results_num_ctx_1048576.md); the benchmark
procedure is in [`benchmark_ollama.py`](benchmark_ollama.py).

At `OLLAMA_NUM_CTX=131072` (2026-02-24), `gpt-oss:20b` decoded at 227.6 ± 33.2
tokens/s (`n=4`), versus 10.4 ± 0.5 tokens/s (`n=3`) for `gpt-oss:120b`.
128k needle-in-a-haystack recall was 1/3 and 0/2, respectively. Requests for
128k used `num_ctx=147712`, above the server cap, so the run notes attribute
early-needle misses to truncation. Sample counts and timings limit comparison.

For the 120b 131072 run, the detailed results list a 91% GPU / 9% CPU split and
GPU0 layers 0–12 plus GPU1 layers 13–24 (25 listed layers); the former summary
reported 34/37 GPU layers. No startup log is checked in to resolve the count,
so the split is left unresolved.

At `OLLAMA_NUM_CTX=1048576` (2026-02-23), the 20b run measured 14,865 tokens/s
at 32k input and 1,055 tokens/s at 64k. Its low-sample NIAH results were
nonmonotone: 0/1 at 32k, 1/1 at 64k, then 0/1 at 128k and 256k. The 120b run
had 7/9 NIAH passes through 256k, with mostly one sample per size. Its result
file suggests excessive KV-cache preallocation as a cause of the 20b regression,
but the run does not establish that cause.
