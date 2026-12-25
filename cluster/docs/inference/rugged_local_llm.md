# Rugged local LLMs

Local inference on `rugged` (Core Ultra 7 268V, 30 GiB RAM shared with the iGPU, Arc
130V/140V iGPU, Lunar Lake NPU), its optional cluster route, and how to run them. The
earlier Ollama speed table contains single-run sanity checks; repeated measurements below
identify their sample counts and limitations. Host config lives in
`nix/nixos/hosts/rugged/` and `nix/home/hosts/rugged-opencode.nix`; hardware debugging in
`nix/debug/rugged/hw/`.

## December 23–25 coding experiments

[December 24 measurements](runs/2026-12-23_rugged_coding/README.md#december-24) record battery runs separately.
For interactive work, start with MiniCPM5. Try Flint for a harder task
with a larger reasoning budget. Keep Qwen3.5 9B as the lower-memory
fallback. Choose once per session to preserve the prompt cache.
The router loads one model at a time.

```bash
rugged-opencode
rugged-opencode mini --model rugged/flint:1.1-40b-a2.5b-ud-iq3_xxs-160k
rugged-opencode mini --model rugged/qwen3.5:9b-q4_K_M-128k
```

At 09:40 PST on December 25, Rugged's installed launcher and b13676
router listed all three presets. The provisioner reported all twelve
artifacts ready from cache. The check ran on battery and loaded no
models. Performance below comes from separate runs. At the time, the launcher
defaulted to Qwen3 4B with 32k context. After activation, the
[six-model picker](#opencode-model-choices-after-activation) defaults to MiniCPM5.

Choose models using the [published coding evaluations](runs/2026-12-23_rugged_coding/README.md#2046--published-coding-evidence).
Muse Glimmer 1.5 leads Qwen4 35B-A3B and MiniCPM5 on the two
shared Artificial Analysis coding benchmarks. Flint 1.1 looks promising
on a different benchmark suite. These scores do not establish quality
with the local weight and KV quantizations. Treat the local
OpenCode examples as individual integration checks.

[Muse Glimmer 1.5 INT4](runs/2026-12-23_rugged_coding/README.md#0830--muse-glimmer-15-on-arc)
fit on Arc at a 32k allocation and passed the direct tool check.
Without drafting, three code requests at 4.3–5.2k input ran at
4.76–6.37 tokens/s. Both additions reused the preceding history
except for one token. Each 160-token budget ended during reasoning.
Keep Qwen4 as the speed baseline. [Neutrino-2](runs/2026-12-23_rugged_coding/README.md#08160823--neutrino-2-on-intel-arc)
passed all 338 selected kernel checks on Arc.
[With drafting off](runs/2026-12-23_rugged_coding/README.md#0855--neutrino-2-inference-on-arc)
it decoded at 21.07–21.40 tokens/s on the same short code workload.
GPU active memory peaked at 8.68 GiB including the desktop with 64k
allocated. It passed the tool check but showed no code in 160 tokens.
The draft head alone reached 24.25–26.61 tokens/s and cut the three
requests from 45.23 to 41.44 s. Adding n-gram matching yielded no
extra proposals. Test at longer contexts before choosing a default.

[Qwen4 35B-A3B UD-IQ3_XXS](runs/2026-12-23_rugged_coding/README.md#01230125--qwen4-resident-experts-and-lazy-embeddings)
reached 21.8 tokens/s on 507 input tokens with the experts on Arc
and the 11.52 GB embedding table read on demand. A 5 GiB expert
cache managed 8.1 tokens/s. The resident run used 17.09 GiB of
active GPU memory including the desktop. At [16k occupied](runs/2026-12-23_rugged_coding/README.md#01320136--qwen4-with-a-larger-expert-cache-and-at-16k)
it ran at 20.9 tokens/s with 1.27 s to first token on a cached +130. Thinking was off.
With [reasoning enabled](runs/2026-12-23_rugged_coding/README.md#0404-onward--qwen4-with-reasoning-at-depth),
the first 129-token follow-up at 16k took 1.24 s to start and 3.91 s
to show text, at 20.9 tokens/s. **Prefer all 42 layers on Arc for
warm requests.** On [matched 96k histories](runs/2026-12-23_rugged_coding/README.md#04360440--matched-qwen4-layer-placement)
it ran at 19.7 tokens/s versus 13.8–14.0 with 37 layers. Appending
a Nix file at 64k took 20.26 s to start reasoning versus 47.76 s.
The 96k and file requests used all 96 sampled tokens for reasoning.
The first 64k request after loading generated more slowly with full
offload. Both placements encountered host memory pressure during
longer runs.
[After checkpoint restores](runs/2026-12-23_rugged_coding/README.md#04400446--qwen4-at-128k-after-restores)
the server reached 131,904 input tokens. Cached additions of 129 and
513 tokens took 1.53 and 3.94 s to first reasoning, 6.00 and 8.27 s
to visible text, at 18.4 and 18.9 tokens/s. This experiment used
synthetic history and a 139,264-position slot.

**Keep the prompt cache warm.** On December 25, [131,115 input tokens of code](runs/2026-12-23_rugged_coding/README.md#04020416--fresh-128k-code-after-clearing-the-slot)
with no cached prefix took 774.82 s to first reasoning (169.23 prompt
tokens/s). The first 96 tokens were all reasoning. With the prefix
cached, additions of 130 and 513 tokens took 1.49 and 3.90 s to start
reasoning, 5.57 and 7.16 s to visible text, at 18.17 and 18.65 tokens/s.
One uninterrupted run completed after [several memory stops](runs/2026-12-23_rugged_coding/README.md#03410402-pst--qwen4-startup-pressure-and-fresh-16k-code).
The GPU used up to 18.28 GiB including the desktop. The same Qwen4
base model [runs on Wyrm2](runs/2026-12-23_rugged_coding/README.md#qwen4-compared-with-wyrm2)
with different quantization and drafting.

Qwen4’s [three-token drafts](runs/2026-12-23_rugged_coding/README.md#05250534--qwen4-drafting-at-16k)
with Q4_0 draft K/V reached **30–31 tokens/s on cached 16k turns**.
Fresh 16k requests finished faster with drafting off (73 s versus
86 s for 96 output tokens). Keep drafting off as the reference for
long sessions. [Memory pressure stopped the first 64k MTP run](runs/2026-12-23_rugged_coding/README.md#06280634--qwen4-64k-attempt-and-pause).
[At 98,304 positions](runs/2026-12-23_rugged_coding/README.md#0656-pst--qwen4-drafting-at-64k-with-a-smaller-allocation),
both 64k runs finished. Drafting cut three cached turns from 40.33 to
30.96 s but added 54 s to the fresh request. It reached 29.73 versus
20.60 tokens/s on the last turn. Both runs spent all 512 tokens on
reasoning. A [repeat with drafting off](runs/2026-12-23_rugged_coding/README.md#07160718--qwen4-reverse-order-first-attempt)
hit the pressure limit during prefill. On [retry](runs/2026-12-23_rugged_coding/README.md#07190732--qwen4-reverse-order-and-ac-loss)
it spent 99.44 s generating 2,048 reasoning tokens without showing code.
[With three-token MTP and a higher pressure cutoff](runs/2026-12-23_rugged_coding/README.md#0838--qwen4-with-a-higher-pressure-cutoff)
the same budget took 74.52 s, again with no visible code. Full memory
PSI reached 38.04%. The slower initial prefill outweighed the savings
on the three cached turns in both comparisons.

[Flint 1.1 UD-IQ3_XXS](runs/2026-12-23_rugged_coding/README.md#22352239--flint-11-on-arc-and-ssd)
fits on Arc with 64k allocated. It generated 29–30 reasoning tokens/s on
short prompts and used about 15 GiB of shared memory for the GPU. A
5 GiB expert cache cut this to about 8 GiB and 9–12 tokens/s. Prefer
resident experts when the desktop has enough free memory. With
[160k allocated](runs/2026-12-23_rugged_coding/README.md#22392249--flint-with-a-160k-allocation)
and 16k occupied, it generated 25.5 tokens/s. [Cached turns](runs/2026-12-23_rugged_coding/README.md#0137-onward--flint-with-a-growing-prompt)
at 64k reached 16.8–18.5 tokens/s. At 80k they ranged from 7.6 to 15.5,
then host memory pressure stopped the next extension. Flint remains
experimental. The 14.58 GB file was verified and cached on December 24.
[PR #27688](https://github.com/agentydragon/ducktape/pull/27688)
added the `flint11-40b-160k` selector with a 32k output budget.
The [router check](runs/2026-12-23_rugged_coding/README.md#01530154--flint-router-check)
used a separate process.

MiniCPM5 15B-A2.5B Q4_K_M is the fastest challenger tested so far.
With all layers on Arc it generated 42.8 tokens/s after a 4k prompt.
At 64k, cached follow-ups ran at 12–20 tokens/s across two runs.
On [restored histories](runs/2026-12-23_rugged_coding/README.md#07110715--sustained-decode-after-restoring-64k),
MiniCPM5 and Flint both reached about 19–20 tokens/s. MiniCPM5 showed
text on all three 512-token turns with reasoning off. Flint used all
three turns for reasoning and missed the reuse target on the last.
[PR #27609](https://github.com/agentydragon/ducktape/pull/27609)
added the experimental `minicpm5-15b-160k` selector.
The 9.12 GB blob was
verified and cached on Rugged at 21:16. The 160k label describes the
allocation. A [growing conversation](runs/2026-12-23_rugged_coding/README.md#22032216--minicpm5-through-120k)
reached 122,883 input tokens at 13.1 tokens/s. At 115k, appending 132
tokens cost 3.48 s to first token and 516 cost 12.49 s. Memory pressure
stopped both attempts to go deeper. Budget about 11 GiB for GPU buffers
in shared memory and allow extra room for other applications.

With thinking off, the Qwen3.5 9B 128k profile completed the frozen OpenCode
coding task in 92 seconds with direct tools. In a separate session it
completed the task and a second CLI change in 129 seconds. Both changes
passed independent verification. At a 16k prompt depth,
a cached follow-up processing 259 tokens took 4.2 seconds to start.
Processing 2,179 tokens took 29 seconds. With batch 512 under the same
power limits, Vulkan b13676 reduced fresh 16k time to first token
from 100–106 to 47–50 seconds in two pairs run in opposite orders.
Keeping empty thinking blocks in chat history also cut one replayed
16k resume from 46 to 2.2 seconds. [PR #27582](https://github.com/agentydragon/ducktape/pull/27582) merged the new server package.
The timings above used the upstream release. In the Nix router,
the same 16k resume reused 16,296 of 16,613 tokens and started in
3.01 seconds with batch 256. [PR #27600](https://github.com/agentydragon/ducktape/pull/27600)
ships that profile change. These measurements used a separate router.
The running service still used the old package at the initial post-merge check.
The December 25 installation check above confirmed b13676.

Ornith 1.5 9B Q4_K_M also passed the two-turn change with thinking
disabled. In a separate long-context check it returned all requested
codes at 16k and 32k but only two of three at 64k and 96k. A memory
pressure stop interrupted the 128k request before an answer. Keep
these results separate from the configured window.
See the [experiment plan](runs/2026-12-23_rugged_coding/PLAN.md) and
[running experiment log](runs/2026-12-23_rugged_coding/README.md)
for test conditions, profile controls and engine comparisons.

## Current scope: local inference and opt-in cluster routes

The local path remains `rugged-opencode` → `127.0.0.1:11436` → llama.cpp on
the iGPU. Background model provisioning and local picker profiles remain
enabled. Cluster access is restored through three LiteLLM routes and the NixOS bearer
proxy on port 18080; the routes are available only to keys that include the
`cheap_experiments_models` lane. On October 14, all three models returned HTTP
200 and `READY` through each of the two deployed LiteLLM replicas. A Qwen3 4B
request through `https://litellm.allegedly.works/v1/chat/completions` also succeeded
with the restricted key. See [cluster verification](#cluster-verification-after-network-recovery)
for timings and scope. Nebula reliability work remains deferred; see the
[partial-connectivity investigation](../../debug/2026-10-14-rugged-nebula-partial-connectivity.md).

## Backends

This table preserves the initial October 13 checks. For measured long-context
capacity, see [Context capacity](#context-capacity); for repeated coding quality
and latency, see [Completed coding cohorts](#completed-coding-cohorts).

| Backend                                   | State (2026-10-13)                                      | Gemma 4 E2B decode | Notes                                                                                                         |
| ----------------------------------------- | ------------------------------------------------------- | -----------------: | ------------------------------------------------------------------------------------------------------------- |
| Ollama 0.40.2, Vulkan on the iGPU         | Running on `127.0.0.1:11436`, model `gemma4:e2b-it-qat` |        12-17 tok/s | Cold load 31 s. Earlier notes measured ~22 tok/s.                                                             |
| LiteRT-LM CLI 0.17.0, Vulkan on the iGPU  | Installed, no server running                            |           26 tok/s | 512-token prefill at 648 tok/s. Earlier notes measured 38-40 tok/s with speculative decoding (not re-tested). |
| LiteRT-LM CLI, CPU                        | Works                                                   |           15 tok/s | Prefill 256 tok/s.                                                                                            |
| OpenVINO GenAI 2026.4.1 on the NPU        | Temporary diagnostic environment, generation verified   |                  - | TinyLlama and Qwen Coder execute; see [NPU](#npu).                                                            |
| llama.cpp OpenVINO on the NPU             | Disabled (`ducktape.localLlm.npu.enable = false`)       |                  - | This service runtime remains unverified.                                                                      |
| llama.cpp Vulkan or SYCL, OpenVINO on GPU | Untested                                                |                  - | IPEX-LLM is dead (archived upstream, Ollama frozen at 0.9.3).                                                 |

## Running the models

### Local llama.cpp router

Rugged serves the OpenAI-compatible API on loopback. The Ollama results
above describe the retired backend.

```bash
curl -s http://127.0.0.1:11436/v1/chat/completions -H 'Content-Type: application/json' \
  -d '{"model":"gemma4:e2b-it-qat","messages":[{"role":"user","content":"hi"}]}'
journalctl -u llama-cpp | grep -E 'prompt eval time|eval time'   # server-side tok/s
```

### LiteRT-LM

The CLI (`.#litert-lm`) has model `gemma4-e2b-it` imported. **Gotcha:** the GPU backend fails
in a plain shell because `libvulkan.so.1` is not on the library path. Point it at a 64-bit
`vulkan-loader` (a 32-bit one fails with `ELFCLASS32`) and the Intel ICD:

```bash
export LD_LIBRARY_PATH=<64-bit vulkan-loader store path>/lib
export VK_ICD_FILENAMES=/run/opengl-driver/share/vulkan/icd.d/intel_icd.x86_64.json
```

The OpenAI-compatible server was exercised on loopback with
`litert-lm serve --host 127.0.0.1 --port 9379 --enable-speculative-decoding=true`.
Three repeated requests returned the expected `read_file(path="main.py")` tool call;
a tool-result follow-up correctly answered `42` for `print(6 * 7)`. These are protocol
probes, not a completed coding-agent task. Requests used model
`gemma4-e2b-it,gpu,32000`, `reasoning_effort: "none"`, temperature zero, and
`max_completion_tokens: 64`. The installed handler reads `max_completion_tokens`,
not `max_tokens`. Exact [requests and responses](runs/2026-10-13_rugged_litert/)
are retained.

[PR #10442](https://github.com/agentydragon/ducktape/pull/10442) adds the dynamically
loaded Vulkan library to the Nix CLI wrapper. Its built executable ran on the GPU
with `LD_LIBRARY_PATH` unset. The built-in benchmark, one warmup followed by three
512-input/128-output runs at 32k context with speculative decoding, reported mean
prefill **151.71 tokens/s**, decode **29.58 tokens/s**, TTFT **3.449 s**, and
initialization **10.913 s**. The CLI reports means without per-run dispersion.
The model file SHA-256 is
`181938105e0eefd105961417e8da75903eacda102c4fce9ce90f50b97139a63c`.

A 2048-input run was interrupted during warmup after 231 s to release the device
for other experiments; it supplies no throughput result. Nix/build preparation
overlapped parts of these initial probes. Do not use that interruption to infer a
model limit or compare the short-prompt mean as a controlled backend benchmark.

### Daily OpenCode and evaluation harness

Run `rugged-opencode` for the standard interface or `rugged-opencode mini`
for the minimal one. The script starts a private OpenCode server with
[`provider.use` policies](https://opencode.ai/docs/policies/#providers)
from `~/.config/opencode/rugged.json`. Only the six local models are
available. MiniCPM5 is the configured default. Pick a model in OpenCode
or pass its full ID to `mini --model` or `run --model`.

Your usual skills, history, credentials, tools and permissions remain
available. Tools retain network access. Plain `opencode` keeps all providers,
including `rugged`. Use plain `opencode serve` to start a server because
`serve` rejects the launcher's `--standalone` flag. Local provider timeouts
are off for long prefill.

```bash
rugged-opencode models
rugged-opencode run "Fix the failing tests, run them, and summarize the change."
rugged-opencode mini --model rugged/qwen4:35b-a3b-ud-iq3_xxs-128k
rugged-opencode run --model rugged/neutrino:2-packed-64k "..."
```

Build the [evaluation launcher](../../../nix/debug/rugged/opencode-eval.nix)
on demand. It uses the same six models under `rugged-offline/`. Home Manager
installs only the daily launcher.

```bash
nix run ~/code/ducktape#rugged-opencode-eval -- run --model rugged-offline/neutrino:2-packed-64k "Fix the failing tests."
```

The launcher uses a disposable HOME and state, cleared
environment and a writable project bind at its original absolute path.
Git uses separate read-only mounts. An in-tree `.git` is still writable
through the project bind. The `local-build` agent permits file and shell
tools and denies delegation and MCP. It uses 20 steps, temperature 0.2
and top-p 0.95. All six models support tools. All except MiniCPM5 replay
reasoning through `reasoning_content`. The launcher connects to port `11436` (override for mock servers:
`RUGGED_OPENCODE_BACKEND_PORT`, eval command only; the daily endpoint is owned by Home Manager).
It keeps host network access; `offline_exec` gives network isolation. Tool discovery needs
permissions alone (wildcard denial, then explicit grants): combining deprecated `agent.tools` with
permissions let a trailing wildcard denial suppress all tools.

### OpenCode model choices after activation

Both launchers use the same [model definitions](../../../nix/home/hosts/rugged-opencode-models.nix).
Context includes the output budget and OpenCode's compaction reserve.
The allocations below can exceed the longest prompt we have tested.

| Daily `--model` ID                           |   Total | Max output | When to use                                       |
| -------------------------------------------- | ------: | ---------: | ------------------------------------------------- |
| `rugged/minicpm5:15b-a2.5b-q4_K_M-160k`      | 163,840 |      8,192 | Default for fast interactive edits                |
| `rugged/flint:1.1-40b-a2.5b-ud-iq3_xxs-160k` | 163,840 |     32,768 | Reasoning with a larger output budget             |
| `rugged/qwen4:35b-a3b-ud-iq3_xxs-128k`       | 139,264 |     16,384 | Long conversations with a warm prompt cache       |
| `rugged/muse-glimmer:1.5-30b-int4-32k`       |  32,768 |      8,192 | Shorter prompts where slow decode is acceptable   |
| `rugged/neutrino:2-packed-64k`               |  65,536 |      8,192 | Packed weights with a 4,096-token thinking budget |
| `rugged/qwen3.5:9b-q4_K_M-128k`              | 139,264 |      4,096 | Lower-memory long-context fallback                |

The router loads one model at a time. Switching models evicts the previous
one. Neutrino-2 uses a [patched Vulkan worker](../../../nix/packages/neutrino2-server.nix)
under the same router. All presets disable speculative decoding.
LiteLLM uses Qwen3 4B and Gemma 4 E4B at 32k and Gemma 4 E2B at 128k.
The former Qwen2.5-Coder 7B, Qwen3 8B,
Gemma 4 E2B 32k and Qwen3.5 0.8B 256k presets are retired. Removing
a preset leaves existing cached blobs on disk.
LiteRT-LM remains a standalone command.

Gemma 128k route: LiteLLM request/stream timeouts are 2400 s and the shared Gateway request and
backend-request ceilings are 2400 s, applying to every authenticated LiteLLM route (clients must
allow over 40 minutes). The 124,005-token smoke took 496 s and emitted 49 tokens at 5.8 tok/s, so
4096 output tokens would need about 706 s after prefill: a 600 s outer cap could not honor the
output budget. Budget only; long-context retrieval and coding quality remain experimental. The
project toolchain must be available locally; the verified task used a frozen Python stdlib suite,
which does not show ducktape's Bazel workflow works offline.

#### Router and model provisioning

Rugged enables `ducktape.localLlm.llamaRouter.enable`. The standard NixOS
`llama-cpp.service` serves requests. Host overrides keep render group
access and Vulkan JIT. All managed weights and projectors live under
`/var/lib/rugged-llm/models/`, outside the Nix store. Both services run as
`ollama` and require the filesystem containing that directory. The router
sees the model store read-only.

The background `rugged-llama-model-provision` service checks the
[manifest](../../../nix/nixos/hosts/rugged/llama_router_artifacts.json)
against `blobs/sha256-<digest>`. It verifies size and SHA-256 for all 12
artifacts (92.35 GB). For the eight downloadable artifacts, a cache miss
runs the pinned `llama download` with retries and resumable files under
`.staging/`. The other four come from `import/`. Verification precedes
an atomic rename into `blobs/` in both cases. A bad local file stays in
`import/` for inspection. Each failure is logged by artifact ID.
The provisioner finishes checking the remaining entries before returning
failure, so a bad cache entry or download cannot block a later import.
The provisioner cannot read home directories and ignores the retired
Ollama caches.

For a fresh install, put the four files below in
`/var/lib/rugged-llm/models/import/` as regular files owned by `ollama`
with mode `0600`. Use temporary names until each copy completes. Run
`sudo systemctl restart rugged-llama-model-provision` to retry immediately.

- `q4-00001-of-00002.gguf` and `q4-00002-of-00002.gguf` are the two
  [Qwen4 UD-IQ3_XXS shards](runs/2026-12-23_rugged_coding/README.md#01230125--qwen4-resident-experts-and-lazy-embeddings).
  The preset uses adjacent numbered links so llama.cpp finds both.
- `muse.gguf` is the [Muse Glimmer 1.5 INT4 checkpoint](runs/2026-12-23_rugged_coding/README.md#0140--muse-glimmer-15).
- `neutrino-2-packed.gguf` is the packed conversion of the
  [Neutrino-2 server weights](runs/2026-12-23_rugged_coding/README.md#0855--neutrino-2-inference-on-arc).
  Follow the linked conversion instructions for the packed model only.
  This preset uses the measured configuration with drafting off.

On the first switch with the December 25 files in `~/.local/share/rugged-llm/`,
`rugged-llama-stage` sees that directory read-only and copies missing inputs
into `import/` before provisioning. It uses copy-on-write where supported.
The unit skips staging when all four blobs exist or the old directory is
absent. Check `journalctl -u rugged-llama-model-provision -b` for all 12
ready entries from the same successful run before retiring the old files.
The router and provisioner no longer need those copies.

- A full cache hit is reverified without network; a cold cache needs network in the background.
  `Type=exec`: activation waits only for process start; failures retry after 5 min, 8 h limit per
  attempt. The router does not depend on provisioning and starts with an empty cache; verified
  files are usable without a restart; a missing model returns HTTP 500 promptly and nothing is
  downloaded. Progress: `journalctl -fu rugged-llama-model-provision`.
- Fixture checks passed for cache reuse/import, fresh download, range resumption, checksum
  rejection, cached models surviving a later HTTP failure, and recovery from an invalid staging
  file. A missing-file smoke returned 500 in 66 ms; an invalid GGUF retried a fresh load (57 ms),
  so failures do not stick. These are provisioning checks, not inference measurements.
- Installed-path validation after the Oct 14 evening activation: `nginx` and `llama-cpp` active,
  all nine artifacts ready, API lists seven profiles, Qwen3 4B returned `READY`. The router uses
  `--offline`; a restart with networking down is untested. An OpenCode edit attempt with Qwen3 4B
  stopped when RAM fell to 6.6 GiB (8 GiB guard): a resource stop, not a quality failure.
  `gemma4-e2b-long-128k-experimental` completed a `read`+`edit` fix (`a - b` to `a + b`) in
  46.0 s on AC (min RAM 11.32 GiB, 4,764-token initial prompt, `truncated = 0`): a tiny tool smoke.
  Nginx returns 401 for missing/wrong bearer tokens; the exact cluster credential from rugged
  returns 200 and seven models.
- Temporary standalone router (llama.cpp 0.6.0, b11429) smokes: Qwen3 4B (32,768 ctx, F16 KV, FA
  off, one slot) did `read_file` and a correct follow-up; llama.cpp logged that object-form
  `tool_choice` has the wrong type and ignored it, so only voluntary calls are shown. Gemma 128k and
  E4B 32k completed the same call/follow-up; Qwen3.5 0.8B (262,144) produced the exact call with
  string-form `tool_choice: required`. Each snapshot showed one loaded model (switching evicts); min
  host available 9.45 GiB, peak router GTT 6.18 GiB, max full PSI avg10 18.05%. Router checks cover
  Qwen3 4B, Gemma 128k, E4B 32k, Qwen3.5 256k; other picker profiles and long inputs are
  unqualified. GPU memory sampling returned zero in one run: not zero usage.

#### Archived isolated task run

Temporary Ollama and the launcher ran inside an outer network namespace (Vulkan, all 37 Qwen3 4B
layers offloaded, public TCP unreachable) on the frozen PR #7910 JSONL-transform task. The first
77 s attempt passed **2/4** verifier tests (literal Unicode output, string-valued `tags`
rejection wrong), despite the model claiming success. Two repairs aimed at the original workspace
path failed as harness errors (the launcher remapped the checkout to `/tmp/offline-workspace`) and
one correct-directory attempt was interrupted (censored). The next continuation took **178.6 s**
and passed **4/4** with test SHA-256 unchanged: a successful isolated repair with test feedback,
not a first-attempt success, and not a sum of 77 s plus 178.6 s. Outputs, snapshots, hashes and
verifier results: [frozen task run](runs/2026-10-13_rugged_coding/smoke_7910/).

### Earlier OpenCode readiness check

Tool calling works against Ollama and Gemma 4 E2B QAT: 3 of 3 raw `/v1/chat/completions`
probes with one tool returned a well-formed `tool_calls` entry, and OpenCode 1.19.0 completed
a read, edit, run task (fix `sum(xs) / (len(xs) + 1)` in a small script, run it) in 6 model
turns, about 97 s. The historical V1 invocation below used a scratch environment with a config that set
`tool_call: true` on the `rugged` provider (`baseURL` `http://127.0.0.1:11436/v1`, model `gemma4:e2b-it-qat`):

```bash
S=$(mktemp -d); mkdir -p $S/home $S/xdg $S/work
# $S/oc.json: provider "rugged" as above, tool_call=true, permission edit/bash=allow, mcp disabled
cd $S/work && env -i PATH="$PATH" HOME=$S/home XDG_DATA_HOME=$S/xdg OPENCODE_CONFIG=$S/oc.json \
  opencode run --pure --format json -m rugged/gemma4:e2b-it-qat "<task>"
```

`--format json` emits one event per step with timestamps and token counts.

**Gotcha: keep `HOME` empty.** With the real `$HOME`, OpenCode loads 61 skills and the first
prompt is about 16k tokens. Ollama reprocesses the whole prompt for this model (no cache
reuse for sliding-window-attention models), so prefill alone takes about 50 s at 500 falling
to 300 tok/s, and the one such run produced no output in 10 minutes (not root-caused). With an
empty `HOME` the first prompt is 6.9k tokens and follow-up turns reuse the cache.

## Other models

Speed and memory on the iGPU at `num_ctx=32768` (single runs; method, prefill table and caveats in
<runs/2026-10-13_rugged_model_speed/README.md>):

| Model                           | `size_vram` | Decode at 0.5k prompt | Decode at 21k prompt |
| ------------------------------- | ----------: | --------------------: | -------------------: |
| `qwen3:4b-instruct-2507-q4_K_M` |     7.0 GiB |            32.1 tok/s |           12.3 tok/s |
| `gemma4:e4b`                    |    unclear¹ |            31.1 tok/s |           17.7 tok/s |
| `qwen2.5-coder:7b`              |     6.1 GiB |            21.0 tok/s |           14.7 tok/s |
| `qwen3:8b`                      |     9.2 GiB |            18.9 tok/s |            9.8 tok/s |

¹ Ollama reports 0.27 GiB for `gemma4:e4b`, which does not match its weights.

- These earlier runs completed prompts up to ~21k tokens with `num_ctx=32768`.
  The later Gemma E2B long-context experiment below is separate.
- Prefill is the cost: 400-600 tok/s at 0.5k falls to 65-90 tok/s at 21k, so a 21k first prompt
  takes 4-6 minutes. Follow-up turns reuse the cache.
- These earlier runs measured speed only; the repeated coding campaign below is separate.

### Context capacity

Distinguish the model's advertised limit, the server's allocation, and an actual
completed prompt. The four Ollama candidates above completed roughly 21k-token
prompts with 32,768 total context allocated. An earlier live service default of 131,072 did not establish that it processed
a full 128k prompt; the current service default is 32,768. Input, chat formatting,
tool definitions, history, and generated output share the context budget.

The OpenCode client path was checked separately from inference in
[PR #10508](https://github.com/agentydragon/ducktape/pull/10508). Through ACP,
both requests captured by a mock backend preserved the exact 487,500-byte
fixture (123,997 tokens under the Gemma tokenizer), including its beginning,
middle, and end. They selected the 131,072-context Gemma alias with a 4,096-token
output limit. This establishes delivery of that fixture through the client;
the mock's synthetic usage counts establish neither total input tokens nor
model execution. In contrast, `opencode run --file` explicitly capped its
initial attachment read at 50 KB and instructed the agent to continue at
line 518. That is a file-reading/paging boundary, not silent server context
truncation; whether the model follows the paging instruction was not tested.

Qwen3-4B-Instruct-2507 declares
[262,144 positions](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507/blob/main/config.json).
Its observed 32k F16 KV allocation is 4608 MiB. Scaling to 128k gives 18 GiB
for F16 KV alone; Ollama's documented
[q8_0 cache reduction](https://docs.ollama.com/faq) suggests roughly 9–10 GiB
with quantization, before weights and other buffers. This is a capacity estimate,
not a successful 128k execution or a quality result. A staged experiment must
check actual cache type, accelerator placement, input counts, truncation, memory,
prefill time, and retrieval before recommending it for agent use.

Gemma 4 E2B is a more promising memory-fit candidate: its cached GGUF metadata
declares 131,072 context, seven full-attention layers, 28 sliding-window layers
with a 512-token window, one KV head, and shared KV layers. Ignoring sharing,
the architecture suggests roughly 1.75 GiB of F16 KV for full-attention layers
at 128k, plus sliding-window storage. Actual runtime allocation must still be
measured. Google's [model card](https://ai.google.dev/gemma/docs/core/model_card_4)
also declares 128k context for E2B and E4B.

The initial [long-context experiment](runs/2026-10-14_rugged_long_context/) successfully
allocated **131,072 context** for E2B with F16 KV and Flash Attention. The runner
reported 768 MiB of KV for three shared full-attention layers, plus 30 MiB for
12 sliding layers. Its sampled resident GTT was **6.92 GiB**; host available
memory remained about 13 GiB. Ollama's `size_vram` substantially underreported
that driver counter.

Allocation did not establish usable 128k inference. The first actual **31,984-token**
prompt failed during prefill: the runner logged progress to 16,384 tokens, then
aborted with Vulkan `ErrorDeviceLost`. At the same timestamp, the kernel recorded
an Intel `xe` GPU job timeout in that runner. Available memory stayed above
12.14 GiB and full memory-pressure stall average was zero; neither an OOM nor the
experiment's memory guard caused the exit. The runner used batch/microbatch 2048. A batch-128 retry passed that point and reached logged progress of 21,888
tokens, then the experiment's global memory-pressure guard stopped it. Local
Bazel build work overlapped that retry; the resulting stall pressure cannot be
attributed to inference alone. No completed 32k or 128k prompt is claimed for
these two attempts. Ollama's `/api/ps` still listed the model after the child died, so that
endpoint alone is not a successful-execution check.

Disabling Flash Attention while retaining F16 KV, batch/microbatch 128, and
131,072 total context allowed both real prompts to complete:

| Native input tokens | Cached tokens | Prefill seconds | Prefill tok/s | Time to first token | Request seconds | Exact retrieval |
| ------------------: | ------------: | --------------: | ------------: | ------------------: | --------------: | --------------: |
|              31,984 |             0 |          61.875 |         516.9 |             66.21 s |           69.22 |             3/3 |
|             124,005 |             0 |         484.679 |         255.8 |            487.67 s |          496.11 |             1/3 |

The 124k request was **not truncated** and generated 49 tokens in 8.450 seconds
(5.80 tokens/s). It recovered the middle code but corrupted the codes near the
beginning and end. Thus **128k allocation and real 124k processing work; reliable
retrieval across that window is not established**. These are single diagnostic
runs with three exact-match probes, not a long-context quality benchmark.
All layers remained on the Vulkan GPU. The 124k run had sampled peak
driver-reported resident GTT of 6,606,012 KiB (6.30 GiB), minimum host available
memory of 11,769,704 KiB (11.22 GiB), and maximum full PSI ten-second average of
11.99%. The completed 32k run peaked at 6,515,024 KiB resident GTT (6.21 GiB).

The successful runs used a revised pressure guard: stop immediately below 8 GiB
available memory, or after nine consecutive two-second samples with full PSI at
least 25%. The earlier single-sample 10% guard also censored one Flash-Attention-off
attempt despite ample available memory. Those attempts remain in the raw record;
they are not model failures or successful completions.

The result is consistent with the Intel Vulkan Flash Attention prefill problem
reported in [llama.cpp #27638](https://github.com/ggml-org/llama.cpp/issues/27638).
That issue describes slow scalar prefill paths and device loss on other Intel
hardware. We have not instrumented rugged's shader selection, so this is a
plausible explanation, not a proven identical internal cause.

Qwen3.5 provides another long-context path. Its [0.8B](https://huggingface.co/Qwen/Qwen3.5-0.8B/blob/main/config.json)
and [4B](https://huggingface.co/Qwen/Qwen3.5-4B/blob/main/config.json) models declare
262,144 positions. The following isolated Ollama 0.40.2 Vulkan runs used Flash
Attention on and an 8 GiB host-available-memory floor. The first three used AC
power; both the native-context 0.8B tiny gates and long request used battery.
A stopped request is a censored attempt, not evidence that the model rejected
the advertised context.

| Model weights | KV type | Allocated context | Native input | Observed result                                                                                                         |
| ------------- | ------- | ----------------: | -----------: | ----------------------------------------------------------------------------------------------------------------------- |
| 4B Q4_K_M     | q8_0    |           196,608 |      149,999 | Accepted; progressed through 56,320 tokens, then the host-memory guard stopped the isolated server.                     |
| 4B Q4_K_M     | q4_0    |           163,840 |      149,999 | Accepted; progressed through 24,832 tokens, then the same guard stopped it. Unrelated local builds overlapped this run. |
| 0.8B Q8_0     | q4_0    |           163,840 |      134,993 | **Completed without truncation; all three exact ledger codes recovered.**                                               |
| 0.8B Q8_0     | q4_0    |           262,144 |      209,992 | Tiny load and API gates passed; long request was operator-censored after 140,544 processed tokens. No answer.           |

The successful 0.8B request used the OpenAI-compatible `/v1/chat/completions`
endpoint with a persisted context alias and batch/microbatch 256. Its
independent tokenizer count was 134,982 content tokens; Ollama reported 134,993
prompt tokens, zero cached tokens, and `truncated = 0`. Prefill took **2,051.59 s
(34.19 minutes, 65.8 tokens/s)**, followed by 50 output tokens in 3.50 s. All
primary layers were on Vulkan. The primary model allocated 540 MiB of q4_0 KV;
its speculative draft allocated another 320 MiB of F16 KV. Sampled peak
driver-reported resident GTT was 3,356,332 KiB (3.20 GiB); minimum host available
memory was 9,661,428 KiB (9.21 GiB). The three-code check establishes that this
single >128 Ki-token request reached the model and returned the marked values;
it is not a coding-quality benchmark. The publisher's
[0.8B model card](https://huggingface.co/Qwen/Qwen3.5-0.8B#benchmark-results)
reports weaker long-context and agent scores than larger Qwen3.5 models under
different, often thinking-mode settings; this local request requested
non-thinking output and returned no reasoning field.

The later native-context run accepted 209,992 prompt tokens through `/v1` but
was canceled after 44 minutes 21 seconds of prefill because its measured tail
rate projected beyond the planned 23:15 UTC stop. It produced no answer, so its
three ledger codes were not scored; `truncated = 0` on the canceled runner slot
does not prove full processing. The 8 GiB memory guard did not fire: sampled
minimum host available memory was 8,697,956 KiB (8.30 GiB). Its primary q4_0
KV allocated 864 MiB, draft F16 KV 512 MiB, and Vulkan compute reservation
161 MiB. It used battery power throughout. This establishes native-context
allocation and partial prefill, not a completed 210k-token request.

F16-KV, Flash-Attention-off 0.8B tiny-load attempts were stopped by the same
8 GiB guard before an answer at both the model's native 262,144 context and a
163,840 context. At 262,144, primary F16 KV allocated 3,072 MiB, draft KV 512
MiB, and the runtime reserved a 3,453 MiB Vulkan compute buffer; sampled host
available memory fell to 5,602,772 KiB. At 163,840, primary KV shrank to 1,920
MiB but the compute reservation remained 3,453 MiB, and available memory fell
to 8,190,240 KiB, just below the 8 GiB floor. All primary layers were on the
GPU in both attempts. Flash Attention and KV type are process-wide Ollama 0.40.2
settings; both differ between the q4_0/Flash-Attention-on and F16/Flash-Attention-off
profiles, so the compute-buffer difference cannot be attributed to KV type alone.
The successful q4_0/Flash-Attention-on run is not qualified on
the existing Gemma F16/Flash-Attention-off service profile.

The tested OpenVINO Qwen pipeline reserves 8192 input tokens plus 2048 response
tokens; its longest completed diagnostic prompt so far was 4538 tokens.

### Repeated speed probes

The [battery run](runs/2026-10-13_rugged_repeated_speed/) uses three varied-prefix
prompts at each size, 32,768 total context, and 256 generated tokens. The short
prompts contain roughly 474–513 tokens; long prompts roughly 3565–3738, depending
on tokenizer. Values below are medians; parentheses give observed decode ranges.
Native Ollama counters supply prefill and decode rates. Total request duration
includes both and is not time to first token.

| Model             | Short prefill tok/s | Short decode tok/s | Long prefill tok/s | Long decode tok/s | Long request seconds |
| ----------------- | ------------------: | -----------------: | -----------------: | ----------------: | -------------------: |
| Qwen3 4B Instruct |               514.3 |   17.1 (15.9–22.1) |              215.5 |   10.5 (7.6–10.8) |                 47.3 |
| Gemma 4 E4B       |               319.0 |   27.4 (20.2–28.2) |              139.8 |  25.1 (18.2–25.9) |                 36.0 |
| Qwen2.5-Coder 7B  |               354.0 |   14.4 (11.6–14.9) |              254.0 |  13.7 (10.1–14.2) |                 34.5 |
| Qwen3 8B          |               114.4 |      5.3 (5.2–5.9) |               79.1 |     4.6 (4.1–6.0) |                108.2 |

Gemma 4 E2B QAT completed only one short battery sample before the phase ended
(12.0 decode tokens/s); it is excluded from the repeated table. The explicitly
contended initial Qwen batch is also excluded. The raw summary includes all
completed samples and their denominators.

The [AC rerun](runs/2026-10-14_rugged_ac_speed/) completed all five models with
the same protocol, three repetitions per cell:

| Model             | Short prefill tok/s | Short decode tok/s | Long prefill tok/s | Long decode tok/s | Long request seconds |
| ----------------- | ------------------: | -----------------: | -----------------: | ----------------: | -------------------: |
| Qwen3 4B Instruct |               612.6 |    11.9 (9.4–14.1) |              289.6 |     8.4 (8.1–9.8) |                 50.7 |
| Gemma 4 E4B       |               305.6 |   14.0 (11.1–15.7) |              137.8 |  13.4 (12.5–14.2) |                 47.4 |
| Qwen2.5-Coder 7B  |               339.1 |      5.4 (5.2–5.4) |              279.4 |     4.9 (4.7–5.2) |                 70.1 |
| Qwen3 8B          |               252.0 |      4.7 (4.3–4.8) |              248.3 |   12.2 (5.3–12.6) |                 38.7 |
| Gemma 4 E2B QAT   |               581.5 |   34.0 (33.2–34.4) |              293.9 |  27.5 (25.4–28.0) |                 22.2 |

AC is not a controlled treatment here: workload conditions changed over the
serial sweep. Monitoring captured swap-in around 20 MB/s, substantial I/O wait,
and a 95°C CPU-package snapshot. GPU GT0 was observed at its 2000 MHz maximum;
these observations do not establish the cause of each slowdown. In particular,
Qwen3 8B's later long-prompt decode exceeded its earlier short-prompt decode.
Keep power phases separate and treat cross-model throughput rankings as
provisional working-host observations.

Ollama reported resident accelerator allocations of 7.03 GiB for Qwen3 4B,
6.13 GiB for Coder 7B, and 9.15 GiB for Qwen3 8B. Its Gemma allocation reporting
is inconsistent with the weights. These are neither peak physical-memory
measurements nor directly comparable to the NPU process RSS; they do not support
a cross-backend memory Pareto claim.

## Repeated coding comparison protocol

The 2026-10-13/14 campaign has a four-hour compute window. The plan's frozen
Terminal-Bench tasks allow eight hours per attempt; its
[next-run protocol](runs/2026-09-26_harbor_review/NEXT_RUN.md) prefers not starting
a task whose full allowance exceeds the remaining budget. This campaign chose
a fixed HumanEval+ cohort and reports agent readiness separately. It did not
start Terminal-Bench and supplies no Terminal-Bench score.

The cohort is 20 of HumanEval+'s 164 tasks, sampled before observing results
with seed `20261013`, with three generations per task. EvalPlus **0.3.1** and
dataset **v0.1.10** supply the original and augmented tests. All candidates
receive the same frozen messages, temperature 0.2, top-p 0.95, and a 2048-token
completion cap; seeds `20261013` through `20261015` are requested where supported.
Model chat templates and other backend defaults remain model-specific. The
scorer uses upstream sanitization and verification, with generated programs run
in a network-isolated environment.

The [cohort, prompts, hashes, raw outputs, and scored samples](runs/2026-10-13_rugged_coding/)
make the denominator reviewable. Three samples of one task are correlated;
pass fractions here are small-cohort estimates, not full-suite leaderboard
scores or evidence that an agent can edit a repository autonomously.

The first measurements ran on battery. After AC was connected, GPU speed probes
were repeated in a [separate run](runs/2026-10-14_rugged_ac_speed/). Broad local
checks contaminated an initial Qwen speed batch; that batch is retained and
excluded. Other workstation activity and swapping continued and are recorded
with `vmstat`. These are practical working-host measurements, not clean
hardware-throughput ceilings.

### Completed coding cohorts

| Candidate                               | Power   | Original tests | Original + augmented tests | Median request seconds | Median decode tok/s | Median generated tokens |
| --------------------------------------- | ------- | -------------: | -------------------------: | ---------------------: | ------------------: | ----------------------: |
| Qwen2.5-Coder 1.5B INT4, OpenVINO NPU   | Battery |          41/60 |                39/60 (65%) |                  15.00 |               13.12 |                   181.5 |
| Qwen3 4B Instruct Q4_K_M, Ollama Vulkan | AC      |          57/60 |                54/60 (90%) |                   8.50 |               28.36 |                   209.5 |
| Gemma 4 E4B, Ollama Vulkan              | AC      |          60/60 |              58/60 (96.7%) |                  19.41 |               46.32 |                     813 |

All completed 60 generations; none of their scorers recorded a test timeout.
Qwen3's generations all ended normally, rather than at the output cap. Its
20 first-repeat requests had median latency 8.67 s and native prefill duration
0.317 s. Including cached repeats lowers median prefill duration to 0.052 s;
use the varied-prefix speed probes above for uncached prefill comparisons.
Non-streaming Ollama responses do not provide an observed client TTFT.

E4B generated much longer responses, so its higher decode throughput did not
translate into shorter coding requests. Three responses hit the 2048-token cap;
all three nevertheless passed both test sets after the same upstream sanitizer.
The two augmented-test failures were on a different task. Its corrected tool
probe passed three exact `read(main.py)` calls and tool-result follow-ups; an
earlier 64-token probe cut off a long file path and is retained as a failed
protocol attempt, not counted as successful tool use.

Qwen3's sampled peak driver-reported resident GTT was **7.477 GiB**
(7,840,152 KiB), with process RSS high-water mark **1.985 GiB**. The two-second
sampler deduplicates DRM clients by ID; these counters describe different
memory views and are not added together. Sampling began after the first coding
requests, so this is not a measured initialization peak. NPU peak RSS includes
pipeline initialization; its configuration reserves 8192 input + 2048 output
tokens, versus the GPU's 32,768 total allocation.

### Published quality results (not reproduced locally)

The [Artificial Analysis comparison](../../../docs/artificial_analysis/README.md#rugged-candidates-among-the-comparison-models)
includes all installed rugged base models, Qwen3.5 4B, and the Colibri candidate
alongside the larger comparison models. Its October 14 snapshot distinguishes
estimated indices and reasoning modes and records missing NPU-model coverage.

For further candidates, the agreed validation scope is local inference, actual
context/truncation checks, tiny-N needle-in-haystack retrieval, and applicable
tool-use smokes. Needle probes check end-to-end context integrity, not model
quality: combine retrieval with native token counts and truncation logs. A failed
needle alone is not evidence that the stack truncated the prompt. Full coding benchmarks need not be rerun: published evaluations inform
expected capability, with the provenance and configuration differences retained.
The completed local cohorts above remain measurements of this setup.

| Model                  | Publisher-reported evaluation              |         Score | Source                                                                              |
| ---------------------- | ------------------------------------------ | ------------: | ----------------------------------------------------------------------------------- |
| Qwen3 4B Instruct 2507 | LiveCodeBench v6 (2025-02 through 2025-05) |          35.1 | [Qwen model card](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507#performance)   |
| Qwen3 4B Instruct 2507 | Aider-Polyglot                             |          12.9 | [Qwen model card](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507#performance)   |
| Qwen3 4B Instruct 2507 | BFCL-v3                                    |          61.9 | [Qwen model card](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507#performance)   |
| Gemma 4 E2B / E4B      | LiveCodeBench v6                           | 44.0% / 52.0% | [Google model card](https://huggingface.co/google/gemma-4-E2B-it#benchmark-results) |
| Gemma 4 E2B / E4B      | MRCR v2, eight needles, 128k average       | 19.1% / 25.4% | [Google model card](https://huggingface.co/google/gemma-4-E2B-it#benchmark-results) |

Sources checked October 14, 2026. These are publisher reports for the named
instruction-tuned models, **not reproduced rugged results**. Weight/cache
quantization, reasoning mode, runtime, sampling, prompt templates, and benchmark
subsets may differ. Our Gemma tests disable reasoning; the external table is not
a matched non-thinking experiment. Neither the published scores nor a successful
needle smoke guarantees long-context coding-agent quality. Do not combine these
scores with the local HumanEval+ fractions into one ranking.

### Observed Pareto tradeoffs

For the two completed AC GPU coding cohorts, neither candidate dominates:
Qwen3 4B has lower median request latency (8.50 versus 19.41 seconds), while
E4B passed more augmented-test samples (58 versus 54 of 60). E4B's sampled
resident GTT peak was 7.855 GiB versus Qwen's 7.477 GiB; E4B process RSS
high-water mark was 1.640 GiB. Sampling has gaps, including a deliberate pause
between E4B batches, and does not establish initialization peaks.

The NPU cohort has lower observed quality and slower requests than Qwen4 in
these runs, but it ran on battery with a different static token reservation.
It remains a separate low-memory/device option; this is not a controlled
cross-device dominance claim. No energy measurements were taken.

E2B stopped at **25/60 unscored generations** when the user prioritized long
context. Coder 7B, Qwen3 8B, and LiteRT-LM have speed/protocol measurements but
no completed coding cohort in this campaign. Consequently, the frontier above
covers only the completed comparisons. E2B's new 124k result adds a demonstrated
capacity option, with weak exact retrieval and no corresponding long-context
coding score.

## Earlier agent behavior of Gemma 4 E2B

| Turn | Tool       | Outcome                              | Decode                 | Time         |
| ---- | ---------- | ------------------------------------ | ---------------------- | ------------ |
| 1    | `read`     | ok                                   | 15 tok                 | ~0 s         |
| 2-4  | `edit`     | error, three times                   | 302-462 tok, ~22 tok/s | 13-21 s each |
| 5    | `write`    | ok, whole-file rewrite fixed the bug | 208 tok                | 9.9 s        |
| 6    | `bash`     | ok, prints `4.0`                     | 85 tok                 | 3.9 s        |
| 7    | final text | ok                                   | 398 tok                | 18.6 s       |

- The model copied `read`'s line-number prefix into `oldString` and `newString`, so `edit`
  failed every time. It recovered by rewriting the file.
- Output is verbose: a one-line final answer cost 398 tokens.
- Turn latency is dominated by decode (~21 tok/s). Context stayed at 6.9-7.8k tokens per turn.
- Not observed: the ~20k-token prompt crash recorded for Ollama earlier. The largest prompt
  sent was about 16k tokens and was aborted by the test's own timeout.

## NPU

**OpenVINO GenAI executes on the NPU with the active 1.28.0 driver.** The disabled
Nix llama.cpp service is a separate, unverified path. Two independent problems
explained the diagnostic failures:

- Library discovery: bare `npu-umd-test` failed with
  `ZE_RESULT_ERROR_UNINITIALIZED`. Supplying both Level Zero 1.28.5's library
  directory and `/run/opengl-driver/lib` yielded **55/55** selected
  driver/device/command tests passing and OpenVINO discovering `Intel(R) AI Boost`.
- Missing compiler: the OpenVINO 2026.4.1 Python wheel omits its NPU compiler
  libraries. Device discovery succeeded, but pipeline creation failed with
  `Unsupported configuration key: NPU_MAX_TILES`. Supplying both compiler libraries
  from the matching official archive allowed compilation with the original driver.
  The wheel omission is tracked in [OpenVINO #36374](https://github.com/openvinotoolkit/openvino/issues/36374).

GenAI's explicit `LLMPipeline(..., "NPU")` loaded pinned TinyLlama 1.1B INT4 and
kept `/dev/accel/accel0` open while generating. After one warmup:

| Input/output tokens | Repeats | Decode tokens/s     | Median | TTFT range |
| ------------------- | ------: | ------------------- | -----: | ---------- |
| 30 / 128            |       3 | 38.50, 38.77, 38.65 |  38.65 | 279–291 ms |
| 368 / 32            |       3 | 38.87, 39.64, 39.35 |  39.35 | 273–293 ms |

Load took 24.7 s; peak process RSS was 1.30 GiB and settled RSS 653 MiB. RSS is not
total shared accelerator memory. The static 512-token prefill budget prevents
deriving uncached prefill throughput from these similar TTFTs. This proves device
execution, not coding quality or agent suitability. The isolated 1.38.0 driver /
Level Zero 1.32.0 pair also passed 61 selected tests, but no upgrade was necessary
for the successful generation.

The instruction-tuned Qwen2.5-Coder 1.5B symmetric INT4 IR also ran on the active
driver, with an 8192-token prompt limit and 2048-token response reservation.
Across the fixed 20-task HumanEval+ cohort, three samples per task, it completed
all 60 generations: median decode **13.12 tokens/s**, TTFT **1.161 s**, and
request time **15.0 s**. Peak process RSS was **2.19 GiB**. EvalPlus 0.3.1 scored
**41/60** samples passing the original tests and **39/60 (65%)** passing both
original and extra tests. This is a small cohort estimate, not a full HumanEval+
score, and the repeated samples are not 60 independent tasks.

Synthetic prompt TTFT medians were **1.173 s** at 314 input tokens, **4.129 s**
at 2283, and **7.558 s** at 4538. These are measured latencies, not native
prefill-throughput counters. The model's pinned card identifies its source as
`Qwen/Qwen2.5-Coder-1.5B-Instruct` despite the IR repository's shorter name.
These measurements were taken on battery amid normal workstation activity;
some coding generations overlapped manifest preparation. The Qwen IR pins,
generations, and timing probes are in
[PR #10451](https://github.com/agentydragon/ducktape/pull/10451).

The [AC NPU repeat](runs/2026-10-14_rugged_long_context/) sent the same six
varied-prefix speed requests used for the GPU comparison, with 256 output
tokens each:

| NPU input tokens | Repeats | Median decode tok/s | Median TTFT | Median request seconds |
| ---------------- | ------: | ------------------: | ----------: | ---------------------: |
| 512–514          |       3 |               45.76 |      384 ms |                    6.0 |
| 3738–3739        |       3 |               41.10 |     1833 ms |                    8.0 |

This pipeline reserved 8192 input + **256** response tokens, versus 2048
response tokens for the coding cohort. Load/compilation took 79.53 s. Power,
pipeline configuration, and workstation conditions all changed; the speedup
is not a measured effect of AC power alone. The NPU driver's observed resident
memory reached 2,143,392 KiB (**2.04 GiB**); peak process RSS during load was
2,398,936 KiB (**2.29 GiB**). These counters are not added together.

[PR #10443](https://github.com/agentydragon/ducktape/pull/10443) contains raw logs,
version/hash pins, and reproduction commands. It bounds the dormant llama.cpp
service to 2048 context / one slot and supplies its loader path; that service
remains disabled until tested through its own runtime and GGUF models.

## Colibri Qwen3-Coder SSD-streaming smoke

[PR #10503](https://github.com/agentydragon/ducktape/pull/10503) adds the Nix
package for Colibri 2.0.0, pinned to upstream source commit
`bf2442915d6e3dd4cdfd2eb9c2a3d2aa44a25850` (repository commit `dbebf99592`).
The tested checkpoint was `JustVugg/Qwen3-Coder-30B-A3B-colibri-int4` at
revision `d839110a17d31b4e6fa9f3d973b751f779b6b9c6`.

On 2026-10-14, a temporary loopback `coli serve` used context 1024, `--cap 8`,
one queue/KV slot, and the CPU runtime. Here `--cap 8` means eight cached
experts per layer, not 8 GiB ([launcher help at the pinned source commit](https://github.com/JustVugg/colibri/blob/bf2442915d6e3dd4cdfd2eb9c2a3d2aa44a25850/c/coli#L2226-L2232)).
The checkpoint reported 128 experts and `top_k=8`; no routing-pruning options
were set. A forced `read_file` request
returned HTTP 200 in **243.2 s**. Usage was 322 prompt and 28 completion tokens.
It generated one valid call for the exact
path below; the harness did not execute the tool or send a follow-up request,
so this verifies tool-call generation, not a completed tool roundtrip. The
scratch file contained `cedar-93017`. No decode rate is inferred from total
request time; this run has no engine phase timings. The package supports
Vulkan, but this smoke collected no GPU measurements.

```json
{
  "model": "qwen3-coder-30b-a3b-colibri",
  "messages": [
    {
      "role": "user",
      "content": "Use the read_file tool to read /tmp/colibri-smoke/marker.txt. Do not guess the contents. Make exactly one read_file tool call."
    }
  ],
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "read_file",
        "description": "Read a UTF-8 text file by absolute path.",
        "parameters": {
          "type": "object",
          "properties": { "path": { "type": "string" } },
          "required": ["path"],
          "additionalProperties": false
        }
      }
    }
  ],
  "tool_choice": { "type": "function", "function": { "name": "read_file" } },
  "max_tokens": 64,
  "temperature": 0
}
```

The startup log reported 6.1 s to load resident weights and a log-reported RSS
of 2.96 GB after load; peak RSS was not sampled. Linux `/proc/<pid>/io`
`read_bytes` was
3,393,306,624 before the request and reached 189,934,206,976 while it ran: at
least **186.5 GB** of additional physical reads. The process exited before a
final counter sample, so this is a lower bound, not a total-I/O measurement.
At this CPU/cap-8 setting, 243 seconds for a 322-token prompt and 28 output
tokens is too slow for interactive use. This smoke supports SSD-streaming
feasibility, but does not characterize other cache sizes, GPU behavior,
throughput, or agent-task quality.

## Cluster serving

Routes sit behind a Nebula-bound nginx bearer proxy (SOPS-encrypted token shared by host and
LiteLLM; Ollama cloud features off; one model and request at a time; only model discovery and chat
completions are proxied, no admin endpoints). Gotcha: the rendered bearer template must be owned by
the `nginx` user (mode 0400), because NixOS runs both the pre-start check and the master as `nginx`;
a root-owned file made the proxy fail to start (permission denied, no listener on 18080).

## Cluster verification after network recovery

On October 14, [PR #10572](https://github.com/agentydragon/ducktape/pull/10572)
restored the three opt-in routes with the current llama.cpp router model IDs and
the host bearer proxy enabled. Flux reported both `litellm` and `litellm-keys-tf`
Ready, and the Terraform key reconciler reported successful application. The
already-running host proxy served these checks; no additional host switch was needed.

Requests used the `litellm-key-cheap-experiments` credential in memory. Each
replica's `/v1/models` listed all three rugged routes. Each completion requested
`Reply with exactly READY.`, temperature 0, maximum 8 output tokens. All six
returned HTTP 200, content `READY`, and 2 completion tokens (13 prompt tokens for
Qwen, 14 for Gemma).

| Public model ID (after `rugged-local/oai-chat/`) | ovh-ns104963 | ovh-ns104952 |
| ------------------------------------------------ | -----------: | -----------: |
| `gemma4-e2b-it-qat-long-128k-experimental`       |      20.89 s |      21.16 s |
| `gemma4-e4b`                                     |      14.67 s |      23.27 s |
| `qwen3-4b-instruct-2507-q4-k-m`                  |      16.85 s |       7.13 s |

Each column is one sequential pass through the three models using that node's
LiteLLM replica (`litellm-f466cf567-9jl82` and `litellm-f466cf567-f84q7`,
respectively). Requests entered LiteLLM on localhost inside each pod, then used
the configured Kubernetes Service → rugged nginx bearer proxy → llama.cpp path.
These elapsed times include routing and model switching/loading; they are not
decode-speed measurements or a statistically meaningful latency comparison.

A subsequent Qwen request through the normal HTTPS endpoint,
`https://litellm.allegedly.works/v1/chat/completions`, with the same restricted key
returned HTTP 200 and `READY` in 0.41 s (13 prompt tokens, 12 cached; 2 completion
tokens). This additionally exercised ingress with TLS verification enabled and
the model already loaded. Earlier missing/wrong host bearer checks returned 401.

This establishes short inference through the deployed routes from both replicas
and through HTTPS at this point in time. It does not establish roaming reliability,
long-context retrieval through this router, or concurrent-load behavior. No Nebula
topology change was made; the intermittent connectivity investigation remains deferred.

## Qwen3.5 capability experiment: 128k with a stronger model

The October 14 AA v4.3.2 snapshot suggests testing Qwen3.5 9B first, with
4B as a lower-memory fallback, then 35B-A3B if the dense candidates are inadequate.
Non-reasoning indices are 13.27, 10.81, and 15.12 respectively, versus Gemma E4B's
7.46. These are **estimated external indices**, not quantization-matched local
coding results. Sources: [AA leaderboard](https://artificialanalysis.ai/leaderboards/models),
[9B model card](https://huggingface.co/Qwen/Qwen3.5-9B),
[4B model card](https://huggingface.co/Qwen/Qwen3.5-4B), and
[35B-A3B model card](https://huggingface.co/Qwen/Qwen3.5-35B-A3B).

Start with Q4_K_M weights, quantized KV, one slot, and speculative drafting off.
Nominal four-bit weight storage is roughly 4.5 GB for 9B and 17.5 GB for 35B;
quantization metadata, unquantized tensors, runtime buffers, and cache add memory.
MoE reduces active computation, not total weight storage. SSD expert streaming
is a fallback experiment, with the existing slow Colibri result as a warning about
interactive latency. Thinking mode is a separate configuration to test, not an
assumed improvement. The primary objective is usable long-context coding, not
maximum short-prompt decode speed.

The initial probe used the prior guard (8 GiB available RAM or full memory PSI
avg10 at least 25% for nine consecutive two-second samples). After it censored
the 4B run despite more than 11 GiB available RAM, the user authorized a revised
guard: stop below **1 GiB MemAvailable**, or full memory PSI avg10 at least
**70% for nine consecutive two-second samples**. Record which guard each run used. Record competing workloads and power changes. Bound each experiment and the
session; a stopped request is censored, not a completed-context result. Earlier
4B attempts hit this guard, one amid builds, so they do not establish impossibility.
Do not change system services for testing or replace the everyday model until
results justify it. Commit measured outcomes here; skip full benchmark sweeps.

### Qwen3.5 capability checks on the installed llama.cpp build

October 14 follow-up, on AC: temporary text-only servers on loopback port 11512
used the installed llama.cpp 0.6.0 binary, Q4_K_M weights, q4_0 K/V cache, Flash
Attention on, context 139,264, batch/microbatch 256, one slot, reasoning off,
speculative drafting off, and automatic memory fitting off. The installed router
configuration was unchanged and its Qwen3 4B profile was also loaded during part
of the run. These are shared-workstation observations, not an isolated benchmark.

9B weights: `unsloth/Qwen3.5-9B-GGUF`, revision
`3885219b6810b007914f3a7950a8d1b469d598a5`, `Qwen3.5-9B-Q4_K_M.gguf`,
5,680,522,464 bytes. SHA-256 verification matched
`03b74727a860a56338e042c4420bb3f04b2fec5734175f4cb9fa853daf52b7e8`.
4B reused the cached Ollama GGUF digest
`a9d0a3e1d8c91732a3812becd31f8d4a8ff57414903f226306069f0437e2ac50`.

Both sizes returned `READY`, generated a valid `read_file` call, incorporated the
returned marker into their answer, and generated a `replace_text` call that the
scratch harness executed to change `return a + b` into `return a - b` in
`subtract.py`. The resulting file was checked exactly. This is a tiny direct-chat
tool smoke, not an OpenCode run or a scored coding benchmark. Short tool-response
decode rates were approximately 25–26 tok/s for 4B and 15–16 tok/s for 9B; those
17–44-token generations are not stable throughput estimates.

The intelligence/speed plot uses the first completed short tool-result response
for each size: 4B processed 337 input tokens and generated 17 tokens at
25.75565 tok/s; 9B processed 337 input tokens and generated 25 tokens at
15.66047 tok/s. These are individual observations, not repeated-run medians.
Both allocated 139,264 tokens; that allocation alone does not establish completed
long-input support.

The initial 4B long request was censored at 28,416 processed tokens by the old
25%-PSI guard after about five minutes. Minimum sampled available RAM was
11.22 GiB; full PSI peaked at 34.57%. No answer was produced, so it has no
retrieval score. A subsequent 9B attempt was manually interrupted near its start
to apply the user-authorized 1 GiB / 70%-PSI guard, rather than count an old-policy
stop against the new experiment.

With the revised guard, 9B completed a 63,907-token chat prompt with zero cached
tokens and `truncated = 0`. All three exact ledger codes, inserted near 10%, 50%,
and 90% of the filler text, were recovered. Native prefill was 1,141.10 seconds
(56.00 tok/s), TTFT 1,141.59 seconds, and total request time 1,144.44 seconds.
It generated 27 tokens at a reported 9.11 tok/s. The filler was deterministic
random common words: this checks context transport and tiny-N retrieval, not
repository comprehension.

The subsequent **131,907-token** request also completed with zero cached tokens,
`truncated = 0`, and **3/3 exact codes recovered**. Native prefill was
3,992.44 seconds (**66.54 minutes**, 33.04 tok/s), TTFT 3,996.04 seconds, and total
request time 4,000.23 seconds. Its 27 output tokens decoded at 6.20 tok/s.
Across the combined 64k and >128 Ki-token run, minimum sampled MemAvailable was
4.15 GiB and maximum full PSI avg10 was 50.15%; AC remained connected and the
revised guard did not fire. A rate-limited MoE artifact download overlapped part
of the larger request, so this remains a shared-host observation.

This establishes one completed >128 Ki-token retrieval smoke on **Qwen3.5 9B
Q4_K_M with the installed llama.cpp build**, in addition to its short tool/edit
checks. It does not establish reliable retrieval generally or long-context coding
quality. The roughly one-hour cold prefill is a major interactive-use limitation;
incremental prefix-cache behavior was not tested. The temporary server exited
normally afterward.

### Qwen3.5 9B in the local OpenCode picker

After activating the NixOS configuration and completion of background provisioning,
select `Qwen3.5 9B Q4 | 128k`, or launch directly:

```bash
rugged-opencode mini --model rugged/qwen3.5:9b-q4_K_M-128k
```

The router alias `qwen3.5:9b-q4_K_M-128k` uses the pinned 9B artifact above,
text-only, 139,264 allocated tokens, q4_0 K/V cache, Flash Attention on, batch and
microbatch 256, one slot, no speculation and no automatic memory fitting.

**Thinking is on by default for Qwen3.5 9B after activation.** In
[Llama Chat](http://127.0.0.1:11436/), use **Reasoning effort → Default**
to follow the server or **Off** to skip thinking. API clients can send
`"chat_template_kwargs": {"enable_thinking": false}` for one request.
OpenCode shares its 4,096 output tokens between reasoning and the answer.
The template keeps earlier reasoning when a client replays `reasoning_content`
so the server can reuse the prompt prefix. This history consumes context.

The 128k label describes the completed input smoke, not full-allocation validation.
Short tool/edit checks passed; a long-context OpenCode task is unverified.
Allow roughly an hour for cold 128k prefill under the measured conditions.
Provisioning uses the existing asynchronous downloader and digest checks; model
weights live under `/var/lib/rugged-llm/models`, outside `/nix/store`. The profile
is router-only and has no additional LiteLLM route.

### Final 4B and 35B-A3B observations

The revised-guard 4B run completed **131,907 input tokens**, zero cached tokens,
`truncated = 0`, and **3/3 exact ledger codes**. Prefill was 4,048.106 seconds
(67.47 minutes, 32.58 tok/s); TTFT was 4,048.577 seconds and request latency
4,054.307 seconds. Its 42 output tokens decoded at 7.15 tok/s. Minimum sampled
MemAvailable was 9.03 GiB, maximum full PSI avg10 was 50.11%, AC stayed connected,
and the guard did not fire. Its short tool/edit checks also passed. This run
provides no evidence of a useful cold-prefill advantage over 9B at 128k; the runs
were sequential shared-host observations, not a controlled speed comparison.

Qwen3.5 **35B-A3B Q3_K_M** loaded on Vulkan and passed `READY`, an exact
`read_file` call/result roundtrip, and the scratch `replace_text` edit. For the
337-token tool-result prompt, native prefill was 3.498 seconds (96.34 tok/s),
TTFT 3.502 seconds, and total request latency 4.541 seconds. Its 25 output tokens
decoded at **23.09 tok/s**. The tool-call and edit generations were 23.50 and
23.16 tok/s respectively. These are tiny samples, not sustained throughput.

The 35B artifact is `unsloth/Qwen3.5-35B-A3B-GGUF`, revision
`bc014a17be43adabd7066b7a86075ff935c6a4e2`,
`Qwen3.5-35B-A3B-Q3_K_M.gguf`, 16,356,375,168 bytes, SHA-256
`5607c8fcc8b04ada7d1a1152b9a5b6c1e67e6768232c16f6b03d9719d5ab1b2d`
(verified). It used the same 139,264 allocation, q4_0 K/V, batch/microbatch 256,
Flash Attention, and other settings as the 9B experiment. Minimum available RAM
was **2.55 GiB**, maximum full PSI avg10 22.29%, AC stayed connected, and the
34.38-second process run hit no guard. That initial trial attempted no long input.
This used resident Vulkan weights, not SSD expert streaming. Those temporary
servers exited; 4B and 35B have not been added to the permanent router roster.

### 35B-A3B long-context follow-up (October 15)

Using the same artifact and settings, **35B-A3B Q3_K_M passed 3/3 needle
retrieval at 63,907 input tokens**, with zero cached tokens and server
`truncated = 0`. Native prefill took **1,507.187 seconds (25.12 minutes,
42.40 tok/s)**. TTFT was 1,507.687 seconds and total request latency was
1,510.213 seconds. The 27-token answer decoded at **10.27 tok/s** and returned
the three exact codes in order. This is one integrity smoke, not a coding
quality benchmark or a sustained decode measurement.

The idle Gemma router child was unloaded before starting the temporary server
on loopback port 11512. Short tool/read/edit checks passed again. AC stayed
connected throughout. Available RAM remained at least about 3.71 GiB through
the completed 64k stage; the 1 GiB/70% sustained-PSI guards did not stop it.

The next prompt, target 128,000 tokens (127,896 native content tokens before
chat formatting), **hit the available-memory floor**, with the last completed
prefill progress entry at 30,208 tokens. The stream ended without `[DONE]` and
was censored: no retrieval score, completed-request latency, or decode throughput
exists for this stage. Across the combined 2,043.78-second process, minimum
MemAvailable was **0.91 GiB**, maximum full PSI avg10 **45.32%**, and the recorded
stop reason was `memory_floor`. The temporary server exited and memory recovered.
Both stages used independent filler seeds and `cache_prompt: false`, with a
four-hour combined deadline that was not reached.

The router journal showed no competing model load after the initial unload.
The cause of memory growth is not established. The installed server's help lists
defaults of 8,192 MiB for `--cache-ram` and 32 for `--ctx-checkpoints`; neither
was overridden. A fresh-process 128k run with those caches explicitly bounded
or disabled is a useful next experiment before treating this as an intrinsic
context limit. API `cache_prompt: false` and zero reused tokens alone do not
measure all server-side cache allocations.

### Reproducing the capability smokes

Use the pinned artifacts and llama.cpp build above. The 9B declarative profile
in `nix/nixos/hosts/rugged/local_llm_router.nix` preserves the runtime settings;
for temporary 4B/35B trials, use those same flags with the respective GGUF and a
separate loopback port. Test one model at a time, record competing workloads and
AC state, and stop the temporary process after collecting results.

The direct chat-API experiment used `temperature: 0`, `cache_prompt: false`,
`stream: true`, `stream_options: {include_usage: true}`, and at most 128 output
tokens for retrieval. Require the SSE `[DONE]` marker before scoring; a watchdog
stop or incomplete stream is censored. Collect API usage/timings and the server's
`truncated` field. Sample `/proc/meminfo` MemAvailable, `/proc/pressure/memory`
full avg10, and power state every two seconds. Stop below 1 GiB available or at
70% full PSI for nine consecutive samples, with an explicit per-run deadline.
Monotonic timings exclude suspend: check suspend/resume logs when interpreting
wall latency. The October 14 evening log check found no suspend during testing.

The deterministic long-input recipe for target `T` (64,000, 128,000, or 132,000):

1. Seed Python `random.Random(8593 + T)`. Generate `T // 12` lines, each containing
   16 `rng.choices` from `amber birch cedar delta ember frost grove harbor iris
juniper kelp lunar maple north ocean pine`, joined by spaces; join lines with
   newlines.
2. Call `/tokenize` with `add_special: false`, retain the first `T - 180` tokens,
   and `/detokenize` them. At character offsets 10%, 50%, and 90% of this filler,
   insert `\nIMPORTANT ledger N code: CODE\n` in reverse offset order. Codes for
   ledgers 1–3 are `cedar-93017`, `harbor-58264`, and `violet-71803`.
3. Prefix `Memorize the three IMPORTANT ledger codes in this text.\n` and suffix
   `\nReturn all three ledger codes exactly, in ledger order. No explanation.`
   Send as one user message. Native content counts were 63,895 and 131,895;
   chat formatting raised API prompt counts to 63,907 and 131,907.
4. Count exact code matches in the completed answer. This is an integrity smoke,
   not a repository-understanding or coding benchmark.

Short checks ask for `READY`, expose a `read_file(path)` tool returning a scratch
marker, then expose `replace_text(old, new)` against
`def subtract(a, b):\n    return a + b\n`. Execute only the expected tool/path and
an unambiguous single replacement; verify the final file exactly equals
`def subtract(a, b):\n    return a - b\n`. These checks exercise real scratch file
I/O without granting arbitrary code execution to the direct-API probe.

### Continuation priorities and retained evidence

- **Capability:** retry 35B-A3B Q3_K_M 128k in a fresh process with bounded server
  caches before deciding its router context profile. The 64k retrieval passed,
  but cold prefill took 25 minutes and the subsequent 128k attempt hit the
  available-memory guard. If needed,
  compare a harder weight quantization or expert offloading; record exact
  artifact identity and treat published unquantized scores as external estimates.
- The [December follow-ups](runs/2026-12-23_rugged_coding/README.md)
  measured cache reuse at 4k and 16k. Check how it scales to deeper sessions.
- **Context:** larger allocations need actual processed-token and needle checks;
  the retired Qwen3.5 0.8B preset never completed 256k qualification.
- **Integration:** the October 15 installed launcher check found the daily/eval
  split active, the 9B router preset present, and background provisioning exited
  successfully with `Ready: qwen35-9b-model`. The December 23
  [resume check](runs/2026-12-23_rugged_coding/README.md#direct-tools-javascript-and-resume)
  used a persistent isolated OpenCode home across two requests. A normal
  session with the daily launcher and the full user configuration remains
  untested. Cluster and Nebula reliability remain separate work.

Keep declarative artifact pins/router/client profiles, this report's aggregate
metrics and recipes, the AA snapshot, the plot script/SVG, and reusable evaluation
clients. Generated long prompts, duplicate chart previews, download headers, raw
system logs, temporary probe output, and temporary model copies are disposable
once their measurements and artifact identities are recorded. Do not delete
provisioned caches or useful downloaded weights just to tidy notes. Older committed
coding fixtures/scores remain reproducibility evidence; no new full benchmark
campaign is needed for the next capability experiment.
