---
name: buildbuddy
description: >-
  Reference for querying the BuildBuddy API: build/test logs, invocations, RBE
  execution details, cache stats, undeclared test outputs, target pass/fail
  history for bisecting, workflow re-runs. Use for any why-did-CI-fail,
  show-me-the-log, or when-did-this-test-break task.
---

# BuildBuddy API

## Prerequisites

All commands require `BUILDBUDDY_API_KEY` to be set (session hook exports it automatically).

## Is BuildBuddy itself failing?

Infrastructure errors in a log (`UNAVAILABLE: create pubsub channel for execution updates`, `ERR max number of
clients reached`, `i/o timeout` to `redis-sharded`, `Remote Execution Failure`) with no failing target are
BuildBuddy's, not the change's. Check its incidents before debugging the change:

```bash
# Open incidents: status.buildbuddy.io is an Upptime site; each incident is an open issue
gh api 'repos/buildbuddy-io/buildbuddy-status/issues?state=open&labels=status,build-buddy-cloud' \
  -q '.[]|[.number,.created_at,.title]|@tsv'
# Updates on one incident
gh api repos/buildbuddy-io/buildbuddy-status/issues/NUMBER/comments -q '.[]|[.created_at,.body]|@tsv'
```

**Gotcha:** the status page's "up" and uptime figures come from a ping of `app.buildbuddy.io` only. They stayed
green during a remote-execution incident; the open issues did not. `bbr` prints the same open incidents as a
heads-up on stderr (`BBR_SKIP_INCIDENT_CHECK=1` disables it). Rerun failed CI jobs after the incident closes.

## Official `bb` CLI

The official BuildBuddy CLI (`bb`) handles build logs and execution details:

```bash
# View build log for an invocation (replaces bbapi invocation log)
bb view <invocation-id-or-url> [--lines=100000]

# Fetch cached execution response for a single execution ID
bb execution get <execution-id> [--output=json]

# Download raw blob from CAS by digest
bb download <digest>/<size> [--type=Action|Command]
```

For result recovery, copy the complete execution ID from `bbapi execution`
exactly, including its leading slash and instance/digest-function components.
The response-cache key hashes that entire string; removing `/` can turn a hit
into NotFound. Prefer `bb execution get <exact-id>`'s default display, which
prints status and exit code explicitly. JSON omits protobuf defaults: with a
real `result`, omitted `status.code` and `result.exitCode` mean OK/zero. A missing
result, failed fetch, nonzero status or nonzero exit code is not success. The
advertised CAS `executeResponseDigest` can be unavailable while this separate
ActionCache lookup succeeds. Inspect returned `test.xml` and testcase selection;
a passed TestRunner does not make a disconnected Bazel invocation or CI job pass.

## `bbapi` CLI

`bbapi` provides API query features not available in `bb`:

```bash
# Show invocation details (shows child invocation IDs for workflows)
bbapi invocation <invocation-id>

# Follow BuildBuddy's live event log while an invocation is running
bbapi invocation watch <invocation-id>
bbapi invocation watch <invocation-id> --fail-on-test-failure

# State lookup: unknown invocation is an empty list; API errors exit nonzero.
bbapi invocation status <invocation-id> --json
bbapi invocation first-failure <invocation-id>  # JSON {"label": "..."}, empty label if none

# Export build outputs, test summaries, and command/commit provenance for planners.
bbapi invocation export <invocation-id>
bbapi invocation events <invocation-id>         # raw build event JSON

# Cancel exactly these IDs concurrently; bound each request during teardown.
bbapi --timeout 4s invocation cancel <invocation-id> [<invocation-id>...]

# Download advertised blob URIs without fetching the invocation again.
bbapi blob cat <bytestream-uri> [--invocation <invocation-id>]
bbapi blob download --manifest downloads.json
# downloads.json: [{"uri":"bytestream://...","destination":"out/file","invocation_id":"..."}]
# The invocation_id is optional; include it for BuildBuddy's legacy artifact fallback.

# List recent invocations (auto-detects repo from git remote)
bbapi invocation list [--repo URL] [--count N] [--commit SHA] [--command test]

# Enumerate invocations recorded as in progress for one BuildBuddy group
bbapi invocation list --group <group-id> --status in-progress --all --count 100

# Restrict the list by the stored invocation update time (RFC3339)
bbapi invocation list --group <group-id> --status in-progress --updated-after 2026-10-29T00:00:00Z --updated-before 2026-10-30T00:00:00Z --all

# Download test.log for a specific target (most common for debugging failures).
# A sharded target has one log per shard: the failing ones are printed, each under a header
bbapi target log <invocation-id> <target-label-or-substring>
bbapi target log <invocation-id> <target> --shard 4    # one shard (numbered from 1)
bbapi target log <invocation-id> <target> --all        # every shard, each under a header

# List targets in an invocation (auto-resolves workflow/runner IDs to child)
bbapi target <invocation-id> [--filter SUBSTR] [--label LABEL]

# Show pass/fail/flake history for targets (auto-detects group_id)
bbapi target history [--repo URL] [--label LABEL] [--failures-only] [--since DURATION|DATE] [--count N]

# Show flake statistics for targets (server default: last 7 days)
bbapi target stats [--repo URL] [--branch NAME] [--since DURATION|DATE] [--until DURATION|DATE]

# Show all flake sample pages for a target, in API order
bbapi target flakes <target-label> [--repo URL] [--branch NAME] [--since DURATION|DATE] [--until DURATION|DATE]

# Durations are ages relative to now (for example, --since 168h --until 24h).
# Leaving both time flags unset preserves the server's default time window.
# For hosted CI data, use the canonical repository URL if auto-detection yields
# a local file:// URL. Some CI invocations have no stored branch name, so a
# --branch filter can legitimately return no matches.

# With --json, artifact entries contain native BES id and file messages (file.name,
# file.uri, file.pathPrefix, file.digest, file.length); result IDs retain configuration.
# Tool-log entries likewise contain invocationId and a native file message.
# List artifacts for an invocation (test outputs and build outputs). RESULT and STATUS
# tell the shards, runs and attempts of one test apart
bbapi artifact list <invocation-id>

# Narrow to one kind: "build" is a completed target's output files, "test" is
# test.log / test.xml / undeclared outputs
bbapi artifact list <invocation-id> --kind build

# Stream a matching artifact to stdout
bbapi artifact cat <invocation-id> <name-substring>

# Download a matching artifact to a file (defaults to artifact basename;
# override with -o/--output)
bbapi artifact download <invocation-id> <name-substring> [-o PATH]

# Files uploaded by a remote script appear under its step label on the runner invocation
bbapi artifact download <runner-invocation-id> 'steps[0]/generated.patch' -o generated.patch

# List invocation-level build tool logs such as Bazel command profiles
bbapi tool-log list <invocation-id>

# Stream an inline or bytestream-backed build tool log to stdout
bbapi tool-log cat <invocation-id> "critical path"

# Download a Bazel JSON profile emitted as a build tool log
bbapi tool-log download <invocation-id> command.profile.gz [-o PATH]

# Download logs from all child invocations of a workflow/runner invocation
bbapi tool-log download <runner-invocation-id> command.profile.gz --all -o profiles/

# List remote executions with a runner summary and worker phases, e.g.
#   warm snap=6.6h host=sjc-prod-…   queue=0.1s setup=0.6s fetch=0.5s exec=59.4s upload=0.5s
# warm = resumed a Firecracker VM snapshot (age shown) or a reused runner (task=N);
# cold saved-local = booted a new VM and saved a snapshot on that host.
bbapi execution <invocation-id>
# Full Firecracker VMMetadata and ExecutionAuxiliaryMetadata per execution
bbapi execution <invocation-id> --runner

# Observe an accepted action without submitting or cancelling work
bbapi --timeout 15m execution wait <exact-execution-id>
bbapi --json --timeout 15m execution wait <exact-execution-id>  # one JSON line per update

# Search remote executions across invocations
bbapi execution search <query>

# List GetExecutionDownloads file records for a remote execution (path, size, digest, exec bit).
# This does not enumerate the action's complete input-root tree.
# The execution-id is the EXECUTION column from `bbapi execution <invocation-id>`
bbapi execution files <invocation-id> <execution-id>

# Aggregated invocation statistics (by branch, user, commit, etc.)
bbapi invocation stat [--agg-type branch|user|host|repo|commit|pattern] [--repo URL] [--limit N]

# AI analysis of a build/test failure (works on any invocation, unlike `bb ask`)
# Sends the last ~1000 lines of the build log (from first "ERROR:" onward, max 8KB)
# to OpenAI. Best for build errors with clear error messages in the log tail.
# Less useful for test timeouts (log tail may show unrelated warnings instead).
bbapi ask <invocation-id> [--prompt TEXT]

# List configured BuildBuddy workflows
bbapi workflow

# Trigger a workflow run (auto-detects workflow ID, branch, commit from git)
bbapi workflow run [--workflow-id ID] [--branch BRANCH] [--commit SHA] [--action NAME] [--async]

# Show cache scorecard (per-action hit/miss)
bbapi cache <invocation-id>

# Get metadata for a cached artifact by digest
bbapi cache metadata <digest> <size-bytes>

# Show build performance trends
bbapi trend [--days N] [--repo URL]
```

All `bbapi` commands support `--json` and `--timeout <duration>` (API request timeout, default 120s).
`status`, `first-failure`, `export`, and `events` always emit JSON; `blob cat` emits raw bytes.
`bbapi` retries transient read failures and sends each cancellation RPC once.
A separate `bb remote` client can resubmit the whole command after cancellation.
Use `bb remote --disable_retry=true --script "$script"` for one-shot scripts. For an
existing retrying client, stop it first and check for a replacement runner ID
and child Bazel invocations before canceling any remaining work you own.
`bbr` and the GitHub `bb-remote` action already disable this client retry.

`execution wait` uses only REAPI `WaitExecution` against
`https://remote.buildbuddy.io` (override with `--target`). Its timeout bounds the
whole observation stream. It validates every returned operation name, prints
pending updates without inventing a result, and exposes explicit terminal
`status_code`, `result_present` and `exit_code`. It returns nonzero for an early
EOF, transport failure, mismatched name, missing result, provider error or
nonzero action exit. Re-run it with the same exact execution ID to reconnect;
it never submits or cancels work and does not retry the stream automatically.
A successful action does not establish the whole Bazel invocation or CI verdict.
Use `bb execution get` for retained response-cache recovery after completion;
the provider's operation stream and cached response have different retention.
Each update also includes `observed_at` from the local observer. When the
provider supplies execution progress, `progress_state` and `progress_at`
preserve its state and executor timestamp. Reattachment may replay an older
update, executor and observer clocks may differ, and progress messages do not
identify a physical attempt. Do not treat `progress_at` as a worker-start time
or infer a retry merely from repeated progress.

`invocation list --group` scopes the search to that group; without `--repo`, it
does not auto-detect or add a repository filter. `--all` follows every result
page, and `--count` remains the page size. Without `--group`, listing retains
its repository auto-detection behavior.

The status and update-time filters find records BuildBuddy currently stores as
`IN_PROGRESS`; they do not prove that a worker is still running or consuming
capacity. Treat these rows as candidates, then inspect each with
`bbapi execution <invocation-id>` and account for duplicate execution IDs and
parent/child invocations. `bbapi execution search` can omit execution rows
that `GetExecution` returns, so its empty result does not prove that there are
no active executions. Missing or epoch-valued stage timestamps are unknown,
not evidence that a stage began in 1970.

Read RPCs use the generated gRPC client with API-key metadata and system TLS
trust. Mutations, suggestions, public API queries, raw BES, and artifact downloads
use HTTP. JSON responses discard fields unknown to the pinned BuildBuddy protos,
so newly added response fields do not fail parsing between repins.

## Investigating Failed CI Builds

Typical workflow for debugging a failed CI build:

```bash
# 1. Get invocation details — note the Child: line for workflow invocations
bbapi invocation <invocation-id>

# 2. Get the build log to see which tests failed
bb view <invocation-id>

# 3. Download the test.log for a specific failed target
#    Works with both workflow and child invocation IDs (auto-resolves)
bbapi target log <invocation-id> <target-substring>
#    Example: bbapi target log 870a5be1-c296-4792-8c8a-77def20b2dcc test_message_processing
```

### Watching a running GitHub Actions Bazel job

The `Bazel CI` workflow derives its test invocation ID from the Actions run ID
and attempt before starting Bazel. Its `BuildBuddy / Bazel ordinary tests (live)` commit
status links to that invocation while the native `Test & Build` job is still
running. Set `invocation_id` from that link. If the task already has a scratch
directory, set `scratch` to it.

```bash
scratch="${scratch:-${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/build-diagnosis}"
mkdir -p "$scratch"
bbapi invocation watch "$invocation_id" --fail-on-test-failure --result-file "$scratch/invocation.json" ||
  printf 'Watch exited with status %d\n' "$?"
jq -r '[.state, .reason, (.failed_test // "")] | @tsv' "$scratch/invocation.json"
```

To stop as soon as BuildBuddy indexes the first non-passing `TestResult`, use
`--fail-on-test-failure`. The command returns nonzero with the failing target
label; the normal workflow continues collecting its remaining test results.
`--result-file` atomically writes versioned JSON state without mixing it into
the streamed log. It first writes `state: "pending"`, `reason: "watching"`;
then it writes the terminal invocation result as soon as BuildBuddy reports it,
while continuing to stream the log. If later log retrieval fails, the command
still exits nonzero and the result file keeps the observed invocation outcome.
If `--fail-on-test-failure` finds a failed target, that result records
`reason: "test_failure"`, even if a completed invocation result was written
first. The schema has `version`, `invocation_id`,
`url`, `state`, `reason`, and `invocation_complete` fields, plus `failed_test`
when a test fails. States are `pending`, `success`, `failure`, and `error`;
reasons are `watching`, `completed`, `test_failure`, and `disconnected`. On
early failure it writes `state: "failure"` and `reason: "test_failure"` before
returning nonzero. `invocation_complete` says whether BuildBuddy had already
marked the invocation complete. If the watcher exits before it observes an
outcome, or cannot persist the terminal result, the file can remain pending;
do not treat that as a test result.
The shell must capture `watch_exit` before reading the result file.

The status is informational and settles to the final invocation result; the
native `Test & Build` job remains authoritative.

### Workflow vs Child Invocations

BuildBuddy CI runs use **workflow invocations** that spawn **child invocations**.
The workflow invocation (command: `workflow run`) is a wrapper; the child
invocation contains the actual `bazel test` results, targets, and artifacts.

- `bbapi invocation` shows `Child: <child-id>` for workflow invocations
- `bbapi artifact {list,cat,download}` and `bbapi target log` auto-resolve
  workflow invocations to their children — you can pass either the workflow
  or child ID
- `bbapi target` also auto-resolves workflow invocations to their children

For a wider failure census, target history is an index, not all PR, manual, and CI
executions. Enumerate the relevant invocations as well, inspect the child target
outcomes, and keep the populations and cache exposure separate. To join a saved
`bbapi --json invocation list` response, match each child's `parentRunId` to a
runner's `runId` (not its `invocationId`):

```bash
jq -r '
  ([.invocation[] | select(.runId != null) |
    {key: .runId, value: {id: .invocationId, command: .command}}] | from_entries) as $runners |
  .invocation[] | select(.command == "test" and .parentRunId != null) |
  [.invocationId, .parentRunId, ($runners[.parentRunId].id // ""),
   ($runners[.parentRunId].command // "")] | @tsv
' "$out/invocations.json"
```

A filtered list may omit the runner (for example, a failed-children-only list can
exclude a differently classified parent); an unmatched child is unknown, not unrelated.
Even when joined, query the child's target results: the runner's command is a search
lead, not proof that a test ran. Deduplicate physical executions and inspect failed
attempts before estimating rates.

### Artifact Name Matching

`bbapi artifact {cat,download}` and `bbapi target log` match against `"label/name"`:

- `"test_message_processing"` matches `//skills/info_gathering/evals/agent_runtime:test_message_processing/test.log`
- `"test_message_processing/test.xml"` matches the XML output specifically
- `"agent_runtime/test_message_processing"` matches `//skills/info_gathering/evals/agent_runtime:test_message_processing/test.log`

When no match is found, the CLI prints available labels as hints, and the names that would
match if `-` and `_` were alike. Names are what the test wrote, not what you would derive from
a target or a scenario (visual captures use `test.outputs/<capture_name>.png`, with
pytest case IDs or an explicit checkpoint name), so `bbapi artifact list`
first beats guessing.

For old artifacts, a 404 from `bbapi blob cat <uri> --invocation <runner-id>`
does not establish that the file is gone. The legacy fallback needs the **child**
invocation ID. `bbapi artifact cat <runner-id> <name>` resolves the child before
fetching, or pass that child ID to `bbapi blob cat --invocation` directly. Treat
a failed fallback as unavailable evidence, not proof of an absent artifact.

### Sharded, repeated and retried tests

A test with `shard_count`, `--runs_per_test` or `--flaky_test_attempts` reports one result per
shard, run and attempt, and each has its own `test.log`, `test.xml` and outputs under the same
names. `bbapi artifact list` gives each its `RESULT` (`shard 4/6`, `run 2/3`, `attempt 2`) and
its own `STATUS` (`PASSED`, `FAILED`, `TIMEOUT`, ...); `--json` adds `shard`, `shardCount`,
`run`, `runCount`, `attempt` and `status`. Numbers count from 1, as in
`bazel-testlogs/.../shard_4_of_6/`.

Narrow with flags on `artifact {list,cat,download}` and `target log`:

```bash
bbapi artifact list <id> --failed                    # only results that did not pass
bbapi artifact download <id> test.log --shard 4      # one shard's log
bbapi artifact download <id> test.log --all -o logs/ # every shard's log, none overwriting another
bbapi target log <id> visual --failed                # the failing shards' logs, each with a header
bbapi target log <id> visual --all                   # every shard's log
```

Several matches never mean "pick one silently": `target log` lists every match with its shard and
status on stderr, then prints the results that failed, or the first if none did. `artifact cat`
and `download` without `--all` still take the first match, and say which. With `--all`, files of
one name are saved as `<label>__shard_4_of_6__test.log`; a name nothing else shares keeps its own.

### Three kinds of file, three commands

Bazel files attached to the invocation itself, such as `command.profile.gz`, are BES
`BuildToolLogs` — use `bbapi tool-log {list,cat,download}`. They can be inline
(`elapsed time`, `critical path`, `process stats`) or bytestream-backed
(`command.profile.gz`); `bbapi tool-log cat` handles both.

Everything a target produced is `bbapi artifact`, in two kinds:

- `--kind test` — outputs of a test action: `test.log`, `test.xml`, files under
  `test.outputs/`.
- `--kind build` — files in a completed target's output groups: a wheel, a
  `.skill`, an `oci_image`'s `.json.sha256`. Lint aspects contribute their own
  groups, so filter on the `GROUP` column (`default` for a target's real
  outputs, `rules_lint_report` / `mypy` / `clippy_checks` / `rustfmt_checks` for
  the aspects).

**Deviation from what BuildBuddy's web UI shows:** the UI surfaces test artifacts
only. Build outputs reach the BES stream as `TargetComplete` → output group →
`NamedSetOfFiles`, and `bbapi` walks that graph.

`--json` carries each file's `digest` and `size` as BES reports them. For a
single-file release the digest is the content identity, so a caller can compare
against a published tag without fetching the bytes.

**Gotcha:** identify a file by `pathPrefix` + `name`, never `name` alone. A
source file has an empty prefix while the generated file of the same name lives
under `bazel-out/k8-fastbuild/bin`, and a configuration transition writes to
`bazel-out/k8-fastbuild-ST-<hash>/bin`. On devel's `//...` sweep four names
collide across prefixes.

For CI phase profiling, start with:

```bash
bb view <runner-or-child-invocation> --lines=200000
bbapi invocation <runner-invocation>   # shows child invocations
bbapi tool-log list <runner-invocation>
bbapi tool-log cat <child-invocation> "process stats"
bbapi tool-log download <runner-invocation> command.profile.gz --all -o profiles/
```

The runner log line `Syncing existing repo...` identifies a warm outer `bb remote` runner
workspace, but it does not by itself prove the inner Bazel analysis cache survived. Check
Bazel's package/configuration counts, elapsed time, `targetConfiguredCount`, and
`command.profile.gz`. Treat `targetConfiguredCount` as the configured graph size/result
count, not by itself proof that those configured targets were recomputed; profile markers,
`discarding analysis cache` warnings, and time-to-first-action are better recomputation
signals.

## Bisecting Test Failures with Target History

When a test is failing and you need to find the commit that broke it, use target
history instead of `git bisect` — BuildBuddy already has all the results:

```bash
# 1. Check recent pass/fail history for the target (failures only)
bbapi target history --failures-only --label //path/to:test_target

# 2. Identify the transition point (last pass → first fail)
#    The output shows invocation IDs and commit SHAs for each run

# 3. Narrow to the commit range
git log --oneline <last-pass-commit>..<first-fail-commit>

# 4. Read the test log from the first failing invocation
bbapi target log <first-failing-invocation-id> test_target
```

This is much faster than `git bisect` because it doesn't require re-running the
test — the results are already in BuildBuddy's database.

## Diagnosing Executor Environments

Use `bb execute` to run one-off commands directly on a BuildBuddy executor to probe the container image, check installed tools, verify library paths, etc. Useful when builds fail due to missing dependencies or environment issues.

```bash
# Probe what's in a container image
bb execute \
  -exec_properties=container-image=docker://ghcr.io/agentydragon/rbe-container-image:latest \
  -- bash -c 'gcc --version; python3 --version; ldd --version | head -1'

# Check if a specific library exists
bb execute \
  -exec_properties=container-image=docker://ghcr.io/agentydragon/rbe-container-image:latest \
  -- bash -c 'find / -name "libstdc++.so*" 2>/dev/null'

# Test pip wheel compatibility (manylinux tags)
bb execute \
  -exec_properties=container-image=docker://ghcr.io/agentydragon/rbe-container-image:latest \
  -- bash -c 'python3 -m pip install --dry-run some-package==1.0'
```

`bb execute` runs on the default executor image (Ubuntu 16.04, glibc 2.23) unless you specify `-exec_properties=container-image=...`. Use `-exec_properties=workload-isolation-type=firecracker` to test with Firecracker isolation.

### Interactive debugging with `bb ssh`

For interactive debugging, start an SSH server on a BuildBuddy executor:

```bash
# On the executor (in one terminal)
bb ssh-server my-debug-session

# Connect from your machine (in another terminal)
bb ssh my-debug-session
```

This gives a full shell on the executor for investigating build failures, inspecting the filesystem, testing commands interactively, etc.

### Persistent dev boxes with `bb box`

`bb box create [name]` submits a 24-hour `bb execute` action that runs `bb ssh-server` inside a
Firecracker VM, then exits, leaving the VM reachable over SSH. The optional name becomes the action's
`runner-recycling-key`, so creating the same box again reconnects to the same runner; an unnamed box is
ephemeral. The grace period only applies after the last SSH client disconnects: the VM stays alive while
a client is connected, then survives the grace period before `bb ssh-server` exits and the runner is
released. `bb ssh-server` defaults that period to 1 minute and caps it at 5 minutes.

`bb box create` cannot size the VM. Requesting CPU, memory or disk means running the SSH server action
directly with the sizing exec properties, which is the one mechanism for a custom-sized box:

```bash
bb execute --remote_timeout=24h \
  -exec_properties=workload-isolation-type=firecracker \
  -exec_properties=network=external \
  -exec_properties=DockerUser=buildbuddy \
  -exec_properties=recycle-runner=true \
  -exec_properties="runner-recycling-key=my-dev-box" \
  -exec_properties="container-image=docker://ghcr.io/agentydragon/rbe-container-image:latest" \
  -exec_properties="EstimatedCPU=4" \
  -exec_properties="EstimatedMemory=8GB" \
  -exec_properties="EstimatedFreeDiskBytes=20GB" \
  -- bb ssh-server --grace_period=5m --idle_timeout=5m my-dev-box
```

Connect from another terminal with `bb ssh my-dev-box`. `bb ssh` tunnels over a userspace WireGuard
interface and carries SSH only: no port forwarding, and UDP cannot cross an HTTPS-only egress proxy, so
the client needs a network path that allows UDP to the WireGuard gateway.

## BuildBuddy Concepts

**Group ID**: BuildBuddy's organization identifier (e.g., `GR7963402054611859571`).
Scopes API queries to the org's data. Auto-detected by `bbapi` from a recent invocation's
ACL — no manual configuration needed.

**Workflow ID**: For repos using `buildbuddy.yaml` + GitHub app, workflow IDs are synthetic:
`WF#GitRepository:{group_id}:{repo_url}`. The `bbapi workflow run` command auto-constructs
this from the detected group_id and repo URL. `GetWorkflows` returns empty for these repos
(it only lists explicitly created workflows).

## Raw API Fallback

If `bbapi` is not available, use BuildBuddy’s protolet JSON API at `app.buildbuddy.io` directly
with curl. Read `devinfra/buildbuddy/bbapi/client.go` for how the CLI talks to the API
(generated gRPC calls and protolet JSON over HTTP). The API key comes from `BUILDBUDDY_API_KEY` env var, or
parse it from `~/.config/bazel/buildbuddy.bazelrc` (`x-buildbuddy-api-key=...`).

Proto definitions for request/response schemas:

- <https://github.com/buildbuddy-io/buildbuddy/blob/master/proto/buildbuddy_service.proto> (internal, ~70 RPCs)
- <https://github.com/buildbuddy-io/buildbuddy/blob/master/proto/api/v1/service.proto> (public, 9 endpoints)

## Known Limitations

**Fork PRs have BuildBuddy invocations only through `trusted-fork-pr-ci.yml`.**
GitHub Actions does not pass `BUILDBUDDY_API_KEY` to `pull_request` workflows
triggered by forks (head repo != base repo), so `ci.yml` skips `bazel-ci` for them.
Revisions authored by the agent identity or the repository owner run it
automatically through `trusted-fork-pr-ci.yml`; every other author waits for
review of the `fork-ci-review` environment. When investigating a fork PR that
has not run there, BuildBuddy has no record of the run — check GitHub Actions
logs directly instead.
