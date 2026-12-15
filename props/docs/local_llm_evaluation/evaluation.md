# Local LLM evaluation configuration

For [local evaluation setup](../evaluation_setup.md), copy only the upstream
and model sections from one sample below. Set `grader_model` at the top level,
match `api_key_env` to the LLM proxy's `PROPS_EVAL_KEY` and keep Compose networking.
Both samples predate the separate LLM proxy. Their loopback service addresses apply
only to processes sharing a network namespace.

## Remote Ollama via LiteLLM

[`config.ollama.toml`](../../../.claude/skills/test_props/config.ollama.toml)
defines `gpt-oss-20b`. Verify the endpoint, served model name, context size and
[API shape](../backend_api.md#available-endpoints) with the operator. The historical
sandbox used the `api-key` field of `claude-sandbox/ollama-api-key`. Supply an
authorized credential privately to the proxy. The sample's zero prices assume
unbilled inference.

## Self-hosted llama-server

Use [`props_config.toml`](props_config.toml) for `local-llm`. Set the upstream URL to
the server's `/v1` address **as seen from the LLM proxy**. For example, a Compose
service named `llama` on the same network listening on port `11434` can use
`http://llama:11434/v1`. Match `upstream_model` to the identifier from `/v1/models`.
For an unauthenticated test server use a nonempty dummy key. The proxy sends a
Bearer header.

### Reproducing the CPU experiment

The [benchmarks](benchmarks.md) record model sizes, throughput and KV cache memory
for the older 21 GiB sandbox. Qwen3-8B left room for other services and handled
tool calls. Tool calls were untested on gpt-oss-20b. At 4096 tokens, the critic's
prompt and tools alone used about half the context.

The following commands describe the original host-local inference setup. A server
bound to `127.0.0.1` requires a proxy in the same network namespace. Use a private
working directory with room for the archive and weights. Check `findmnt -T "$work"`
and `df -h "$work"`. A GGUF file disappeared from `/dev/shm` during the original
experiment. The cause was unconfirmed. Check mount visibility and cleanup if it
recurs.

```bash
: "${work:?use the working directory from local evaluation setup}"
version=b7993
asset=$(curl -fsSL "https://api.github.com/repos/ggml-org/llama.cpp/releases/tags/$version" |
  jq -er --arg name "llama-$version-bin-ubuntu-x64.tar.gz" '.assets[] | select(.name == $name) | .url')
curl -fL -H "Accept: application/octet-stream" -o "$work/llama-server.tar.gz" "$asset"
tar -xzf "$work/llama-server.tar.gz" -C "$work"
```

Downloading before extraction made release redirects easier to diagnose. Pick one model.

```bash
model=Qwen3-8B
# model=gpt-oss-20b
file="$model-Q4_K_M.gguf"
curl -fL --progress-bar -o "$work/$file" "https://huggingface.co/unsloth/$model-GGUF/resolve/main/$file"
```

The experiment used a single slot and `--jinja` for tool calls. Check the
server's `/health` and `/v1/models` before starting a run.

```bash
LD_LIBRARY_PATH="$work/llama-$version" \
  nohup "$work/llama-$version/llama-server" \
    --model "$work/$file" --host 127.0.0.1 --port 11434 \
    --ctx-size 32768 --parallel 1 -ctk q4_0 -ctv q4_0 \
    --jinja --no-warmup --cache-ram 0 > "$work/llama.log" 2>&1 &
```

## Running a Critic

Use [Run and grade one Props critic](../evaluation.md) with `MODEL_NAME=local-llm`
or `MODEL_NAME=gpt-oss-20b`. Use `BUDGET_USD=0` only for an unbilled upstream with
zero prices in Props.

## Exporting Results

Follow [the shared transfer procedure](../evaluation_results.md) for local or remote
models. The checked-in local LLM archive uses the historical schema.
