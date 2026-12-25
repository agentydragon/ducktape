---
name: cihealth
description: >-
  Check CI/CD pipeline health: devel status, per-commit checks, release
  artifacts, pin staleness, image publishing, scheduled jobs. Fixes trivial
  issues as PRs, proposes diagnosis plans for deeper ones. Use when CI seems
  broken, red, lagging, or stuck.
---

# CI health

Audit `agentydragon/ducktape` against current `origin/devel` and GitHub. Open PRs for trivial fixes. For deeper issues, propose a diagnosis and fix.

## Access

In Claude Code Web use `DUCKTAPE_CI_READ_GITHUB_TOKEN` as `GITHUB_TOKEN`. For the SOPS-backed read credential see `devinfra/secrets/web_env.sh` and `secrets/github-ci-read-pat.yaml`. Keep credentials out of logs. If only public reads work, report coverage limits.

## Workflow coverage

Derive triggers, path filters, schedules, reusable workflow callers and job dependencies from `.github/workflows/`. Check five recent runs per workflow where available.

- Compare pushes on `devel` and PR runs on the relevant heads separately. Check expected jobs and skipped dependencies against the trigger and source paths. Trace a failed run to job, step and error. Use the `buildbuddy` skill for Bazel CI.
- Compare each schedule with its latest successful scheduled run, allowing for dispatch delay. Separate manual runs. Spot-check remaining workflows.
- Distinguish cancellation, active work and timeouts. Compare elapsed time with the configured timeout and last evidence of progress. Retry only on evidence of a transient failure. Repeated formatting failures on one file can indicate a formatter conflict.

## Release and pin checks

Trace build → publish → `sync-pins` for each expected change. Check pending runs and PRs touching pins or publication rules before flagging drift.

1. Read `devinfra/ci/artifact_targets.json`, `skills/skills_registry.json` and `nix/artifact-pins.json`. Include release-only skills (`nix: false`) in publication checks. Exclude them from expected Nix pins. Check third-party pins under their own version schemes.
2. Paginate all published, non-prerelease releases. Resolve tags to commits for provenance. Ducktape's `release/<group>/sha256-<12 hex>` identifies the **unstamped asset set**. Unchanged bytes can reuse an old release, including after a revert. Check the pinned URL and hash against the selected published asset, which can be stamped.
3. Follow `devinfra/ci/docs/publish_planning.md` and `devinfra/ci/README.md` § Automatic pin selection. Check the exact source, invocation, job attempt and group test evidence. A failed build can still identify complete outputs. A successful build alone says nothing about a dependent publish job.
4. For `devinfra/image_pins.json`, identify the owning workflow, source filters and expected digest change. Check each registry destination. The RBE image digest affects every action's cache key. Expect it to stay fixed across unrelated changes.

## Report

Give UTC observation time, overall status and issue count. One line per healthy item with latest run or pin, expected cadence or content, and assessment. For each issue include severity, workflow, linked run and time, error, confirmed cause or next diagnostic command, and fix PR or proposed steps.
