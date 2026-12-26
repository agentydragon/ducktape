# Haku CLI delivery

**First check the current gap.** In each selected [runtime](runtime_options.md),
verify `haku` on `PATH` against `haku-state:memory/procedures/run.md`.
Trace the launcher, interpreter and imports for readers and validators.
If one command already works everywhere under the intended restrictions,
document that entry point in the procedure and retire this plan.
[July observations](../runtime/claude_web_env/debug/2026_07_21_cli.md).

## Constraints

- Operator wants **one delivery path** for readers and validators. Keep Bazel
  in CI. Prefer unchanged egress. Check the [web allowlist](../runtime/claude_web_env/README.md),
  [sandbox](../docs/security.md#agentplane-egress-fence) and
  [GitLab runner](../../cluster/cdk8s/haku_gitlab_ci/README.md) independently.
- Keep private builds in-cluster. Never publish Haku-controlled bytes through
  public CI or caches, even from a directory currently free of personal data.
  [Destination trust](../docs/security.md#doctrine) applies to source,
  binaries and build outputs.
- Verify [`agent-haku`](../../nix/flake/packages.nix) in the
  [web installer](../runtime/claude_web_env/env_setup.sh). Its
  [Attic bootstrap target](../../devinfra/ci/nix_attic_targets.nix) is
  **public**. Check [Managed Agents’ image](../runtime/x/managed_agent/self_hosted/nixos.nix)
  and [Agent Framework tools](../runtime/x/agent_framework/PLAN.md) separately
  if adopting either.

## Compare delivery options

Keep the choice open. Recheck the [schema dependencies](../runtime/claude_web_env/debug/2026_07_21_cli.md#cli-dependencies)
before costing a move.

| Candidate                                     | Tradeoff to test                                                                                                                                                                                     |
| --------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Private `tools/haku` + bootstrap link         | Self-managed. Expose a stable Python environment or accept coupling to the `fastmcp` wrapper format                                                                                                  |
| Reviewed Ducktape package in the Nix closure  | Share [Attic publication](../../.github/workflows/nix-attic-push.yml). Review and separate publishable code first. Moving the schema can require UI changes and operator review of every schema edit |
| Private Nix closure in GitLab CI              | Keep tooling and schema together. Establish Nix builds, restricted storage, cache trust and authenticated substitution in every runtime                                                              |
| Private Bazel `py_binary` bundle in GitLab CI | Reuse CI targets. Ship interpreter and runfiles, account for size and test the same access restrictions                                                                                              |

Check cold startup with empty caches, a schema change across CLI and UI,
and a missing dependency under normal egress. Verify the artifact and logs
are readable only by intended consumers.
