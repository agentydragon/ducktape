---
name: claude_codex_workers
description: >
  For a Claude Code orchestrator: delegate a task to a local Codex CLI worker (`codex exec`) on the
  owner's own Codex login, then learn of its result, resume it, and debrief it. Use when the user
  asks to run work on Codex instead of a Claude subagent, e.g. to save Claude quota.
---

# Codex workers for a Claude Code orchestrator

Everything here assumes Claude Code as the orchestrator: its background-job notifications,
`Monitor`, sandbox and permission classifier. The worker is a subprocess: it cannot message you. You regain control when its background
Bash job exits. Deeper reference (app-server steering, effort, gotchas): `references/app_server_and_steering.md`,
with helper scripts in `scripts/` (`codex_appserver.py`, `codex_stream_filter.py`). Cluster-pod
workers: the Ducktape runbook `devinfra/debug/agent_fleet/codex_orchestration_runbook.md`.

## Launch

One scratch dir per task (`${TMPDIR:-/tmp}/agents/YYYY_MM_DD/<slug>/`) with an empty `work/`.
The worker clones the repo itself into `work/<repo>`. Never use a git worktree: Codex then reads
the main checkout's `.codex/config.toml`, and an empty `.codex` file there (left by Claude Code's
bwrap masking) fails every config reload with `ENOTDIR`. A clone in a subdirectory also keeps
its `.git` writable; `workspace-write` protects only the workspace's top-level `.git`.

```bash
D=<scratch dir>
cd $D/work && codex exec --json --skip-git-repo-check -s workspace-write \
  -c approval_policy=never -c sandbox_workspace_write.network_access=true \
  --add-dir ~/.cache -C $D/work -o $D/last_message.txt "$(cat $D/prompt.md)" \
  </dev/null > $D/events.jsonl 2> $D/stderr.log
```

- Run it with Bash `run_in_background: true` (and outside Claude Code's own sandbox). The exit
  notification is your completion signal; then read `last_message.txt`.
- `</dev/null` is required: `codex exec` otherwise waits on stdin.
- Claude Code's auto-mode classifier refuses `--dangerously-bypass-approvals-and-sandbox`.
  The sandboxed form above suffices for git, `gh`, `nix develop` and `bbr`.
- Model and effort come from `~/.codex/config.toml` unless the user picks
  (`-m`, `-c model_reasoning_effort=…`).

## Monitoring

Only set up a `Monitor` for events you must act on before the worker exits, e.g. a failed turn
or fatal error:

```bash
tail -n 0 -F $D/events.jsonl | grep --line-buffered -E '"turn\.failed"|Reconnecting\.\.\. 5/5'
```

Never alert on routine progress (commands, messages, pushes, PR creation); read the outcome when
the job exits. Startup "unrecognized configuration setting" and "Under-development features"
items are harmless.

## Prompt

Brief it like a Claude subagent (deliverable, constraints, checks, stopping condition), plus:

- Clone with `GIT_CONFIG_GLOBAL=/dev/null git clone https://github.com/<org>/<repo>.git`, and
  keep `GIT_CONFIG_GLOBAL=/dev/null` on every `git` and `bbr` call. The global HTTPS→SSH rewrite
  fails inside the sandbox; HTTPS uses `gh` as credential helper. `--filter=blob:none` keeps it
  fast; for repos with LFS add `GIT_LFS_SKIP_SMUDGE=1`.
- Run `nix develop --command pre-commit install` before committing; commit with hooks, staging
  by name. Hooks may rewrite files: restage and commit again.
- Name a fixed base sha, not "current devel" (it moves during long tasks).
- Validate with `bbr --run_from_commit=<full sha from git rev-parse>`, one `bbr` at a time.
  State whether cached test results are acceptable.
- Find affected targets by source search plus package-scoped queries; `rdeps(//..., …)` pulls in
  unrelated repositories and fails.
- Never touch the user's checkouts (`/home/agentydragon/code/*`); they are read-only to Codex anyway.
- Commit/PR attribution lines, push rules (own branch, explicit sha, never the main branch).
- End with one parseable line, e.g. `RESULT: PR=<url> SHA=<sha>` or `RESULT: BLOCKED <reason>`.

## Resume and debrief

```bash
codex exec --json --skip-git-repo-check -s workspace-write -c approval_policy=never \
  -c sandbox_workspace_write.network_access=true --add-dir ~/.cache -C $D/work \
  -o $D/last_message.txt resume <thread-id> "<follow-up>" </dev/null >> $D/events.jsonl
```

All exec options go before `resume`. The thread id is the first event
(`{"type":"thread.started","thread_id":…}`). `-C` may point at a different directory; the
session keeps its context.

After the task, resume once with: "Debrief, don't run commands: list every problem you hit
(sandbox, tools, credentials, instructions, wasted time) and what the orchestrator should change."
Fold durable lessons into this skill.

## Review

Review the PR diff yourself before reporting: workers can leave temporary instrumentation, and
their cached-test claims need checking against the invocation.
