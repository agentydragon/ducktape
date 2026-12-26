# Live capture probe

`//agentplane/env/native/capture:demo_live_capture_bin` runs one Claude or Codex scenario against a real model
endpoint and records the whole exchange: the native stdio frames on both sides and the upstream
LiteLLM request/response bodies, passed through a header-blind recording proxy that can drop the
connection at a named SSE packet. It is a discovery tool for provider behavior. The scenarios and
launch flags come from <../README.md>; the behavioral contract lives in the
[scripted tests](../README.md#scripted-harness-tests), whose scripts are written and repaired
by reading these logs.

The [historical harness model-metadata audit](../../../../model_catalog/debug/harness_model_metadata.md)
records cross-layer Claude/Codex and LiteLLM findings from these probes. Its versioned
observations are investigation evidence, not the current Agentplane configuration contract.

```sh
bb run //agentplane/env/native/capture:demo_live_capture_bin -- \
  --provider codex --scenario shell --binary /path/to/codex \
  --model cheap-model --endpoint http://litellm.example/v1 \
  --credential-file "$key_file" --workspace "$tmp/workspace" --output "$tmp/capture"
```

Scenarios: `launch`, `baseline`, `shell`, `file_edits`, `steering`, `second_input`, `interrupt`,
`idle_resume`, `connection_retry`, `connection_exhaustion`, `post_failure_follow_up`,
`post_exhaustion_follow_up`, `hooks`, `hooks_deny`. The connection scenarios close the model stream
at a named complete SSE packet (`message_start`/`response.created`, a text delta, or the response
headers on later attempts); a loss happens only after that packet reached the native client, never
at an arbitrary socket boundary. The hooks scenarios register a hook on every event in the
scenarios' `HOOK_EVENTS` and run the shell prompt, so PreToolUse fires: `hooks` allows the call,
`hooks_deny` denies it with a reason. Claude's hooks are answered by the probe over stdio;
Codex's run `codex_hook.py` as a shell command. What each harness offers: <../../../docs/hooks.md>.

## Output

```text
metadata.json          # provider, scenario, model
stdin.jsonl            # ordered native frames written to the process
stdout.jsonl           # ordered native frames read from the process
stderr.log             # harness stderr, raw bytes
llm-requests.jsonl     # ordered upstream request bodies
llm-responses.jsonl    # ordered upstream response chunks and loss markers
hooks.jsonl            # hooks scenarios with Codex: the input each hook command received
```

JSONL payloads are stored as UTF-8 wire text. The recording boundary excludes HTTP headers, cookies,
environment variables, OAuth state, credentials, and private user data. The output is investigation
evidence: keep it outside Git. It carries the full system prompt and tool schemas on every request,
volatile ids, and the credential-bearing session, and nothing consumes it mechanically.

The credential is supplied to the native process only for the configured experiment and is neither
recorded nor inspected. No capture path uses a PTY, tmux, terminal scraper, prompt heuristic,
Kubernetes mutation, or `kubectl exec` protocol path.
