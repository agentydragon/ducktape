# Local inference on wyrm2

## Basalt

[Agentplane models and budgets](../agentplane/wyrm2.md) · [Wyrm2 measurements](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md) · [Inference history](../../docs/inference/README.md#current-state)

The [server](basalt.py) loads Muse first and serves one checkpoint at a time.
Select a model in Agentplane's central sampler or OpenCode's `atlas-inference`
provider on Wyrm2, rugged, iguana or atlas. LiteLLM route IDs start with
`basalt/oai-chat/`. The remainder is the Basalt alias in the generated
`basalt-config` ConfigMap. No Flux change is needed between requests.

OpenCode and Agentplane both offer Muse, Nano and abliterated Qwen4 with
a 1,048,576-token window including output. After a route change, apply
the [Home Manager configuration](../../../nix/home/modules/atlas-inference.nix)
on OpenCode hosts. Existing sessions pinned to retired IDs need a new
selection or thread. Each host reads its own `atlas-inference-<machine>`
virtual key from SOPS. See [key rotation](../litellm/README.md#rotating-client-supplied-keys).

- Muse uses one INT8 KV worker per 5090 in the same pod. Each worker has
  two slots and a 1,792 MiB VRAM reserve. Keep `max-running` on each model.
  A command-line override of four would give the pool eight slots.

  **Muse cannot keep four independent 1M histories in GPU memory.**
  The 1,048,576-token limit applies per request. Both slots on each GPU
  share one KV pool. At startup on December 25, 2026, Basalt reported
  1,378,480 positions on GPU 0 and 1,577,497 on GPU 1. Each card can hold
  one full history. Under memory pressure, [Basalt can queue work or move KV to RAM](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/running.md#concurrent-requests).
  With fixed worker assignments, Wyrm2 sustained
  [2 × 1M](https://github.com/agentydragon/ducktape/blob/6c85d530b0bb/cluster/docs/inference/runs/2026-12-25_wyrm2_models/round4/README.md#two-1m-muse-histories-on-separate-workers)
  or [4 × 512K](https://github.com/agentydragon/ducktape/blob/6c85d530b0bb/cluster/docs/inference/runs/2026-12-25_wyrm2_models/README.md#muse-with-one-worker-per-gpu)
  across both GPUs.

- Nano uses FP8 KV on GPU 1 with GPU 0 as peer. Leave 2 GiB for the display.
- Abliterated Qwen4 uses NVFP4 weights and KV, MTP, a 10.7 GiB host n-gram
  table and four shared slots. GPU order `1,0` and shares `54,46` gave 20 layers per GPU.

[Basalt's pool](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/configuration/gpus.md#request-pooling)
prefers the worker that served the previous turn. Agentplane's LLM ingress
sets `x-litellm-session-id` from the verified Session. LiteLLM forwards it
and Basalt checks it before built-in headers such as `x-opencode-session-id`.
Direct clients can use `X-Session-ID`. Without an ID, the pool uses prompt
prefixes and load. A full worker can send a conversation to its peer,
which may have to read the history again. These IDs only guide scheduling.

In the [Wyrm2 comparison](https://github.com/agentydragon/ducktape/blob/51693eff39a/cluster/docs/inference/runs/2026-12-25_wyrm2_models/round6/README.md),
four simultaneous 112K reads took up to 28.7 s to first output with fixed
worker assignments versus 57.5 s with a layer split. To check routing after
rollout, send two concurrent requests with the same system prompt and distinct
session IDs. Inspect `/metrics` for both replicas and check cached prompt
tokens on follow-ups with the same IDs. Switching to Nano or Qwen4 drains
both workers and releases their GPUs.

[Basalt's router](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/configuration/models.md)
waits for active requests before switching. Startup checks every pack
and waits for Muse to load. Readiness uses `/health` during swaps so
queued clients retain a Service endpoint. Inspect `/v1/models` for each
alias's status and `/v1/status` for registration errors or an ongoing
switch. If startup fails, check the paths and server logs.

A cold 1M Muse request can spend over ten minutes reading. The public
gateway [cut off a silent stream after 300 seconds](../../docs/inference/runs/2026-12-25_wyrm2_models/README.md#production-verification).
[LiteLLM](../litellm/config.py) sends a keepalive comment every 30 seconds
while waiting for a Basalt stream. Use streaming for large prompts.
A late error can arrive inside a stream that already returned HTTP 200.

[Basalt inference](https://grafana.allegedly.works/d/basalt-inference/basalt-inference)
shows the two GPUs, container working set, queue, throughput, first-token latency,
prefix reuse, draft acceptance and the share of experts in VRAM. Alloy scrapes `/metrics?format=prometheus`
every 15 seconds. The live decode gauge can miss short requests. Use the
five-minute rates for throughput including idle time. Latency and ratio charts
have gaps when there are no observations.

See the [engine comparison](../../docs/inference/runs/2026-12-15_qwen4_engines/README.md)
for tool and context checks.

### Checkpoint storage

Stage Muse, Nano and abliterated Qwen4 before rollout. The pod mounts
these three volumes read-only. We keep the claims for stock Qwen4 and
abliterated Nano unmounted for rollback to the previous router.
Muse and abliterated Qwen4 live on the root filesystem. Keep these
paths out of cache cleanup. To restore a pack, fetch the filename in
[basalt.py](basalt.py) from the pinned revision below, verify the SHA-256,
and give UID 65532 read access to the file and traversal of its mounted directory.

| Host directory                                               | Pinned pack                                                                                                                                         | SHA-256                                                            |
| ------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| `/var/lib/llm-models-ssd/basalt-muse`                        | [Muse](https://huggingface.co/jesdga/Muse-Glimmer-1.5-Basalt/tree/cc9927ff66a17699b784c3840ca2537e61a841d3)                                         | `81e22de281e86879333edc91f5a0b1c9e0bbd98c58f9a6da013921260cab385e` |
| `/games/llm-models/basalt-nano`                              | [Nano](https://huggingface.co/jesdga/Mistral-5-Nano-Basalt/tree/3a5683425369909fd2b9cb48fb8793567c6e156b)                                           | `a4112e8130f4ac34979a4e3b41ef93327786e5cb85a8ccc64d8a25a653fcc200` |
| `/var/cache/agentydragon/llm-models/basalt-nano-abliterated` | [Nano abliterated](https://huggingface.co/samurai-hps/NemoChonk-Nano-95B-A7B-Uncensored-MXFP4-Basalt/tree/69b312ca995061614b5727211a4f8d3ac8fb228c) | `730ca09746d05c22affc0877a7946bef930c34238cb66d5352a9773f0ddea1ed` |
| `/var/lib/llm-models-ssd/basalt-qwen4-abliterated`           | [Qwen4 abliterated](https://huggingface.co/Shockem/Qwen4-35B-A3B-Abliterated-NVFP4-Basalt/tree/7e622c9c3ccd5e838e897199985a0d3db26e3a40)            | `e5c3d61bd74de4585e8071d0e9f3635c4a52c4ec9112439b897c7b2c77455531` |

To restore stock Qwen4 for rollback on Wyrm2, run the following from a Ducktape checkout. It fetches only the NVFP4
pack, license and model card from the
[pinned release](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/tree/fde27ca96fb02865c677d689a453ae23e826ddfb).
The file is 34,384,266,513 bytes. Verify it before publishing the directory.

```bash
set -euo pipefail
root=/games/llm-models
dest=$root/basalt-qwen4-nvfp4
test ! -e "$dest"
stage=$(mktemp -d "$root/.basalt-XXXXXXXX")
pack=Qwen4-35B-A3B-NVFP4.basalt
nixpkgs_revision=$(jq -er '.nodes.nixpkgs.locked.rev' flake.lock)
nix shell "github:NixOS/nixpkgs/$nixpkgs_revision#python3Packages.huggingface-hub" \
  --command hf download jesdga/Qwen4-35B-A3B-Basalt "$pack" LICENSE README.md \
    --revision fde27ca96fb02865c677d689a453ae23e826ddfb --local-dir "$stage"
digest=09bc931b1a7b8e2544fcc2b9d8c567f72e778fd4b4cbad0d7c21f7a74e3d07c0
test "$(nix hash file --type sha256 --base16 "$stage/$pack")" = "$digest"
chmod 755 "$stage"
chmod 644 "$stage/$pack" "$stage/LICENSE" "$stage/README.md"
mv -nT --no-copy "$stage" "$dest"
test ! -e "$stage"
```

## Retained storage

The namespace and Flux Kustomization keep the name `ollama`. The inactive
`models` and `qwen38-iq4` PVCs hold the former registry and SSD shards.
See the [archived provisioning notes](https://github.com/agentydragon/ducktape/blob/3c3c1ffe504/cluster/cdk8s/ollama/README.md#ollama-provisioning)
and [inference history](../../docs/inference/README.md#earlier-wyrm2-deployments).
