---
name: update_deps
description: >
  Audit Ducktape's dependency pins, batch routine upgrades into one CI run, and maintain
  tested, mergeable PRs. Use for scheduled updates or a repository-wide
  renovation, including conflict resolution and CI follow-through.
---

# Dependency updates

Own the set of updates through maintainer handoff. On a resumed run, read the
existing dependency PRs and their blockers first. Use an isolated worktree if
the user's checkout is dirty.

## Inventory the pins and their owners

Start with the [Renovate dashboard](https://github.com/agentydragon/ducktape/issues/976).
For a repository-wide audit, walk the tracked manifests, build modules, images,
charts, CI tools, Nix inputs and manually versioned downloads as well. Include
nested environments and pins Renovate misses (for example, OpenTofu and its
provider mirrors). Reconcile this inventory with existing PRs before opening more.

Read the applicable `AGENTS.md` and identify the declaration that selects each
version, its consumers, and the lockfiles or generated files that follow it.
[ActivityWatch](https://github.com/agentydragon/ducktape/blob/devel/third_party/activitywatch/AGENTS.md) and
[CLIProxyAPI](https://github.com/agentydragon/ducktape/blob/devel/third_party/cli_proxy_api/AGENTS.md) specify how to
follow their selected upstream release. Record that ownership once per family.
Test-harness pins can also intentionally lag production (see the root
[testing guidance](https://github.com/agentydragon/ducktape/blob/devel/AGENTS.md#testing)).

## Choose what the maintainer will review

Read the release notes or commit range for each proposed bump. Review changes
against the features, configuration and deployment this repo actually uses.
Record the release link and relevant fixes, deprecations or changed behavior.

When upstream changes observable behavior, use Ducktape's
[consumer scope](https://github.com/agentydragon/ducktape/blob/devel/AGENTS.md#changes)
to check callers, documented contracts and operator workflows before adding compatibility code.
Adopt a clearer upstream default when it serves those needs. Update tests to
assert the outcome callers need. For example, if a delete tool stops wrapping
a successful empty result in JSON, test that it deletes the requested item
and reports success. If a caller reads the old payload, migrate it or preserve
its contract. If the tradeoff is unclear, show the maintainer the old and new
behavior, who is affected, and which option you recommend.

Start with the largest plausible batch of routine upgrades, potentially the
entire eligible inventory. For example, update compatible Rust crates and Go
modules together, regenerate each affected lockfile once, and open one PR for
the first full CI run. A passing batch is the review unit. Keep a runtime and
its generated code, ABI peers, and other coupled updates together throughout.

If the batch fails, read the failing job first. Reproduce the failing target
on the base when attribution is uncertain. For a dependency regression, use
the failure to select the likely updates and rerun that target on subsets in a
scratch worktree. Bisect by compatibility group if the culprit is unclear,
including testing combinations when upgrades pass separately. Reserve full CI
for the proposed merge. Remove the implicated group from the batch, regenerate
the locks, and run required CI on the remaining upgrades together. Use the
green batch as the first mergeable PR and stack the harder upgrades above it
as their fixes become ready.

Separate a migration up front when it needs an independent decision about
APIs, authentication, storage, rollout or toolchains. For charts and operators,
inspect CRDs, Kubernetes minimums, bundled stores, PVC identities and upgrade
ordering. Describe data migrations and rollback constraints even when CI passes.

On resumption, look for an existing batch PR before rebasing individual bumps.
Compare its actual resolved versions and consumer changes with the smaller PRs.
When the batch passes and covers a smaller PR, link the evidence and close the
superseded PR. Carry any missing changes into the batch or a focused follow-up.

### Cross-ecosystem version compatibility

Some dependencies are declared in multiple ecosystems (pip, Bazel, Nix) and
their versions must remain compatible. When updating any of these, verify all
declarations.

**Protobuf** is the primary example:

| Ecosystem           | Declaration                                                       | Current pin / role      |
| ------------------- | ----------------------------------------------------------------- | ----------------------- |
| Bazel root          | `MODULE.bazel`: `protobuf` module                                 | `36.2`                  |
| Bazel nested        | `devinfra/claude/web_env/re/environment_manager/src/MODULE.bazel` | `36.2`                  |
| pip root            | `pyproject.toml` / `requirements_bazel.txt`                       | `protobuf==7.36.2`      |
| pip Tana            | `tana/litellm_proxy/requirements.in` / `.txt`                     | `protobuf==7.36.2`      |
| Nix stable          | `nixpkgs` input on `nixos-26.05`                                  | Python runtime `7.34.1` |
| Nix unstable/master | `nixpkgs-unstable` / `nixpkgs-master` inputs                      | Python runtime `7.36.2` |

**Rule**: a Python protobuf runtime must be at least as new as the generated
Python code loaded in that same environment. Root Bazel `py_proto_library` code
uses the root pip runtime, so bump their versions together. Tana has a separate
pip hub; its runtime pin is aligned here but does not load root Bazel gencode.
The nested environment-manager module has its own Bazel build and Go protobuf
runtime; its Go module version is a different release series.

Stable Nixpkgs' Python closure is separate and uses its own `7.34.1` runtime;
the pinned stable protoc is `34.1`. It does not consume root Bazel-generated
Python code. If a future Nix package includes that code, update the runtime
in that package's Python closure before shipping it. Verify each consuming
environment when proposing a protobuf update and note the versions in the PR.

## Build and diagnose

Use the repository's [lockfile workflows](https://github.com/agentydragon/ducktape/blob/devel/devinfra/docs/lockfiles.md) and regenerate
from the owning declarations. For digest-pinned images, update the tag and
digest together. Let required PR CI validate the published commit. Add focused
checks for behavior it misses, for example a chart upgrade rendered with
deployed values or a changed authentication flow. For intentional snapshot
changes, [regenerate on RBE](https://github.com/agentydragon/ducktape/blob/devel/devinfra/docs/syrupy_snapshots.md) and review the diff.

Inspect failing jobs and their underlying BuildBuddy invocations. Compare with
the base when attribution is uncertain. Before launching another expensive run,
check the original invocation's status. After a rebase, reuse focused evidence
when its relevant inputs and consumers are unchanged, and verify required CI
on the new head.

When multiple PRs hit the same failure, confirm the signature and link them to
one diagnosis. Send a reproducible fixture or infrastructure fix when available.
For a confirmed flaky upstream package test in a Nix build, disable that
package's Nix test phase and retain import checks and first-party tests.
Record concrete blockers with a failing target, invocation, exact error or
upstream incompatibility and the affected consumers. Revisit them when the
relevant input changes.

## Maintain merge readiness

Whenever required checks finish, a base moves, or the maintainer merges a
predecessor, refresh the PR's current head, intended base, mergeability, draft
status and outstanding blockers. For an eligible draft with passing required
checks and a clean merge against its intended base, **mark it ready for review**.
Record the specific reason for any remaining hold.

When separate review units conflict, build on a green predecessor using
[native GitHub stacks](https://github.com/agentydragon/ducktape/blob/devel/devinfra/skills/github_stacks/SKILL.md). Keep ready work ahead of
blocked drafts. Rebase agent-owned PR branches with `--force-with-lease`,
verify stack membership and base after publishing, and check CI on rewritten
heads. Leave merging to the maintainer.

## Handoff and resumption

Keep the inventory and decisions in the relevant PR descriptions so the next
run can resume. For a batch, list packages, old/new versions, changelog links,
and CI or focused evidence (including source probes where used). For a
migration, describe the local change, affected consumers and remaining rollout
work. Link related PRs and shared blockers.

Account for every candidate: current, intentionally pinned (with its owner or
reason), merged, ready to merge, awaiting a named check, or held for a specific
evidenced reason. While babysitting PRs, follow pending checks through to a
readiness decision. Tell the maintainer when work becomes mergeable, a conflict
is repaired, a material failure is found, or a decision needs their input.
