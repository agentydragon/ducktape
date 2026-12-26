# Repository TODOs

## Build System

- [ ] Extend [trusted fork CI](.github/workflows/trusted-fork-pr-ci.yml) to `main`
      if it becomes an active PR target. Branch protection requires checks there.
- [ ] Report [missing local BEP uploads](devinfra/buildbuddy/debug/bb_remote_peers_exhausted.md)
      in `bb remote build` upstream. [Publication fetch work](devinfra/ci/TODO.md#fetch-publication-artifacts-explicitly-from-buildbuddy).
- [ ] Catch missing and stale [image declarations](devinfra/ci/image_targets.json)
      in pre-commit. Compare in-cluster `oci_image` labels against
      [`load_images`](devinfra/ci/plan_image_pushes.py). Fail on omissions, warn on
      nonexistent labels. Regression cases include `airlock` and `fc-vm-pod` (#1290).
- [ ] Decide whether to reuse, rotate or delete `secrets/shared/gaffer-private-fetch-pat.yaml`.
      The [private cache](nix/docs/private_flake_inputs.md) no longer uses it.
- [ ] Evaluate remote repository-content caching with BuildBuddy or another backend.
      Measure [wyrm2](nix/home/hosts/wyrm2.nix) hits (100G mount, age-only GC) and
      test [Bazel 9 output-base symlinks](devinfra/docs/bazel_worktree_cache_sharing.md)
      before configuring other developer machines.
- [ ] Release `hetzner-vnc-screenshot` with its skill as a standalone tool.
- [ ] Migrate Python packages to flat packages with colocated tests.
- [ ] Standardize Rust crate names across packages, including the debundle split.
      Compare deriving `crate_name` from package paths (precedent `claude_hook_config`)
      with `@rules_rust//rust/settings:rename_first_party_crates`. Keep single identifiers.
      Avoid per-dependent aliases and re-export facades ([style](STYLE.md)).
- [ ] Make manual `tofu plan/apply` use the Bazel provider pins. Evaluate a wrapper
      setting `TF_CLI_CONFIG_FILE` to use the `tf.download` filesystem mirror.

## TypeScript build refactor

Compare on one representative slice before selecting a generator or layout
(operator direction, 2026-11-19).

- [ ] Compare current rules, [Aspect Gazelle JS](https://github.com/aspect-build/aspect-gazelle/tree/main/language/js),
      simpler handwritten rules or macros and coarser package or feature targets.
      Include generated inputs, assets, lint and tests. Review manual edits,
      maintained code including overrides, affected-target precision and coverage.
- [ ] Detect unused `ts_library` and `js_library` deps that widen action inputs
      and cache keys. Include dependency generation in the comparison.

## Dependency patch retirement

- [ ] After a release includes [rules_tf #28](https://github.com/yanndegat/rules_tf/pull/28),
      drop only the two mirror exit-code patches in [MODULE.bazel](MODULE.bazel)
      and rerun mirror validation.
- [ ] On the next OpenClaw bump, retire the [dist patch](openclaw/patches/openclaw-2026.9.5-dist.patch)
      only after both images build and upstream passes Nix-mode, plugin and startup checks.

## Renovate coverage gaps

- [ ] Extend [Renovate](renovate.json5) beyond the provider mirror to
      `tf.download`’s `version`, `tfdoc_version` and `tflint_version` in [MODULE.bazel](MODULE.bazel).
- [ ] Track [`var.talos_version`](cluster/terraform/main/variables.tf) and derived
      `factory.talos.dev/metal-installer/<schematic>` images separately from the provider.
- [ ] Schedule summaries of breaking changes, features and recommendations across
      Renovate PRs and dashboard state. Compare `actions/ai-inference` with prefetched
      changelogs against Copilot issue assignment with browsing and premium requests.
      Consider a separate branch for reusable analysis context.

## Agent scratch in `/tmp`

- [ ] Enforce [one dated directory per task](AGENTS.md#environment) under the
      [agent temp roots](nix/home/home.nix). On wyrm2, ~3,900 directories used
      318 G alongside 6,200 loose files (2026-10-29).
  - Evaluate [Codex](nix/home/codex/default.nix) `exclude_slash_tmp = true`.
    Check hard-coded paths and writable worktree roots.
  - Scope Claude’s `TMPDIR` per session via the [start hook](devinfra/claude/claude_hook)
    and `$CLAUDE_ENV_FILE`.
  - Evaluate shorter retention (e.g. `bcmBM:3d`) alongside the
    [leak reaper](nix/nixos/modules/tmp-leak-reaper.sh). Protect live sessions.

## Agent tooling

- [ ] Verify Claude Code’s Pyright plugin against Bazel imports. Add repository
      config if needed, following [rust-analyzer](devinfra/rust/LSP_NOTES.md).
- [ ] Decide how [skill validation](skills/frontmatter_validation.py) should
      distinguish explicitly approved `allowed-tools` exceptions from accidental
      grants under [skill policy](skills/AGENTS.md).
- [ ] Evaluate a standard XML formatter and linter, including GNOME D-Bus introspection.

## Agentplane config

- [ ] Choose a oneof for `McpServer` client identity
      ([AC3 alternatives](agentplane/action_service/config.proto)).
- [ ] In [Sampler CEL](agentplane/sampler/config.proto), replace integer comparisons
      for `exec_tool_encoding` and `api_dialect` when protovalidate-py resolves enum names
      (blocked on 2.2.0).
- [ ] If identity claims stay, unify MCP Edge’s mode and required timings and
      Session Dispatcher’s string, durations and CEL rules with
      [Environments’ enabled/disabled oneof](agentplane/controlplane/environments/config.proto).

For field migrations, deploy compatible readers first. Check the reader commit
is an ancestor of every running image and drain older Sandboxes for shared
settings (Environment Runtime, egress sidecar, Firecracker launcher). Then move
cdk8s, fixture charts and tests. Before reserving old fields and dropping fallback
readers and both-set checks, verify deployed settings and all `devel` producers
omit the old form. Producer-only changes need no new reader image.

## Agentplane API conventions

Adopt Google AIPs for gRPC and record deliberate deviations.

- [ ] Standardize pagination (158), including `ListActionRequests`’s `cursor` and `after_id`.
- [ ] Align duplicate-key handling in Action Service with replay elsewhere (155).
- [ ] Use per-RPC requests and responses (131–136), including
      `ReportProviderStatus(Subscription)` and `AppendMailboxMessageRequest.message`.
- [ ] Use enums for fixed sets (126), oneofs for exclusivity and resource names
      for Environment and Identity references (122).

## Agentplane service identities

- [ ] Once service boundaries settle, align SPIFFE IDs and presenters.
  - Environments uses `sandbox-controller`. Session Dispatcher serves as
    `session-dispatcher` and dials as `sessions`. Check unused `environments`
    and `runner-gateway` entries against Certificates.
  - Update [peer TLS](agentplane/net/peertls) `service_id.proto`, `ClientTLS.server_uri`,
    Go constants, CEL pins, cdk8s Certificates and settings, and tests.
    Rename the [`agentplane.runner_gateway.dispatcher` package](agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher.proto).

## Forgejo leftovers

- [ ] Rename [`flux-image-automation-forgejo`](cluster/cdk8s/gitlab/image_automation.py),
      chart and output directory for GitLab. Transfer Flux ownership of
      ImageRepositories and ImagePolicies by orphaning and reapplying, or accept recreation.
- [ ] Rename [GitLab SSH configuration](nix/home/modules/forgejo-ssh.nix),
      `ssh_keys/*-forgejo.{pub,sops.key}` and `~/.ssh/agentydragon_forgejo_id_ed25519`.
      Coordinate SOPS rules, host imports and GitLab registrations.

## GitLab migration tail

- [ ] Publish `registry-gitlab.allegedly.works/haku/haku-state/jupyter` from
      haku-state CI. Verify `haku-sandbox/haku-jupyter` recovers from `ImagePullBackOff`.
- [ ] Diagnose [CPAP sync](cluster/cdk8s/cpap_sync.py) failures and verify a
      scheduled push to `datasets/cpap-data`. December 2026 Jobs failed on 16–17
      and 23–25, with successes on 18–20.

## System configuration

- [ ] Evaluate storing a persistent AWS admin credential in user-level SOPS
      for manual IAM work such as [Route 53 policies](cluster/docs/dns_automation.md).
      Preserve cluster key isolation. Current access requires `aws login`.
- [ ] Add nmap and other hacking tools to the small laptop installation.
- [ ] Start Signal minimized. Account for settings in encrypted SQLite.
- [ ] Combine ActivityWatch and HALinuxCompanion for session, lock, suspend,
      battery and other device telemetry.

## Telegram export

- [ ] Decide how to handle edits and deletions before making [backup](tgarchive/tg_backup.py)
      incremental. Fetch newer messages with `min_id` set to the highest saved
      per-chat ID and merge into `messages.json`.

## Repository

- [ ] Add the AGPL-3.0 `LICENSE` declared in [README](README.md) and standardize source headers.
