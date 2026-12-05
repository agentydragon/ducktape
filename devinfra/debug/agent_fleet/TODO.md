# Agent fleet TODOs

## Codex workers driven from Claude Code

A 2026-12-05 pilot had a Claude Code orchestrator launch a local `codex exec` worker. The worker opened
gaffer-private #1556 (a Ducktape repin). The working recipe and gotchas are in the
[Codex orchestration runbook](codex_orchestration_runbook.md), which was paved against the cluster
gateway on 0.150.1. Gaps to close:

- [ ] Turn the runbook into a skill for local workers on the owner's own Codex login (0.172+). Claude
      Code's auto-mode classifier refuses `--dangerously-bypass-approvals-and-sandbox`. The skill should:
  - launch
    `codex exec --json -s workspace-write -c approval_policy=never -c sandbox_workspace_write.network_access=true`
    as a background Bash job, so that the exit notification wakes the orchestrator;
  - add a `Monitor` only for events the orchestrator must act on before the worker exits, such as
    a failed turn or a fatal error. Never alert on routine progress like commands, messages or
    pushes. The exit notification already reports completion, and the orchestrator reads the
    result then;
  - resume with `codex exec <opts> resume <thread> "<prompt>"`, ending with a "don't run commands;
    list problems and fixes" debrief.
- [ ] Provision the worker's repository so Git works inside Codex's sandbox. Two failures to avoid:
  - In a git worktree, Codex reads the main checkout's `.codex/config.toml`. An empty `.codex` file
    there, likely left by Claude Code's bwrap masking, fails every config reload with `ENOTDIR` and
    ends the turn.
  - `workspace-write` makes the top-level `<workspace>/.git` read-only, so commits need a workaround.
    That workaround also hides the commit from `bbr`.

  Try starting Codex in an empty scratch directory and letting it clone into a subdirectory, then
  verify that commits and `bbr` work there.

- [ ] Make Git credentials work inside Codex's sandbox. The global `insteadOf` rewrite sends HTTPS to
      SSH, and SSH rejects its config there because of file ownership. Use HTTPS with `gh` as the
      credential helper. Also run `pre-commit install` when provisioning a fresh clone. The
      #22384 worker avoided the rewrite with `GIT_CONFIG_GLOBAL=/dev/null` on every `git` and `bbr`
      call.
- [ ] Teach `bbr` to track invocation IDs for `bbr mod`. It runs `bbr mod graph` but reports no
      BuildBuddy link, so the worker couldn't cite its module-resolution check.
- [ ] Add standard items to the worker prompt:
  - name a fixed cutoff sha instead of "current devel";
  - validate with `bbr --run_from_commit=<pushed sha>`, taking the full sha from `git rev-parse`
    (a worker once guessed a full sha from a short one);
  - find affected targets by source search and package-scoped queries; `rdeps(//..., …)` expands
    unrelated Debian image repositories and fails on snapshot 404s;
  - say whether test results may come from cache;
  - run one `bbr` at a time;
  - while gaffer-private's GitHub Actions billing block lasts, expect red, unstarted checks.
- [ ] Decide model and effort per task, and how many Codex workers may run at once. `AGENTS.md` names
      GPT-6 Luna/Sol/Astra tiers, but the owner's Codex config defaults to `gpt-6.1-terra` `xhigh`, which
      the pilot used.
- [ ] gaffer-private: give the Tana Operations stage (`stage.py`) a supported way to report the Lean
      CLI's wall time. The pilot had to patch in a temporary timer to measure it.
