# Hosted K3s snapshot preflight, November 3–4, 2026

[Proposed trial](../plans/snapshot-reuse/README.md) · [Save policy and eligibility](../docs/service_reuse.md#current-configuration-and-the-save-policy-change)

## What ran

Frozen source [#14133](https://github.com/agentydragon/ducktape/pull/14133), merge `52421a86166798d31941a11f988a30759ce51485`. The [merge](https://app.buildbuddy.io/invocation/3b9e84f6-5173-52be-a86a-f3a308352fb5) and [descendant](https://app.buildbuddy.io/invocation/fbe855f0-f21b-56e9-929e-e634fcff5b06) reused all 1,779 test results. Neither ran a new K3s action.

- **Forced saves.** [VM action](https://app.buildbuddy.io/invocation/f64ca131-d578-5607-931d-8e0d694d1f88) — recycling, remote eligibility, `newest`, `always`, no `GIT_*` environment names. [Parent RemoteBazelRun](https://app.buildbuddy.io/invocation/a48b0afd-6ffb-4c68-aeb8-d94fbf60c27b) — `always`, branch and default branch `devel`, 8 units and 100 GB. Outer CAS `bb-snapshot` / BLAKE3, inner empty instance / SHA256.
- **Save policy unset.** [PR CI](https://app.buildbuddy.io/invocation/8a8caf0c-e3e8-54d4-a4f3-76a13f666912) — Pod, MCP and VM commands retained `newest`, recycling and remote permission. MCP reused K3s, completed cleanup and reported no remote-save intent. Pod restored a clean marker with matching fingerprint but **rebuilt K3s**. The prior task had a warm receipt and completed cleanup. Its marked process was absent or a zombie on reattach. Cause unknown. Retain the health check and cold fallback.
- Inspected commits `3322903165489aaa79e98d373027ac44665c2d5f` and `9615f8e1b25d5183fbcebcb795e88c25d07d1826` matched the merge's macro, stack helper, Pod suite and `.bbrc`. [Earlier latency populations](https://github.com/agentydragon/ducktape/blob/d1524439bfc4152af66a813a6d6ce13be724ca9d/latency/index.html) predate the change. These observations cannot establish a latency or provider-load improvement.

## Evidence limits

Execution lists, inline and exact ExecuteResponse reads and advertised Action/Command CAS reads worked. Keep raw records private.

`savedLocalSnapshot` and `savedRemoteSnapshot` record [decisions](https://github.com/buildbuddy-io/buildbuddy/blob/e79378aab31f690ed0315e5f502e39b1db410e9a/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L3201-L3204) before [post-completion reporting](https://github.com/buildbuddy-io/buildbuddy/blob/e79378aab31f690ed0315e5f502e39b1db410e9a/enterprise/server/remote_execution/executor/executor.go#L325-L345), which is separate and feature-gated. `snapshot_saved_bytes` counts uncompressed chunks. Neither that count nor action-output uploads measure snapshot wire bytes. Publication counts and transfer remain unknown.

At [upstream e79378a](https://github.com/buildbuddy-io/buildbuddy/commit/e79378aab31f690ed0315e5f502e39b1db410e9a), [read policy](https://github.com/buildbuddy-io/buildbuddy/blob/e79378aab31f690ed0315e5f502e39b1db410e9a/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L4559-L4568) defaulted to `local-first`. The [24-hour fallback age](https://github.com/buildbuddy-io/buildbuddy/blob/e79378aab31f690ed0315e5f502e39b1db410e9a/enterprise/server/remote_execution/snaputil/snaputil.go#L28-L69) concerns [Git fallback refs](https://github.com/buildbuddy-io/buildbuddy/blob/e79378aab31f690ed0315e5f502e39b1db410e9a/enterprise/server/remote_execution/snaploader/snaploader.go#L165-L192). Branchless K3s tasks had none. The hosted revision, service overrides and alert budget were unknown.
