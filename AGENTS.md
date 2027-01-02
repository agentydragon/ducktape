@README.md

Linux only.

## Technical communication

Default to [level 7](STYLE.md#level-7-for-human-facing-material) when discussing technical work with the user, including code and change summaries.

## Environment

- **Tools come from the Nix devshell** (`bazelisk`, `bbr`, `pre-commit`, pinned `prettier`, …). If one is missing, load it (`direnv allow; eval "$(direnv export bash)"` or `nix develop`) — never a per-tool workaround or skipped hook.
- **Claude Code Web:** certificate errors, `bazel: command not found`, or unresolvable `remote.buildbuddy.io` mean session setup failed — stop and recover via <devinfra/claude/claude_hook/docs/session_start_recovery.md>. Never `--noverify`/`SSL_VERIFY=false`; tell the user if recovery fails.
- **Agentplane MCP:** use a connected Action when one fits; discover tools and current Action policy rather than assuming access. RBAC: <cluster/docs/agent_rbac.md>; staging: <cluster/docs/agentplane_mcp_staging.md>. `Bash(kubectl …)` uses your own kubeconfig, whose privileges may differ.
- **Sandbox:** where commands run without a local tool sandbox (Agentplane sandboxes, CI), run `bbr`/`bb` and other network commands directly; no escalation is needed. Local tool sandboxes (Claude Code's, Codex's) have broken Bazel: Claude Code's `--unshare-net`, triggered by any `WebFetch(domain:…)` rule, breaks its gRPC DNS, and some sandboxes mishandled the Bazel server's Unix socket. There, run `bb`/`bazel`/`bazelisk`/`bbr`, `terraform`/`tofu`, `kubectl`, `systemctl`, `ss`, `ip`, `curl` and other network/system commands outside the sandbox (Claude Code: `dangerouslyDisableSandbox: true`) without trying inside first. If you cannot leave the sandbox, run the command anyway and report its actual error; never skip validation over this rule. Details: <docs/claude_code_sandbox.md>.
- **Scratch:** pick one name per task (a short description or a random slug) and keep every temp file, log, clone and output for that task under `${TMPDIR:-/tmp}/agents/YYYY_MM_DD/<slug>/`, using the task's start date. Never write loose files or extra top-level dirs into `/tmp`. `/tmp` gets cleaned, so commit and push anything worth keeping.

## Bazel Commands

- `bbr` for build/test/query; `bb run` when the binary must execute locally (Gazelle, manifest updates, formatters); `bazelisk` for local runs needing the session bazelrc; never raw `bazel`.
- **Remote artifacts:** minimal BEP upload can advertise local generated files absent from CAS. Add `--remote_build_event_upload=all` only on calls that need those regular files downloaded; runfiles and declared directories need separate handling. Details: <devinfra/buildbuddy/docs/remote.md>.
- RBE and remote cache are the defaults — never disable them (`--remote_executor=""` is never needed; <devinfra/docs/bazel_configuration.md#action-placement>). Browser/visual and Docker tests run **only** on RBE; never skip or stub them. `--noremote_cache`/`--noremote_accept_cached` are fine.
- Can't reach BuildBuddy from outside the sandbox → stop and report (usually a broken session hook or VPN).
- **Lean modules:** Use Lean's module system for repository Lean code: `module`, explicit `public import` or `meta import` as needed, and `module_system = True` for each `lean_library`. Convert dependencies bottom-up and keep BUILD dependencies aligned with imports. Fix missing build-rule support rather than adding new legacy modules.
- **Bazel Bash runfiles:** use `rules_shell`'s `sh_binary` or `sh_test` with `use_bash_launcher = True`; declare runtime files in `data`, pass `$(rlocationpath ...)` via `args` or `env`, and resolve with `rlocation` in the script. The launcher initializes the library; don't copy its bootstrap into each script.
- Refs: <devinfra/buildbuddy/bbr/bbr.py> (config layers), `buildbuddy` skill (logs, target history), <devinfra/docs/bazel_configuration.md> (NixOS hosts).

## Infrastructure

- **Terraform/OpenTofu** modules are Bazel-managed (`@rules_tf`): declare provider versions in the BUILD's `tf_providers_versions`, never in `terraform.tf`. `tf/gitops/**` roots are applied in-cluster, most as Crossplane `Workspace`s that cdk8s inlines (a `.tf` edit regenerates manifests; <cluster/docs/crossplane-opentofu-artifact-triggers.md>), the rest by the tofu-controller; `cluster/terraform/` by `bazel run //cluster:bootstrap`.
- **Terraform retirements.** Keep the controller's RBAC until an apply removes the retired resources from state. Remove the temporary grants afterward. Never delete state to bypass reconciliation.
- **CI:** no root `buildbuddy.yaml`. `.github/workflows/ci.yml` runs `bazel-ci` first, then `release` and `push-images` on pushes; other workflows trigger independently. Container images: <cluster/docs/container-images.md>.
- **RBE image repins are costly** (the digest is in every action's cache key and the Firecracker snapshot key). A needed edit to <devinfra/buildbuddy/images/rbe/Dockerfile> is fine — never keep a falsehood to dodge one — but don't widen `rbe-container-image.yml`'s trigger or add anything Bazel could supply. Dev/agent tooling goes in <devinfra/buildbuddy/images/runner/image.nix>.

### Wyrm2 inference experiments

- When the user approves an experiment window with normal Ducktape inference serving paused, that approval includes moving **unused model weights** between SSD and HDD to make room. No separate confirmation is needed for those moves. This standing permission does not itself authorize a serving pause.
- If inference reads weights or other model data from disk during generation or prefill, stage that data on SSD before testing. Check the backing storage against the [VM disk map](cluster/terraform/main/proxmox-vms.tf). The guest rotational flag is unreliable. Root and `/games` use NVMe. Park inactive checkpoints under `/mnt/tankshare/llm-models/` on HDD after confirming the `tankshare` mount. See [Basalt checkpoint storage](cluster/cdk8s/inference/README.md#checkpoint-storage). `/tmp` and `/var/cache/agentydragon` also use HDD.
- Check for active consumers, verify the destination copy before removing the source, and restore any paths needed by normal serving before bringing it back. Report what moved and suggest ways to free SSD space if useful.

## SOPS

`.sops.yaml` matches repo-relative paths: write the file in place, then `sops -e -i`. Run inside the repo direnv (`.envrc` derives `SOPS_AGE_KEY` from `~/.ssh/id_ed25519`). That key may encrypt to cluster recipients yet fail to decrypt existing Flux secrets — check before editing ciphertext; otherwise use ESO or an operator-held identity.

## Issue labels

- `upstream-waiting`: the issue records an upstream bug blocking us until upstream fixes it. Remove when no longer true.
- `upstream`: the defect itself is in an external dependency/service (workaround or not). Not for upgrades, feature gaps, our integration bugs, or migrating to an upstream fix.

## Changes

- **Consumer scope.** Unless stated otherwise, Ducktape and `agentydragon/gaffer-private` are the only repositories that consume Ducktape code. Check both for callers, including services and integrations they configure. If neither relies on a technical detail (for example, the shape of a service error), you can change it without a compatibility shim. The repository owner also uses these systems directly. Account for operator workflows such as reading errors or invoking a CLI even when a code search finds no caller.
- **Refactoring:** search all references (imports, BUILD, CI, docs, Dockerfiles, manifests). Update every caller in the same commit; no transitional shims.
- **Stored data:** schema changes are new migrations, never edits to landed ones, except a squash past the app's [compatibility cut](README.md#compatibility). Put data deletions or rewrites (including dropping columns or deleting rows) in their own PR. The operator merges that PR by hand. Never destroy unregenerable user-authored data (repos, notebooks, mailboxes). Roll-safety: <STYLE.md> § General.
- **Declarative config:** before enabling a managed feature, find existing owners/overlapping providers and keep one. Host scope is explicit (shared module for class-wide, host opt-in for exceptions); ask if unclear.

## Debug investigations

Group a debug track in `debug/<topic>/` once it grows beyond one or two files. Use `README.md` as the entry point. Keep the investigation tracker, helper scripts, captured logs and related evidence together in that directory.

## Profiling

Real profilers only (`perf`, Callgrind, heaptrack, Massif, Bazel profile targets); never commit ad hoc timing code.

## Delegation and model selection

Applies wherever the harness exposes model/effort (Codex; Claude Code's Agent tool — `fork` inherits). Tier names are Codex's; in Claude Code apply the same principles to its own models, not a tier mapping.

- Optimize total cost of correctly completed work (incl. review, retries, integration, latency, operator attention).
- Default: GPT-6 Luna `xhigh` for bounded, verifiable work, including real implementation with a clear contract and check. Lower effort for extraction; Luna `max` for harder reasoning. Sol `medium`/`high` for diagnosis with competing explanations; Astra/strong parent for subtle invariants or costly-to-verify architecture — say why. Size, "debugging" or importance alone are not reasons.
- Before dispatch, define deliverable, constraints, context, checks, stopping condition; set model/effort explicitly. Ask for the artifact, exact check results, open concerns. Do trivial work directly.
- Review the diff, affected invariants and actual checks — worker tests may share its misconception. Don't redo the task or add reviewers routinely.
- Retry once for a localized failure; escalate misunderstanding or nonprogress, carrying forward patch, facts, failed approaches.
- Cost (AA 2026-09-24, index v4.3.2): Luna `max` / Sol `medium` / Astra `high` ≈ 1.6× / 6× / 41× Luna `xhigh` per task. More: <docs/agent_delegation/README.md>.

## Splitting Work Into PRs

Operator review is the scarce resource. Split into small, independently approvable PRs (one self-contained change each, per [Google small CLs](https://google.github.io/eng-practices/review/developer/small-cls.html)) and dispatch them in parallel.

- Conflicts are not dependencies — whoever lands second rebases. The only real dependency is content that can't be specified until an open question is answered.
- Never queue ready work behind a contested change. Stack on unmerged PRs (say so, name the commit to review).
- When stacking PRs on GitHub, use native GitHub Stacks and follow <devinfra/skills/github_stacks/SKILL.md>.
- Under review, split uncontested parts (including those called "uncontroversial" or commented around) into PRs that land first; debounce a few minutes for the rest of the round.
- State what a PR deliberately leaves out, and why.
- Parallel agents may collide; don't coordinate or narrow scope to avoid it.

## Before Hand-off

- Open the PR and let CI test; local `bbr` is for iterating on CI failures, uncertain changes, or what CI doesn't cover. Changes bypassing PR checks get validated first.
- **Gotcha:** mypy/ruff aspects only lint targets named on the command line — `bbr build` changed `py_library` targets too. If gazelle is unavailable, building the library catches missing `@pypi//…` deps.
- Touched `ansible/` → <ansible/AGENTS.md>.
- **Watching CI:** `pull_request_read` `get_check_runs` paginates — follow all pages for `Lint and syntax checks` and the other required jobs. Failure logs: `get_job_logs` with `run_id`, `failed_only: true`, `return_content: true`. `bazel-ci / Test & Build` failures → `buildbuddy` skill.

## Git

- Never run `git commit --amend` on a pushed commit. You may rebase a pushed branch only when you created it and own a PR based on it, to keep that PR mergeable; publish rewrites with `--force-with-lease`. Do not rewrite any other pushed branch, including `main`, `devel`, shared branches, or branches owned by someone else.
- Never `git reset --soft` onto a moved base; rebase, then squash against `$(git merge-base HEAD origin/devel)`.
- Committing on `devel` trips `no-commit-to-branch`; `SKIP=` it only with explicit user approval.
- **A dirty checkout is the user's.** Never switch branches or commit on top of it unasked; if the work doesn't build on that state, use a fresh worktree; ask if ambiguous.
- **Leave main branches available to the user.** In agent worktrees sharing `.git` with the user's repository, never check out or move local `main`, `master`, `devel`, or equivalent long-lived main/integration branches. Use a task branch or detached HEAD so the user can check out those branches in their own worktree. Do not bypass this with `--ignore-other-worktrees` or force options.
- **Worktrees:** use the one you started in when suitable; else one harness worktree or a worktree under the task's scratch directory (see **Scratch**). Each costs ~250 MB, and once Bazel runs there ~2 GB RAM + 5–10 GB output base — reuse a worktree you've built in rather than multiplying them. `bbr` avoids the local cost.
- **Gotcha:** parallel Bash calls share one cwd. Start every worktree command with `cd <worktree> &&`; never end a chain with a `cd` elsewhere.

## Testing

- Always via Bazel (`bbr test`), never direct pytest.
- **Every `py_test` needs `pytest_bazel.main()`** under `if __name__ == "__main__":` (dep `@pypi//pytest_bazel`) — otherwise it exits 0 without running tests.
- pytest-asyncio auto mode is on; a test using a session-scoped async fixture (e.g. `playwright_driver`) needs `@pytest.mark.asyncio(loop_scope="session")` or browser startup can hang.
- Never skip for missing tools; they come from runfiles or the RBE image.
- **Test pins don't chase production pins.** A tool or harness version pinned for tests (e.g. the Claude/Codex CLIs in system-test images) may lag what production ships; bump it only when a test needs a newer version's behavior, not to match production.
- Docker tests: `py_test` from `//devinfra/python:defs.bzl` with `requires_docker = True`; they run on RBE. Tests that start a PostgreSQL container use `size = "medium"` or larger.
- Diagnostics (container logs, HAR dumps) go to `devinfra.testing.undeclared_outputs.undeclared_outputs_dir()`, not stdout.
- **A timeout means a wedge, not slowness** — usually waiting on something that never arrives. Trace it (`--test_output=streamed --test_arg=-s`, fixture logs, `docker ps`). Raise any time limit only with evidence of what was running when the timer fired and that it would have finished with more time; retries and `bbapi target history` timings alone don't show either (<devinfra/ci/skills/ci_reliability/SKILL.md#raising-a-timeout>). The PostgreSQL minimum above is exempt. Default is `small`, 60s.
- Localize breakages with `bbapi target history` (`buildbuddy` skill), not bisect.
- Syrupy snapshots: `uses_syrupy = True`, `.ambr` in `data`; <devinfra/docs/syrupy_snapshots.md>.
- **Visual tests** exist to publish screenshots to the PR for review; one that captures the intended state and succeeds is valid without behavioral assertions. Add readiness checks so the capture isn't a loading state. Component suites are TypeScript: `ts_visual_suite` and its `capture`. Tests behind a real server use Python `deterministic_browser_context` + `VisualPage.capture()` (<testing/frontend_visual/README.md>; publication: <devinfra/pr_visuals/README.md>). Keep shared render-health checks; a pass doesn't mean the image is right — review the published images.
  - Put before and after images of the same view in the PR description when changing frontend rendering, except for
    obvious trivial changes such as copy edits. Do the same for layout proposals, audits, and consistency proposals.
    Reuse the [visual diff's pair](devinfra/pr_visuals/README.md) when available; otherwise capture the base branch and
    the change with the same fixture and viewport.
  - Crop both images of a pair to the same box around the change, covering where a moved element was and where it is
    now, so the difference shows at a glance. Capture that box as its own checkpoint (`capture({ target })`, Python
    `VisualPage.capture(target=...)`) so the visual diff publishes the cropped pair, and link each crop to its full
    screenshot. Stack wide crops, before above after, so the change lines up; put tall ones side by side.
  - For state variants, mount the production component at a realistic width. If the interaction needs the app, capture the relevant region and check for sticky headers obscuring it. Keep full views for overviews and cross-component interactions. Avoid repeating identical screenshots when assertions can cover the extra steps.
- **Live OpenAI tests:** `live_openai_py_test` (`//openai_utils/testing:testing.bzl`) makes `.mock`/`.live` targets; mark `@pytest.mark.live_openai_api` (CI excludes the tag). Run non-Docker `.live` targets with `bazelisk test` for host credentials.

## JavaScript / TypeScript

- `@aspect_rules_js`; never run `pnpm install`. New dep: add to `package.json`, build (updates lockfile, fails), build again, commit `pnpm-lock.yaml`.
- Never depend on bare `//:node_modules` in BUILD/`.bzl`; use exact `//:node_modules/<pkg>` targets (imports in `deps`, runtime-only in `data`). Check: `rg -n '"//:node_modules"' --glob 'BUILD*' --glob '*.bzl' .`
- Frontend conventions: <props/frontend/AGENTS.md>.
- Web tools use Mantine as the default UI library and set `defaultColorScheme="auto"` on `MantineProvider` so light and dark mode follow the user's browser preference. Example: `dashboard/frontend/spend/main.tsx`.

@STYLE.md
