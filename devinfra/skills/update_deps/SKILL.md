---
name: update_deps
description: >
  Audit Ducktape's dependency pins, batch routine upgrades into one CI run, and maintain
  tested, mergeable PRs. Use for scheduled updates or a repository-wide
  renovation, including conflict resolution and CI follow-through, and to remove
  custom patches and Nix build recipes that upstream has made unnecessary.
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

Take releases that have been out for at least three days, unless they fix a
security problem that affects us. Read the release notes or commit range for each
proposed bump, including the versions it skips. Review changes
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

### Remove patches and recipes upstream has caught up with

Every patch and custom build recipe we maintain makes each later upgrade harder.
List them all and ask of each: would the plain upstream version do now?

- **Patches:** `*.patch` and `*.diff` files that a build applies (not evidence under
  `debug/`), `patches` and overrides in every `MODULE.bazel`, substitutions in Nix
  and Dockerfiles, and vendored copies or forks we changed.
- **Nix recipes:** `nix/packages/`, overlays, `overrideAttrs` and similar overrides,
  and modules under `nix/nixos/` and `nix/home/` that do what an upstream module now does.
- **Pins to an unreleased commit** that were waiting for a release.

Find out why each one exists, from its comment, `git log --follow` and the upstream issue
or PR it names. Then look for the fix or feature in the version we use and in the newest
one. For a Nix recipe, look for the package or module in the nixpkgs revisions we pin, and
compare its version, options and platforms. A recipe is still needed if nixpkgs is too old for
us or lacks something we use. It is not needed just because it was there first.

An applied patch or a merged upstream PR doesn't settle it: upstream may have fixed the
problem another way, or only on a branch. Remove the patch or recipe, then run what it was
for: the build, the original reproduction, or the test that covers it. Open a PR when that
passes, and delete the leftovers with it, such as comments, hashes and `TODO.md` entries.
If only a real machine can show it, such as a desktop app or a boot, make it a
[draft](#ready-or-draft).

If it is still needed, rebase it and cut it to what is missing. Where upstream has no
issue or PR for it, suggest one in your report; don't post upstream without the maintainer's
approval.

### Cross-ecosystem version compatibility

Some dependencies are declared in multiple ecosystems (pip, Bazel, Nix) and
their versions must remain compatible. When updating any of these, verify all
declarations.

**Protobuf** is the primary example:

| Ecosystem           | Declaration                                                       |
| ------------------- | ----------------------------------------------------------------- |
| Bazel root          | `MODULE.bazel`: `protobuf` module                                 |
| Bazel nested        | `devinfra/claude/web_env/re/environment_manager/src/MODULE.bazel` |
| pip root            | `pyproject.toml` / `requirements_bazel.txt`                       |
| pip Tana            | `tana/litellm_proxy/requirements.in` / `.txt`                     |
| Nix stable          | `nixpkgs` input (`flake.nix`)                                     |
| Nix unstable/master | `nixpkgs-unstable` / `nixpkgs-master` inputs                      |

**Rule**: a Python protobuf runtime must be at least as new as the generated
Python code loaded in that same environment. Root Bazel `py_proto_library` code
uses the root pip runtime, so bump their versions together. Tana has a separate
pip hub; its runtime pin is aligned here but does not load root Bazel gencode.
The nested environment-manager module has its own Bazel build and Go protobuf
runtime; its Go module version is a different release series.

Nixpkgs' Python closures are separate and do not consume root Bazel-generated
Python code. If a future Nix package includes that code, update the runtime
in that package's Python closure before shipping it. Read a Nix input's
versions with:

```bash
nix eval --raw --impure --expr 'let f = builtins.getFlake (toString ./.); p = import f.inputs.nixpkgs { system = "x86_64-linux"; }; in p.python3Packages.protobuf.version + " protoc " + p.protobuf.version'
```

Verify each consuming environment when proposing a protobuf update and note the
versions in the PR.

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
status and outstanding blockers. Record the specific reason for any remaining hold.

### Ready or draft

The draft status tells the maintainer whether a PR is safe to merge without
further checks. Mark it **ready** only when all of these hold:

- Required checks pass and it merges cleanly into its intended base.
- You read the changelog of every version between the old and the new one, and
  nothing we use changes in a way the PR doesn't handle.
- Going back is a plain revert. An upgrade that migrates stored data one way isn't.
- Nothing is left that only a run against our data, cluster, accounts or hardware
  could show. CI, a rendered chart or a read-only query may already cover it.

Otherwise keep it a **draft**, and start the description with what is missing: what to
test, why you couldn't, the exact steps, what a good result looks like, and how to
recover. Do the parts you can do yourself first.

When PRs must merge in a certain order, such as an upgrade and the patch removal it
allows, open them as a stack and say why the order matters. Keep independent PRs out of
it, so that one blocked PR doesn't hold up the rest.

When separate review units conflict, build on a green predecessor using
[native GitHub stacks](https://github.com/agentydragon/ducktape/blob/devel/devinfra/skills/github_stacks/SKILL.md). Keep ready work ahead of
blocked drafts. Rebase agent-owned PR branches with `--force-with-lease`,
verify stack membership and base after publishing, and check CI on rewritten
heads. Leave merging to the maintainer.

## Describe the PR

### Worth a look

Start with new features, or changed defaults, that the maintainer may want to
use. Judge by what this repo and its machines do: a new option that would replace
one of our workarounds or patches, fix a known problem, save time or money, or add
something to a tool they use daily. Give each one sentence on what it would do
here, and link the release note. Say so if it needs a follow-up change, and leave
that change out of the upgrade.

Skip hardware, platforms, providers and plans we don't use, routine fixes, and
anything you would have to stretch to make relevant. If nothing qualifies, leave
the section out. In a batch, name the package with each item.

### Tags

Mark every upgrade PR in both places, because squash merges copy the PR description
and not the commit messages:

- **Commits:** trailer `Goal: #upgrades`.
- **PR:** `#upgrades` on its own line in the description, and the label `upgrades`.
  Create the label if it is missing.

Find open work by label and merged work with `git log --grep='#upgrades'`.

## Handoff and resumption

Keep the inventory and decisions in the relevant PR descriptions so the next
run can resume. For a batch, list packages, old/new versions, changelog links,
and CI or focused evidence (including source probes where used). For a
migration, describe the local change, affected consumers and remaining rollout
work. Link related PRs and shared blockers.

### Account for every candidate

Keep the inventory as a list with one row per pin: the version we have, the newest
eligible one and its outcome. The audit is complete when every row is one of these:

- current, or intentionally pinned (with its owner or reason);
- merged, or in an open PR that is ready or a draft awaiting a named check;
- held for a specific reason you have evidence for: a failing target, an upstream
  incompatibility, or a release that is too new.

"Not looked at yet", "large" and "needs testing" are not outcomes. Read the upgrade
notes, make the change and run what you can. If only a real system can show the rest,
open a draft that says what to test. If you can't reach something you need, name the
exact access that is missing.

While babysitting PRs, follow pending checks through to a
readiness decision. Tell the maintainer when work becomes mergeable, a conflict
is repaired, a material failure is found, or a decision needs their input.
