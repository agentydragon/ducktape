# Local inference on wyrm2

## Switching between Basalt and TabbyAPI

[WYRM2_BACKEND](backend.py) selects the only GPU Deployment with a replica.
Either choice reserves both 5090s. The inactive Deployment stays at zero,
so it holds no GPU or RAM. Both retain their checkpoints. Ollama stays at
zero independently.

1. Let active generations finish. Check that the target image has a real
   `devel-…` tag in the [Flux pins](../../k8s/ollama/image-pins/kustomization.yaml)
   and every mounted checkpoint is on SSD. Before enabling TabbyAPI,
   [restore the parked 3.18 bpw checkpoint](#tabbyapi-checkpoint-staging).
   The pod mounts all four packs at startup.
2. Set `WYRM2_BACKEND = Backend.BASALT` for the three Basalt models or
   `WYRM2_BACKEND = Backend.TABBYAPI` to restore all four EXL3 routes.
   Run `bb run //cluster/cdk8s:generate_manifests` and include the generated
   changes in the same PR.
3. After merge, Flux scales the Deployments and updates its readiness check,
   Gatus, Agentplane's picker and the Haku preset. Expect downtime while the old
   pod releases its GPU allocation, the new one loads and clients roll out.
   Check `kubectl -n ollama get deployments basalt tabbyapi` and
   `kubectl -n ducktape-flux get kustomization ollama`. Confirm the selected
   model can complete a tool turn through LiteLLM.

LiteLLM keeps separate model IDs, upstreams and key grants across switches.
An inactive backend has no Service endpoints. Its IDs can still appear in
OpenCode and LiteLLM. Select an available model or start a new session when
switching backends. Existing conversations keep their model ID. New Haku
threads use Basalt Muse Glimmer at high effort or Tabby stock Flash-Next at medium.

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
selection or thread.

- Muse runs on GPU 1 with INT8 KV. The pod reserves both GPUs across switches.
- Nano uses FP8 KV on GPU 1 with GPU 0 as peer. Leave 2 GiB for the display.
- Abliterated Qwen4 uses NVFP4 weights and KV, MTP, a 10.7 GiB host n-gram
  table and four shared slots. GPU order `1,0` and shares `54,46` gave 20 layers per GPU.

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

## TabbyAPI

TabbyAPI starts with Qwen3.8 Flash-Next EXL3 2.68 bpw. The same server
can load the 3.18 bpw or abliterated 2.50 bpw Flash-Next checkpoint, or
Qwen4-35B-A3B EXL3 5.13 bpw. Flash-Next uses 262,144 tokens. Qwen4 uses
1,048,576 tokens including generation. All four share one generation slot
and the same two 5090s. TabbyAPI switches checkpoints
by reloading weights from NVMe. Its model-loading lock does not cover the whole
interval between preparing a request and starting its generation, so concurrent
requests for different checkpoints can race with a switch. Matching prompt
prefixes can be restored from the NVMe cache after the switch.

Ducktape builds the [constrained tool-call fork](https://github.com/agentydragon/tabbyAPI/tree/tool-call-correctness-v4)
as a [source image](tabbyapi-image/Dockerfile). An init container copies the pinned source into
`/app`. The serving container uses the upstream parent commit’s CUDA 12 image for Python,
PyTorch and ExLlamaV3. When updating the fork, check its runtime requirements against that image.
The Qwen checkpoints enable constrained sampling when a Chat Completions request supplies tools.

TabbyAPI uses an 8 GiB pinned RAM prefix cache and a 16 GiB persistent NVMe
prefix cache on `/games/tabbyapi-prefix-cache`. Kubernetes requests 20 GiB of
RAM for the pod, including the pinned cache. The NVMe budget is enforced by
TabbyAPI and shared across checkpoints. The cache stores prompt token
IDs and recurrent state from serving traffic. The dedicated local volume
retains those files across pod replacement. Keep its directory accessible
only to the host owner and TabbyAPI's UID 0. See the
[211K-prefix measurements](../../docs/inference/runs/2026-11-19_tabby_prefix_cache/README.md)
and [directory setup](prefix-cache-probe.md#prepare-the-gitops-rollout).

### Qwen4

Send Chat Completions with model `qwen4-exl3-513` through the same
`tabbyapi-model-switching.ollama.svc:5000` Service as Flash-Next.
Qwen4 uses its native template and defaults to high reasoning. It also
accepts `low` and `xhigh`. Agentplane sends top_p 0.95 and top_k 20 per request.
Other clients should supply these values explicitly. Qwen4's 19.4 GiB
n-gram table loads into system RAM.

### Flash-Next

With the original 28/30 GiB loader budgets, a 137K-token prefill ran out of
memory with about 200 MiB free on GPU 0 and 11.3 GiB free on GPU 1. The
warm TabbyAPI process used 29.97 GiB and 20.03 GiB, respectively. Allowing
GPU 0 another 1 GiB for desktop growth and dividing the remaining headroom
evenly gives warm-use targets of 23.9 GiB and 26.1 GiB, or about 6 GiB to
move from GPU 0. The 22/30 GiB loader budgets use that estimate to guide
placement. After rollout, measure warm and peak VRAM on both cards while
completing a cold prompt plus generation near the 256K limit through LiteLLM.
Repeat with a fresh prefix after mixed requests.

Select `tabbyapi/oai-chat/qwen3.8-flash-next-exl3-256k` for 2.68 bpw,
`tabbyapi/oai-chat/qwen3.8-flash-next-exl3-3.18bpw` for 3.18 bpw, or
`tabbyapi/oai-chat/qwen3.8-flash-next-abliterated` for the abliterated checkpoint.
Agentplane offers all three in its Codex and central sampler pickers. Codex uses
LiteLLM's Responses bridge and the central sampler also offers Chat Completions.
Gatus probes the private
`/v1/models` endpoint. LiteLLM handles client authentication.

On wyrm2, rugged, iguana and atlas, Home Manager exposes these routes to OpenCode under the
`atlas-inference` provider, through LiteLLM. For example:

```bash
opencode run --model 'atlas-inference/tabbyapi/oai-chat/qwen3.8-flash-next-exl3-256k#high' 'Inspect this project.'
```

Each machine has its own `atlas-inference-<machine>` virtual key for Basalt
Qwen4 and the three Flash-Next routes. Wyrm2 also has TabbyAPI Qwen4 EXL3.
Flux and each machine read its SOPS Secret. OpenCode reads the decrypted
file at runtime.
For rotation, see the [LiteLLM key procedures](../litellm/README.md#rotating-client-supplied-keys).
The TabbyAPI routes share a generation slot. Switching checkpoints reloads
weights and can disrupt concurrent requests.

The static local volumes mount the [staged checkpoints](#tabbyapi-checkpoint-staging)
on the wyrm2 NVMe read-only. For Flash-Next only, the ConfigMap overlays a chat template that supports
mid-conversation system messages and maps the established `high` effort to
Qwen's `xhigh`.

The initial deployment took 55 seconds to load the model. The first
authenticated request took 37 seconds while the engine compiled kernels.
During that request the health endpoint timed out, and Kubernetes briefly
removed the Service endpoint. TabbyAPI's built-in warmup runs during model
load. The readiness probe also tolerates six consecutive timeouts to cover
remaining first-use compilation. After a restart, watch the initial request
and confirm the Service endpoint stays ready.

Ollama is scaled to zero. Its direct API, embeddings, and other model routes
are offline. To restore Ollama through GitOps, first disable the selected GPU
Deployment and its LiteLLM bindings. Wait for the serving pod to stop.
Then restore the Ollama Deployment to one replica. Its existing claims,
registry, and completed setup Job support that rollback.

### TabbyAPI checkpoint staging

TabbyAPI reads local SSD directories under `/games/llm-models/` on Wyrm2.
While Basalt serves, the 3.18 bpw pack can stay on HDD at
`/mnt/tankshare/llm-models/qwen38-exl3-318` (Atlas
`/tank/share/llm-models/qwen38-exl3-318`). The completed staging Job
does not recheck the directory when TabbyAPI scales up.

To restore, confirm that `findmnt -T /mnt/tankshare` shows the `tankshare`
virtiofs mount, TabbyAPI is at zero replicas, the staging Job is idle
and `/games` has at least 100 GiB available. As root on Wyrm2, take
the [staging lock](stage_tabbyapi_checkpoint.sh), copy to a new directory
on SSD, verify the copy and publish it at the volume path.

```bash
set -euo pipefail
root=/games/llm-models/tabbyapi-checkpoints
model=qwen38-exl3-318
cold=/mnt/tankshare/llm-models
exec 9>"$root/.$model.lock"
flock -n 9
test ! -e "$root/$model" && test ! -L "$root/$model" || exit 1
stage=$(mktemp -d "$root/.$model.restore-XXXXXXXX")
rsync -a --numeric-ids "$cold/$model/" "$stage/"
(cd "$stage" && /run/current-system/sw/bin/sha256sum --check "$cold/$model.sha256")
mv -nT --no-copy -- "$stage" "$root/$model"
test ! -e "$stage"
```

Keep the HDD copy until the restored checkpoint is verified. Avoid symlinks
to the share. The staging script rejects them.

| Directory                     | Use                                                   | Source                                                                                                                                                           |
| ----------------------------- | ----------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `qwen38-exl3-268`             | Serving, 2.68 bpw self-calibrated, 8-bit n-gram table | [turboderp revision `d660113`](https://huggingface.co/turboderp/Qwen3.8-Flash-Next-exl3/tree/d660113325e1eba20e760a9063580139bdbdfc22)                           |
| `qwen38-exl3-250-abliterated` | Serving on demand, 2.50 bpw, 3-bit n-gram table       | [ghost-actual revision `1354024`](https://huggingface.co/ghost-actual/Qwen3.8-Flash-Next-Abliterated-EXL3-2.50bpw/tree/135402464a8d351ca6ecb6969f2a6f4061681a24) |

The initial Flux Job stages [the pinned 3.18-bpw revision](https://huggingface.co/turboderp/Qwen3.8-Flash-Next-exl3/tree/2bfc9dade6be0b5b42e2b381d7a6cc160c1d409c)
under `/games/llm-models/tabbyapi-checkpoints/qwen38-exl3-318`. Its CPU-only Job downloads
the full 106.5 GB snapshot into a resumable staging directory, verifies the upstream checksums,
and renames it before Flux rolls Tabby. Follow the download with
`kubectl -n tabbyapi-checkpoints logs -f job/stage-318-2bfc9dad`.
The candidate uses a 26/30 GiB GPU split to accommodate the larger weights.
A [261K-token cold prefill](../../docs/inference/runs/2026-12-04_tabby_318/README.md#cold-prefix-and-gpu-headroom)
left at least 2,010/1,708 MiB free on GPUs 0/1 at one-second sampling intervals.

The `stage-qwen4-34fe0e01` Job uses the same verification and rename procedure
for the [Qwen4 5.13 bpw snapshot](https://huggingface.co/turboderp/Qwen4-35B-A3B-exl3/tree/34fe0e015c89c25f80704ef724f48934e90dca70)
under `tabbyapi-checkpoints/qwen4-exl3-513`. Allow 43 GiB for a new copy.
On a fork upgrade, check both the TabbyAPI Image workflow and the init
container tag in `cluster/k8s/ollama/image-pins/kustomization.yaml`.
The source image and CUDA runtime have independent pins.

The abliterated model quantizes [OrcaRouter's abliterated BF16 checkpoint](https://huggingface.co/orcarouter/Qwen3.8-Flash-Next-Uncensored).
The ablation is in the model weights. The download includes the MTP weights and
`ngram_embedding.safetensors`. Full-context serving and MTP throughput on the
cluster image still need measurement.

To stage the abliterated model from a Ducktape checkout on `wyrm2`, use the Hugging
Face CLI from the repository's Nixpkgs pin.

```sh
nixpkgs_revision=$(jq -er '.nodes.nixpkgs.locked.rev' flake.lock)
nix shell "github:NixOS/nixpkgs/$nixpkgs_revision#python3Packages.huggingface-hub" \
  --command ionice -c 3 nice -n 10 bash cluster/cdk8s/ollama/stage_tabbyapi_checkpoint.sh
```

The wrapper uses `hf download` to resume partial downloads and `hf cache verify`
to check the pinned snapshot before renaming the staging directory. Hugging Face
locks individual files. The wrapper holds a separate lock through the rename so
overlapping runs can safely share the staging directory. Rerunning the wrapper
verifies the existing checkpoint. The pinned CLI reports its own `.cache/huggingface/`
resume metadata as extra files. To restore the serving checkpoint onto a replacement
disk, stage its pinned snapshot with the n-gram table and verify its weight hashes
before starting TabbyAPI.
See [the declarative-staging TODO](TODO.md).

## Ollama provisioning

`app.py` renders `setup-gpt-oss-v2.sh.j2` using the source declarations in
`model_catalog/ollama.py` and packages the result as `setup-gpt-oss-v2.sh`.
Those declarations also feed LiteLLM routing; provisioning does not depend on
LiteLLM's route roster. Other ConfigMap inputs beside `app.py` are
`link-ssd-models.sh` and the two shard manifests (`gpt-oss-scripts`), and the nginx
bearer proxy's configuration (`auth-proxy`). `qwen38-chat-template.jinja` is
not deployed; it is the derivation input below.

## Deferred provisioning cleanup

TODO([#9233](https://github.com/agentydragon/ducktape/issues/9233)): keep the current
shell/Jinja executor for now. Revisit these options separately from the roster work:

- A small one-shot image using the [official Python client](https://github.com/ollama/ollama-python):
  reuse its create/pull calls and typed progress instead of writing HTTP/JSON parsing.
  Generate configuration data, not executable source; check terminal success explicitly.
- An [operator for an existing Ollama server](https://github.com/dmk/ollama-operator),
  later: verify custom model/alias support and retention before adopting its pull/delete
  lifecycle. Broader serving operators are a separate deployment decision.
- [Ollama Helm](https://github.com/otwld/ollama-helm) supports declarative pull/create,
  but uses templated shell in a serving-container startup hook. NixOS and Terraform
  partial alternatives, plus the source-inspection findings, are recorded in the issue.

No replacement is selected. Any image/Job change needs an explicit version/rerun plan
for the immutable setup Job and the shared-volume constraint described below; no
incidental provisioning, pruning, storage changes or consumer reactivation.

## Direct bearer token

ESO's `Password` generator creates `ollama/ollama-direct-token`, retained and not
periodically rotated (`refreshInterval: 8760h`). Reflector copies it to
`claude-sandbox`. Nginx reads it from an environment variable, so Reloader restarts
Ollama when it changes; the Deployment uses `Recreate`, so a rotation interrupts
service. Clients that cached the previous token must fetch the new value from
`claude-sandbox/ollama-direct-token:token`.

## SSD weights alongside HDD models

The `models` PVC (`piraeus-hdd-local`) is Ollama's writable `/models` registry.
`qwen38-iq4` (`piraeus-ssd-local`) holds the `UD-IQ4_XS` directory, mounted read-only
at `/ssd-models`. Both are strict-local claims on wyrm2's Piraeus pools, which pins
the consumers to wyrm2; the startup file checks make a missing model fail rather than
serve an empty directory.

The init container links digest-named blobs in `/models/blobs` to the three original
SSD shards and the derived template shard. `qwen38-ssd-shards.tsv` pins the original
SHA256 digests and lengths from the
[verified download recipe](../../docs/inference/runs/2026-09-26_qwen38_capacity/README.md).
Startup checks lengths, not hashes, and refuses to replace an existing file or a
different link. The setup Job registers `qwen3.8-flash-next-iq4xs:latest` through
`/api/create` without copying the weights. Ollama 0.34.4 calls `chtimes` on imported
blobs, so registration fails against the serving API's read-only mount: the Job runs
its own loopback-only Ollama API as a native sidecar, with the same HDD registry and a
writable mount of only the IQ4 directory, no GPUs and no inference. Kubernetes stops
the sidecar when setup finishes. Small manifests and other models stay on HDD; Ollama
has one model root, so this is filesystem-managed placement, not a native per-model
storage tier.

The setup Job and the serving Pod both mount `models` on wyrm2. If the Job's Pod
cannot mount it beside the serving Pod (the retired `lvm-proxmox-hdd` claim refused
with `verifyMount: device already mounted`), pause the serving Deployment through
GitOps, wait for the Job to complete, then restore one serving replica.
The completed Job has no TTL: Flux keeps it until the Job's version is bumped, which
is also how to rerun registration. It opts out of Reloader, which would delete its
running Pod on a scripts ConfigMap update.

`OLLAMA_NOPRUNE=true` keeps startup garbage collection from unlinking the external
blobs before registration, so unused blobs need deliberate cleanup; do not remove SSD
files while a manifest references them.

## GPU placement

One loaded model and one inference slot avoid concurrent KV-cache growth.
`LLAMA_ARG_FIT_TARGET=4096,2048` leaves runtime allocation room on both GPUs plus
desktop headroom; 2/0 GiB passed short requests but hit CUDA OOM on GPU1 during a
145K-token prompt at 256K context. These are placement targets, not exclusive
reservations, and differ from the host experiments' 8/2 GiB: record actual placement
and headroom when comparing throughput. Vulkan discovery is off and CUDA uses PCI bus
order. Startup logs sort GPUs by free memory and do not establish runner order; inspect
the runner's `CUDA_VISIBLE_DEVICES` and physical GPU headroom after loading. Stop
exclusive host experiments before resuming this Deployment. Serving acceptance,
throughput and tool-call results:
[2026-09-27 run](../../docs/inference/runs/2026-09-27_ollama_ssd/README.md).

When Ollama serving is restored and the corresponding LiteLLM routes are configured,
the 256K routes can use
`qwen3.8-flash-next-iq4xs-256k:latest`, an alias sharing all weight blobs with
`num_ctx=262144`: Ollama's OpenAI-compatible API ignores native `options.num_ctx`, so
the alias makes the context effective on both wires. A short prompt does not
demonstrate usable long-context quality; inspect the loaded runner's context.

## Claude system reminders in Qwen3.8

Claude Code can send a system reminder after a user message, which the pinned Unsloth
GGUF template rejects. `qwen38-chat-template.jinja` is the model's original
`tokenizer.chat_template` with one branch changed: a later `system` or `developer`
message becomes a ChatML system turn at the same position (Qwen's template already maps
leading developer content into one). `patch_qwen38_template.py` pins the original
template's SHA256.

The 10.9 MB first GGUF shard holds this metadata. Its derived copy lives in
`qwen38-iq4` under `agentplane-midturn/` and must exist **before** the `setup-gpt-oss`
Job runs; the two large weight shards and all source files stay untouched. To
regenerate it, run the patcher against the claim's mount, here `$ssd`:

```bash
bb run //cluster/cdk8s/ollama:derive_qwen38_template -- \
  "$ssd/Qwen3.8-Flash-Next-UD-IQ4_XS-00001-of-00003.gguf" \
  "$PWD/cluster/cdk8s/ollama/qwen38-chat-template.jinja" \
  "$ssd/agentplane-midturn/Qwen3.8-Flash-Next-UD-IQ4_XS-00001-of-00003.gguf" \
  8681e217aad3be934fd9542709bf44123c4b569cb7906c01a2a383ac79c7c05f
```

The patcher verifies the source hash, the exact original template, the sole intended
edit and the derived hash, and refuses to replace a different output. The Job links the
derived shard as a new blob under the original first split filename; the other two
filenames and digests stay fixed. The 256K alias inherits the 128K model's template.
