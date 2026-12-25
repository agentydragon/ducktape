# Running local models on Rugged

The [local router](../../../nix/nixos/hosts/rugged/local_llm_router.nix)
serves the Arc iGPU on `127.0.0.1:11436`. See the [profile measurements](../README.md)
for observed context and memory limits.

## Daily OpenCode and evaluation harness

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

The launcher uses a disposable HOME and state, clears the environment
and mounts the current directory writable at its original path.
The checkout's `.git` directory or linked worktree's `.git` file is read-only,
as are the separate Git mounts. The launcher rejects working directories
inside Git metadata. The `local-build` agent permits file and shell
tools and denies delegation and MCP. It uses 20 steps, temperature 0.2
and top-p 0.95. All six models support tools. All except MiniCPM5 replay
reasoning through `reasoning_content`. The launcher connects to port `11436` (override for mock servers:
`RUGGED_OPENCODE_BACKEND_PORT`, eval command only; the daily endpoint is owned by Home Manager).
It keeps host network access; `offline_exec` gives network isolation. Tool discovery needs
permissions alone (wildcard denial, then explicit grants): combining deprecated `agent.tools` with
permissions let a trailing wildcard denial suppress all tools.

## OpenCode model choices after activation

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

The six presets are local only. The LiteLLM routes for Qwen3 4B and Gemma 4
E2B and E4B have been retired. Removing a preset leaves its cached blobs on disk.
LiteRT-LM remains a standalone command.

## Router and model provisioning

Rugged enables `ducktape.localLlm.llamaRouter.enable`. The standard NixOS
`llama-cpp.service` serves requests. Host overrides keep render group
access and Vulkan JIT. All managed weights live under
`/var/lib/rugged-llm/models/`, outside the Nix store. Both services run as
`ollama` and require the filesystem containing that directory. The router
sees the model store read-only.

The background `rugged-llama-model-provision` service checks the
[manifest](../../../nix/nixos/hosts/rugged/llama_router_artifacts.json)
against `blobs/sha256-<digest>`. The first run verifies size and SHA-256 for
all seven artifacts (79.03 GB). Each successful check records the published
blob's size, device, inode, mtime and ctime in `.staging/<digest>.verified`.
Retries and later boots reuse that check only if all five fields still match.
A missing stamp or changed metadata triggers a fresh hash. To check for
silent corruption that leaves metadata unchanged, remove the relevant
`.verified` file and restart the provisioner.

On a cache miss, `llama download` fetches six pinned files from Hugging Face.
Downloads resume under `.staging/`. Keep `?download=true` on each
[Qwen4 shard URL](../runs/2026_12_23_coding/README.md#01230125--qwen4-resident-experts-and-lazy-embeddings).
With a bare numbered GGUF URL the downloader tries to fetch the whole set.
The provisioner checks each shard independently. Adjacent numbered links
let the router load both.

Only [Neutrino-2](../runs/2026_12_23_coding/README.md#0855--neutrino-2-inference-on-arc)
needs a local import. On a fresh install, convert the packed model without
the draft head. Stage it as a regular file owned by `ollama` with mode
`0600` under `/var/lib/rugged-llm/models/import/`. Rename it to
`neutrino-2-packed.gguf` once the copy completes. Run
`sudo systemctl restart rugged-llama-model-provision` to retry immediately.

The provisioner verifies both downloads and imports before atomically
moving them into `blobs/`. A bad local file stays in `import/` for inspection.
It logs failures by artifact ID and checks the rest of the manifest before
returning failure. It cannot read home directories.

- A full cache hit needs no network. A cold cache needs network in the background.
  `Type=exec`: activation waits only for process start; failures retry after 5 min, 8 h limit per
  attempt. The router does not depend on provisioning and starts with an empty cache; verified
  files are usable without a restart; a missing model returns HTTP 500 promptly and nothing is
  downloaded. Progress: `journalctl -fu rugged-llama-model-provision`.
- Fixture checks passed for cache reuse/import, fresh download, range resumption, checksum
  rejection, cached models surviving a later HTTP failure, and recovery from an invalid staging
  file. A missing-file smoke returned 500 in 66 ms; an invalid GGUF retried a fresh load (57 ms),
  so failures do not stick. These are provisioning checks, not inference measurements.
