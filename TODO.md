# Repository TODOs

## LSP in Claude Code

- [ ] Configure Python LSP (pyright) similarly to rust-analyzer — investigate whether pyright supports repo-local config files that Claude Code's LSP client would pick up, or if the marketplace plugin's default behavior already works with this Bazel repo. See <devinfra/rust/LSP_NOTES.md> for the approach used with rust-analyzer.

## Linting

- [ ] Consider a standard XML formatter and linter, including D-Bus introspection validation for the GNOME extensions.

- [ ] Catch **over-declared** `ts_library`/`js_library` deps. Under-declaration already fails the
      build — `ts_library` compiles each target's srcs as its own program against its deps' `.d.ts`,
      so a missing dep is a TS2307 — but a dep nothing imports is invisible, and it widens the
      action's inputs and its cache key. No repo check covers it today. Evaluate dependency
      generation as part of the [TypeScript build refactor](#typescript-build-refactor).

## TypeScript build refactor

**Operator direction, 2026-11-19.** Compare alternatives before choosing a build layout or generator.
Target granularity, dependency declarations, generated inputs, lint and tests constrain each other.

- [ ] Spike alternatives on the same representative slice. Compare the
      [Aspect Gazelle JS extension](https://github.com/aspect-build/aspect-gazelle/tree/main/language/js),
      simpler handwritten rules or macros, and coarser package or feature targets against the current
      setup. Include generated inputs, assets and tests. Measure manual edits, net maintained code
      including overrides, affected-target precision and test coverage. Review the results before
      selecting a tooling or layout change.

## AWS

- [ ] Consider keeping a persistent AWS admin credential in user-level SOPS (readable by
      agentydragon's machine keys, like `ducktape.sopsEnv`). Hand-provisioned IAM changes, such as
      the Route 53 policies in <cluster/docs/dns_automation.md>, currently need an interactive
      `aws login`; the cluster's own Route 53 keys are deliberately not user-decryptable.

## System Configuration

- [ ] Add to small laptop installation: nmap, other hacking tools
- [ ] Start Signal minimized (difficult: settings in encrypted sqlite)
- [ ] Combine ActivityWatch + HALinuxCompanion to report: session events (login/logout, lock/unlock, suspend/resume), battery charge level, and other device telemetry

## Agent scratch in `/tmp`

- [ ] Enforce the <AGENTS.md> § Environment **Scratch** rule (one `${TMPDIR:-/tmp}/<slug>/` dir per
      task) for tools that ignore instructions. On wyrm2 (2026-10-29), about 3,900 top-level
      per-task dirs (`claude-*`, `tana-*`, `openclaw-*`, `tmp.*`, …) held 318 G, next to 6,200
      loose files. Nothing scopes or ages them apart from the 14d `/tmp` rule. Candidate levers:
  - Codex (<nix/home/codex/default.nix>): `exclude_slash_tmp = true`, plus
    `shell_environment_policy` setting `TMPDIR=/tmp/codex-<uid>`. Hard-coded `/tmp/x` paths then
    fail inside Codex, and `/tmp/ducktape-worktrees` needs to be a writable root.
  - Claude Code: export `TMPDIR=<session scratchpad>` from the session-start hook
    (<devinfra/claude/claude_hook>) via `$CLAUDE_ENV_FILE`. Today all sessions share
    `/tmp/claude-<uid>`.
  - Once the roots exist, give them their own short tmpfiles age (e.g. `bcmBM:3d`).

## Build System

- [ ] Extend trusted fork CI to `main` if it becomes an active PR target. Branch protection
      requires checks there, but <.github/workflows/trusted-fork-pr-ci.yml> currently
      replaces fork checks only for `devel`; keep this deferred while `main` is unused.
- [ ] Report `bb remote build`'s missing local BEP-file uploads upstream. Reproduction and prior review: <devinfra/buildbuddy/debug/bb_remote_peers_exhausted.md>. Publication-fetch migration: <devinfra/ci/TODO.md>.
- [ ] Migrate all Python packages to Bazel monorepo style (colocated tests and flat package structure)
- [ ] Pre-commit lint for <devinfra/ci/image_targets.json> completeness: fail if any in-cluster `oci_image` target lacks an entry, and warn on entries whose `target` label points at a non-existent target. Would have caught `airlock`/`fc-vm-pod`-style coverage gaps during the runner-side push rewrite (PR #1290). Easiest implementation: extend `//devinfra/ci:test_plan_image_pushes` to run `bazel query 'kind("oci_image_rule", //...)'` and diff it against `load_images`.
- [ ] Decide whether to reuse, rotate, or delete `secrets/shared/gaffer-private-fetch-pat.yaml`.
      The [deployed private-cache path](nix/docs/private_flake_inputs.md) no longer uses it.
- [ ] Revisit Bazel repository-content caching after the Bazel upgrade: evaluate BuildBuddy or another backend for the experimental remote repository-content cache; measure wyrm2 local-cache hits after deployment and test the known output-base symlink cases on Bazel 9; then decide whether to explicitly configure it on my other developer machines. Account for wyrm2's 100G repository-cache mount and age-only garbage collection.
- [ ] Package `hetzner-vnc-screenshot` with its skill as an independently released tool.
- [ ] Pick and adopt one naming convention for first-party Rust crates. Today a `rust_library`
      for `foo/bar/baz/quux.rs` is just `quux::Whatever` unless the BUILD sets `crate_name`. Crate
      names are single identifiers, so `foo::bar::baz::quux` paths are impossible. Candidates:
      derive `crate_name` from the package path in a small macro (precedent: `claude_hook_config`), or enable
      `@rules_rust//rust/settings:rename_first_party_crates` workspace-wide. Per-dependent `aliases`
      and facade re-export crates conflict with STYLE.md's aliasing rule (a facade also defeats
      incremental compilation). Pressing since debundle's 2026-11-26 crate split minted many small crates.

## Dependency patch retirement

- [ ] Remove the two `rules_tf` provider-mirror exit-code patches after [rules_tf PR #28](https://github.com/yanndegat/rules_tf/pull/28) merges; the other `rules_tf` patches (`exclude_dotterraform`, `tflint064_config`) are separate fixes.
- [ ] On the next OpenClaw bump, re-audit the remaining local `2026.9.5` dist patch: retire it only after both images build and the corresponding Nix-mode, plugin, and startup contracts are proven against upstream.

## Skills

- [ ] Decide how `skills/frontmatter_validation.py` should handle `allowed-tools`. `skills/AGENTS.md` requires explicit user approval before adding it, but enforcement needs a policy that distinguishes approved exceptions from accidental permission grants.

## Terraform

- [ ] Unify manual `tofu` runs with Bazel-managed providers. Currently manual `tofu plan/apply` resolves providers independently from the `tf.download(mirror={...})` pins in `MODULE.bazel`. Create a wrapper (script or `bazel run` target) that sets `TF_CLI_CONFIG_FILE` pointing at the Bazel-fetched filesystem mirror (`<output_base>/external/@tf_toolchains/mirror/`), so manual runs use the exact same provider versions as `bazel test`.

## Renovate Coverage gaps

Already covered (verified on dashboard; the first three by built-in managers):

- `bazel-module`: `bazel_dep()` AND `oci.pull()` blocks in MODULE.bazel (both tags and digests)
- `terraform`: `required_providers` version constraints in `.tf` files
- Container images in k8s manifests, Dockerfiles, etc.
- `tf.download(mirror = {...})` exact pins in `MODULE.bazel` — the authoritative provider versions for hermetic Bazel builds, which the loose `>=` constraints in `.tf` files can drift from. Covered by the `terraform-provider` regex custom manager in `renovate.json5`, which matches each `"name": "owner/repo:x.y.z"` entry.

Not covered — need custom regex managers or restructuring:

- [ ] OpenTofu `version` in `MODULE.bazel`'s `tf.download` — a sibling key of the covered `mirror` map, so the mirror manager's shape does not match it.
- [ ] `tfdoc_version` and `tflint_version` in `MODULE.bazel`
- [ ] Talos installer/imager versions — the `var.talos_version` and `var.proxmox_talos_version` defaults in `cluster/terraform/main/variables.tf`, and the `factory.talos.dev/metal-installer/<schematic>` image URLs they interpolate into. The `siderolabs/talos` provider pin is covered (by the `terraform` manager's `~> 0.11.0` in `cluster/terraform/main/terraform.tf` and by the mirror manager above); these are not.

### LLM-powered update summaries

- [ ] Add a scheduled GitHub Action that collects open Renovate PRs / dashboard state and produces an LLM-generated summary of breaking changes, notable features, and update recommendations. Options: `actions/ai-inference` (free, single LLM call, action must pre-fetch changelogs) or Copilot coding agent (assign `@copilot` to issue, agent can browse, costs premium requests). Consider storing verbose LLM-facing context on a branch to enable incremental analysis across runs.

## Telegram export

- [ ] Make `tgarchive/tg_backup.py` incremental. Today every run re-reads each chat's whole history and
      rewrites `messages.json`. Fetch only messages newer than the highest saved ID (`min_id`) and merge
      them into the existing file. Edits and deletions to old messages are not seen by this approach;
      decide whether that matters before building it.

## Agentplane config proto migration: steps 2 and 3

Roll per field: 1 expand (landed; gate SHAs below) → 2 producers (cdk8s, `fixture_chart.py`, test fixtures) write
the new form → 3 reserve the old field, drop its fallback reader and both-set rule. Sites:
`git grep -n 'CLEANUP(added 2026-12-1' -- 'agentplane/**/*.proto' 'agentplane/**/*.go'`, plus `deprecated = true` in
`agentplane/**/config.proto`.

**Gates.** Step 2: the step-1 SHA is an ancestor of every reader's deployed image
(`kubectl -n agentplane-staging get deploy -o jsonpath=…` → `devel-<date>-<sha>`;
`git merge-base --is-ancestor <step-1> <sha>`). Readers in Sandbox images (Environment Runtime, egress sidecar,
Firecracker launcher; the peertls `Security` message reaches them) also wait for no running Sandbox older than step 1.
Step 3: step 2 changes only producers, so not the step-2 SHA in an image. Gate on: the step-1 SHA in every reader's
running image (as above), the live ConfigMap (or other deployed settings) carrying only the new form, and no producer
on devel writing the old form. Old form never written → step 3 directly on the same gate.

- [ ] **App** (`app/config.proto`, `app/public_config.proto`)
  - [ ] Duration siblings (`*_timeout_s`, `egress_admin_timeout`, `shutdown_timeout`, `Oidc.*_seconds`,
        `EnvironmentServicePeer.request_timeout_s`, `idle_suspend_after_seconds`; the last also needs the frontend
        reading `idle_suspend_after`): step 2, gate `fbd5272058`.
  - [ ] `log_levels` → `log_level`: step 3, never written; gate `9dc17d1075`.
  - [ ] `ActionFederation.mode`, `token_endpoint` → `exchange`/`direct`: step 2, gate `b74e4af1b6`.
  - [ ] `login_token_profile`, `token_profile` → `login_profile`, `profile` (also `OperatorOidc.token_profile` in
        `identity/operator/config.proto`): step 3, gate step 2 `f09677bde3` (#25605) deployed.
- [ ] **Action Service** (`action_service/config.proto`)
  - [ ] `direct_wait_seconds`, `argument_pattern_budget_seconds`, `ServicePeer.request_timeout_s` → Duration:
        step 2 in progress (#26153), gate `edea63138b`.
  - [ ] `Executor.max_timeout_seconds` → `max_timeout`: blocked on protovalidate-py — no both-set rule, since
        `has()` reads an unset field of a map value as set (comment on `ActionGroup`).
  - [ ] `Executor.kind` → `executor_kind`: step 1 in progress (#26159).
  - [ ] AC3 `McpServer` `client_id`/`client_id_file`/`use_shared_cimd` → `oneof client`: not started (step 1);
        blocked on protovalidate-py.
- [ ] **MCP edge** (`mcp_edge/config.proto`): `*_seconds` → Duration: step 2, gate `5bfe00784e`.
- [ ] **Policy Controller** (`policy_controller/config.proto`)
  - [ ] `binding_sweep_interval_seconds`, `EnvironmentServicePeer.request_timeout_s` → Duration: step 2 in
        progress (#26154), gate `edea63138b`.
  - [ ] Flat Kubernetes fields (`kubernetes_enabled`, `subject_namespaces`, `accounts_namespace`,
        `environment_service`, `workload_issuer`, `workload_namespaces`) → `kubernetes`: step 2, gate `f7893cc200`.
  - [ ] `workload_reader_namespaces` → `workload_reader_scopes`: step 2, gate `d5ff65c802`.
- [ ] **Notification Service** (`notification_service/config.proto`)
  - [ ] `request_timeout_s` → Duration: step 3 for the top level and `session_dispatcher` in progress; `github`'s
        goes with the flat GitHub App fields below.
  - [ ] Flat GitHub App fields (`async_receipts` … `webhook_timeout`, incl. `wake_mode`/`wake_policy`) →
        `github.app`: step 3 (reserve all flat App fields, both wake forms included), gate step 2 (#25691) deployed.
  - [ ] `fact_retention[_hours]`, `raw_body_retention[_hours]`, `retain_*_indefinitely` → `retention`: step 2,
        gate `4fd0bb9920`.
- [ ] **Session Dispatcher** (`session_dispatcher/config.proto`): `*_seconds` → Duration: step 2, gate `c2fcc2934d`.
- [ ] **Environments** (`environments/config.proto`): `*_s`, `ResourceMetrics.*_seconds` → Duration: step 2,
      gate `c97ee25c46`.
- [ ] **Environments** `IdentityClaims.mode` → `enabled`/`disabled` oneof: step 1 in progress (#26166); step 2
      (`sandbox_controller.py` writes `enabled`) once every `environments` pod runs step 1.
- [ ] **History** (`history_service/config.proto`)
  - [ ] `*_s` → Duration: step 2 in progress (#26148), gate `da2a898c4b`.
  - [ ] `http_body_retention` → `retain_http_bodies`: step 2, gate `49d6ef864b`.
- [ ] **LLM ingress** (`llm_ingress/config.proto`)
  - [ ] `log_levels` → `log_level`: step 3, never written; gate `cdcab0a6f0`.
  - [ ] `central_sampler_identity_callers`: step 2 (stop writing) in progress (#26156), gate `d1767f0b1a`; then reserve.
- [ ] **Egress proxy** (`egress/config.proto`; readers also in `cluster/cdk8s/{haku_gitlab_ci,public_coder}`)
  - [ ] `*_seconds`, `decision_retention_days` → Duration: step 2, gate `07a3fd59c2`.
  - [ ] `github_author_timeout[_seconds]`, `github_stack_pr_lookup_parallelism`, `FeatureGates.github_api` →
        `Settings.github_api`: step 2, gate `83777d0136`.
  - [ ] `log_levels` → `log_level`: step 3, never written; gate `920a5d7a90`.
- [ ] **Sandbox-image readers**: each waits for no running Sandbox older than its gate.
  - [ ] Egress sidecar (`egress/sidecar/config.proto`): `*_seconds` → Duration, gate `6fd20062bc`;
        `ProxyTransport.mode`, `ProxyAuth.mode` stop being written, then reserve, gate `a07ff91c88`.
  - [ ] Environment Runtime (`env/config.proto`): `log_level` → `runtime_log_level`, gate `ea1f1b6bfd`;
        `CodexReadiness.*_ms`, `NativeExecutionLimits.*_retention_seconds` → Duration, gate `891959a90a`.
        `Executor.owner.kind`, `socket` → `companion`/`systemd` oneof: step 1 in progress (#26170); step 2 waits for no
        running Sandbox from before step 1.
  - [ ] peertls `Security.mode`, `tls` → `mtls`/`insecure` (`net/peertls/config.proto`): step 2,
        gate `1bc750e4d5`.
- [ ] **Sampler** (`sampler/config.proto`)
  - [ ] `*_seconds`, `*_ms`, `*_s`, `Model.response_header_timeout_seconds` → Duration: step 2, gate `da2a898c4b`.
  - [ ] `provider_capacity_retry_window_seconds` → `provider_retry_window`: step 2 in progress (#25677).
  - [ ] `context_compatibility_groups` → `context_compatibility_route_groups`: step 2, gate `0b3663f9eb`.
  - [ ] `keep_http_bodies_after_export`, `omit_http_body_capture` → `http_body_capture`: step 2, gate `3522117336`.
  - [ ] `gateway_target`, `gateway_tls`, `direct_executor_*` → `executor` oneof: step 2 in progress (#26174), gate `e00a399ff6`.
  - [ ] `Auth.type`, `credential`, `credential_file` → method oneof: step 2, gate `aa11f5ed33`.
  - [ ] `AnthropicThinking.type`, `budget_tokens`, `block_binding` → mode oneof: step 2 in progress (#26198), gate `35c3aac60b`.
  - [ ] `exec_encoding`, `Responses.dialect`, `ChatCompactionReplacement.role` → `exec_tool_encoding`,
        `api_dialect`, `message_role`: blocked on protovalidate-py (CEL enum names); gate `05bf620921`.
- [ ] **Dispatcher API enum prefixes** (`session_dispatcher/dispatcher/api/session/session_dispatcher.proto`,
      buf lint `ENUM_VALUE_PREFIX`): `Coverage`, `SessionStatus.Materialization`, `SessionActivity.Unknown.Reason`,
      `SessionActivity.EnvironmentDown.Cause` gain prefixed aliases. Step 1 (#26167) declares them after the old
      names. Step 2 declares them first, so writers emit them; it also updates the CLI's `SESSION_MATERIALIZATION_`
      suffix, `test_native_facades.py` and SPEC/docs. Gate: step 1 in the deployed App image (it serves the frontend
      bundle, the only ProtoJSON reader; Go services exchange these over binary gRPC) and no tab on an older bundle
      (reload). Step 3 reserves the old names and drops `allow_alias`; protobuf-es then strips the shared prefixes,
      so frontend identifiers change. Gate: step 2 deployed. Keep `materializationLabel`'s old prefix: stored Action
      results hold the old names indefinitely.
- [ ] After the last Duration step 3: delete `protosettings.Duration`/`OptionalDuration` (`protosettings/duration.go`).

## Forgejo leftovers

Forgejo is deleted (#26022), data included. Remaining in-git cleanups:

- [ ] Rename the `flux-image-automation-forgejo` Kustomization, chart and output dir
      (<cluster/cdk8s/gitlab/image_automation.py>, GitLab image tracking only) to a GitLab name. Renaming the
      Kustomization moves its ImageRepositories/ImagePolicies to a new Flux owner: orphan + reapply, or
      accept a re-create.
- [ ] Rename `nix/home/modules/forgejo-ssh.nix` and the `ssh_keys/*-forgejo.{pub,sops.key}` per-host keys
      (`~/.ssh/agentydragon_forgejo_id_ed25519`): they now only configure `gitlab.allegedly.works`. Update
      `.sops.yaml` rules, host imports and the GitLab-side key registrations together.

## Repository

- [ ] Add an AGPL-3.0 `LICENSE` file at the repo root and standardize AGPL-3.0 license headers across source files (`README.md` declares AGPL 3.0, but there is no `LICENSE` file and headers are inconsistent)

## GitLab migration tail

Post-cutover gaps from the Forgejo-to-GitLab move:

- [ ] **haku-jupyter has no image.** haku-state's GitLab CI publishes `ui` and `anki`, but
      `registry-gitlab.allegedly.works/haku/haku-state/jupyter` has no tags, so `haku-sandbox/haku-jupyter` is in
      `ImagePullBackOff`. Publish it from haku-state's `.gitlab-ci.yml`.
- [ ] **Agentplane environment VM/Firecracker images are not on GitLab.** The devel `nix-images.yml` publish jobs for
      `agentplane-environment-{vm,firecracker}` (also `environment-tools`, `cpap-gateway` and
      `buildbuddy-kvm-worker-spike` container disks) hit the 60-minute job timeout while copying the image tarball
      (1.7 GiB for Firecracker) from `cache.allegedly.works` to the GitHub runner. Their GitLab repositories don't
      exist, so both ImagePolicies fail. `agentplane/env/images/{container-disk,firecracker-image}.nix` still name
      `git.allegedly.works/ducktape-ci/...`.
- [ ] **CPAP scheduled sync.** `cpap-sync` CronJob runs failed on 2026-12-16 and 12-17; last success 12-15. Find the
      cause and verify a scheduled push to GitLab `datasets/cpap-data`.
- [ ] **Thrive scrape.** Last success 2026-12-12; the 12-14 run failed on the expired Thrive session (Platform
      Sessions `502`). Import a fresh session at `sessions.allegedly.works`, then verify a scheduled run pushes to
      GitLab `datasets/thrive-scrape`.
