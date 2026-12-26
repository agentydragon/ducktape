# Claude Code Integration

Session hooks, statusline, and Claude Code API models for Claude Code sessions. What
the Rust hook daemon guarantees (CLI and web): <claude_hook/SPEC.md>; this README
covers how.

## Networking

`HTTPS_PROXY` in Claude Code Remote sessions points to a local TLS-re-terminating
relay (`http://127.0.0.1:46587`). Tools must trust `/root/.ccr/ca-bundle.crt`
(standard `*_CA_*` env vars and the system store are pre-set; see
`/root/.ccr/README.md`). **Gotcha:** the proxy's boot-time JVM truststore seed
can race `ca-certificates-java`, leaving `bb`/`bbr` unable to verify the proxy
while `bazelisk` works. `web_setup.sh` self-heals; [cause and detection](docs/ccr_bazel_truststore_race.md).

## Hook daemon

- **Shims** at `<session_dir>/bin/{bazelisk,bazel,bb,bbr}` call
  `claude-hook shim <name>`. The Rust shim resolves the real binary outside that
  directory and does not call the daemon. `bazel`/`bazelisk` inject the session
  Bazel rc and translate inherited `HTTP(S)_PROXY` into Java proxy properties;
  `bb`/`bbr` resolve the real binary. The shim resolves `claude-hook` at exec
  time, so profile switches take effect without restarting the session.
- **`git` shim** is profile-controlled and can block `git add -A`, `git add .`,
  `git stash` and `git commit --amend`.
- `SessionStart` writes the hook environment to `CLAUDE_ENV_FILE`. Web profiles
  install pre-commit hooks from a background command. Hook registration is in
  `.claude/settings.json`; `flux`, `kustomize` and `helm` come from
  `@multitool//tools/*`.
- `DUCKTAPE_CLAUDE_HOOKS_PROFILE` selects a profile YAML; the Rust schema is in
  [`config.rs`](claude_hook/config.rs).

### Gotcha: `Setup` and `SessionStart` can carry different session IDs

After compaction, `Setup` can carry the **new** session ID while `SessionStart`
uses the **old** one (`source: compact`). The daemon is keyed by session ID, so:

- Never register `claude-hook` for `Setup`; it would start another daemon for the
  wrong ID. Plain setup scripts can run there. `Setup` runs
  `bash devinfra/claude/web_setup_hook.sh` to reinstall devtools.
- Claude-managed shims and the session Bazel rc live in
  `~/.claude/session-env/<session_id>/`. The daemon socket, PID, stderr log and
  startup backoff marker live in `/tmp/claude-hd/<session_id>/`.
- The statusline reads Claude Code's stdin payload in memory and does not persist it.

## Claude Code telemetry

From Claude Code's native exporter; the Rust daemon emits no OTLP (the profile `otel`
field is ignored).

- **Local machines**: the native exporter sends to `https://alloy-otlp.allegedly.works`
  with an `otelHeadersHelper` reading the SOPS token ([Nix config](../../nix/home/claude_code/default.nix)).
- **Web and Haku**: export to `http://127.0.0.1:4318`; the OTLP forwarder adds
  the bearer from `DUCKTAPE_OTEL_BEARER_TOKEN` or the mirrored
  `alloy-otlp-bearer` Secret ([cluster Secret](../../cluster/k8s/agents/alloy-otlp-bearer/)).
- **Token source**: the `authentik-jwt-rotation` CronJob writes a
  proxy-scoped JWT to `secrets/alloy-otlp-bearer-token.yaml`, which `cli_env.sh`
  and `web_env.sh` decrypt and export. Until its first success, the file is
  absent and setup warns.

Rationale and hosted-env variables: <plans/transcript_collection.md>. Archive past
cloud sessions with <session_export/README.md>.

## Web Setup

Configure the Claude Code web UI, install mode, telemetry and secret handling using the [web setup guide](docs/web_setup.md).
