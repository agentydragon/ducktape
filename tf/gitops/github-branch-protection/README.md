# GitHub Branch Protection

[Rulesets](main.tf) for `agentydragon/ducktape` only.

- `default-branch-protection`, on `refs/heads/{devel,main}`. Require a PR, linear history
  and all checks. Zero required approvals. Block deletion and force pushes.
- `rendered-branch-protection`, on [`refs/heads/rendered`](../../../cluster/rendered/README.md).
  Block deletion and force pushes for everyone, with no bypass actor. Direct fast-forward
  pushes stay open to its writers.

## Required Checks

On `default-branch-protection`. Required check names must match GitHub exactly.

- `bazel-ci / Test & Build`
- `Lint and syntax checks` includes Gazelle drift.
- [`Build artifacts + imports check`](../../../.github/workflows/nix-wheel-check.yml)
  checks Nix artifacts and imports.
- [`rendered-manifests / Result`](../../../cluster/rendered/README.md#the-pull-request-check)
  requires the rendered manifest diff to be published.

[Crossplane Workspace](../../../cluster/cdk8s/github_branch_protection.py)
uses [PostgreSQL schema `github_branch_protection`](https://github.com/agentydragon/ducktape/blob/rendered/cluster/generated/github-tf/crossplane-github-branch-protection/crossplane-github-branch-protection.k8s.yaml), default workspace,
`deletionPolicy: Orphan`. Flux prunes resources in
`crossplane-github-branch-protection` from the shared `github-tf`
`ExternalArtifact`. `flux-system/github-secrets-sync-pat` needs
Administration read/write for rulesets.

## Bypass Actors

On `default-branch-protection`.

- `RepositoryRole` 5 — admin, including automations acting as the owner.
- `Integration` 3590331 — [`ducktape-automation`](../../../secrets/ducktape_automation.README.md)
  for workflow and Flux automation writes. Built-in `github-actions`
  was unavailable as a bypass actor on the personal repository.

The [bootstrap source](../../../cluster/docs/bootstrap_dependencies.md#git-source-authentication-boundary)
reads anonymously. It cannot depend on the App Secret that Flux decrypts.

## GitHub Plan Limits

The `evaluate` trial returned the following error. Before activating,
verify check names on a real PR head and review bypass actors.

```text
422 "Enforcement evaluate option is not supported on this plan. Please upgrade to Enterprise"
```

For private `agentydragon/gaffer-private`, both rulesets and classic
protection returned this error on the former Free plan.

```text
403 Upgrade to GitHub Pro or make this repository public to enable this feature.
```

Keep Gaffer private. [Protection and merge decisions](../../../agentplane/plans/gaffer_private_push.md#main-branch-merge-policy)
remain separate from Ducktape's ruleset.

## Remaining Cleanup

- Owner — remove Ducktape deploy key `147499513` after confirming no
  remaining users. [#24897](https://github.com/agentydragon/ducktape/pull/24897)
  retired the files. GitHub still listed write access on 2026-12-25.
- Verify private personal-repo push protection availability. Enable or
  explicitly decline it for Gaffer.
