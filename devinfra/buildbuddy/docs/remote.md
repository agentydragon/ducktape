# `bb remote` Internals

How `bb remote` works end-to-end, from CLI invocation to Bazel execution on the
runner. Bare source paths refer to the
[BuildBuddy source](https://github.com/buildbuddy-io/buildbuddy).

Configuration behavior was checked on 2026-10-30 against CLI **5.0.466**, the
repo pin at the time. The repo now pins **5.0.500** (`nix/packages/bb.nix`).
The remote-specific parser checks below still refer to 5.0.466. The
upstream source was checked at commit
[`d84e5dfd`](https://github.com/buildbuddy-io/buildbuddy/tree/d84e5dfd97439eeefbbf247681de47f3960adc11).
CLI behavior and hosted-service behavior have separate versions; upstream server
source does not establish which revision the hosted service runs.

## End-to-end flow

### 1. CLI arg processing (local, no Bazel rc expansion)

Source: `cli/cmd/bb/bb.go`, `cli/parser/parser.go`,
`cli/remotebazel/remotebazel.go`

`bb remote` is a **bb CLI command**. Its local dispatch expands **`.bbrc`**
settings through `resolveBBCliCommandArgs` / `ResolveBBArgs`, including
`--runner_exec_properties` and `--bb_config` (see Configuration below).
It does **not** expand local **Bazel rc files** (`.bazelrc`, `~/.bazelrc`,
`/etc/bazel.bazelrc`) or Bazel `--config=X` flags. Those arguments pass to
Bazel on the hosted runner. A config present only in the caller's home rc
therefore has no effect there.

Direct local `bb build` / `bb test` instead expand both `.bbrc` and Bazel rc
files locally. In the 5.0.466 parser checked below, startup directives were
forwarded and `--ignore_all_rc_files` was added to prevent Bazel loading those
files a second time.
See [the local startup probe](bazelrc_startup.md) for the check on 5.0.500
and the historical startup-option loss.

**bb remote flags**: `bb help remote` lists the current set. Two matter for
git-state sync: `--skip_auto_checkout` skips the runner's automatic GitHub
checkout step; `--use_system_git_credentials` makes the runner use its own
pre-configured GitHub auth instead of `--repo.url`-embedded HTTPS + token.

`bbr` and the GitHub `bb-remote` action pass `--disable_retry=true` before the Bazel
verb or `--script`. The CLI otherwise retries the **entire remote command** after
some transient observer errors, even when the first runner accepted and ran it.
If observing the run fails, `bbr` asks BuildBuddy for the Bazel invocation it
minted: it follows a still-running invocation with `bbapi invocation watch` and
exits 0 when Bazel succeeded, keeping `bb`'s code otherwise. Elsewhere, treat
the outcome as unknown and inspect the outer runner and child Bazel invocation
IDs before manually resubmitting. This option
does not change Bazel's RBE action retries or remote cache. See the
[observed replay](../debug/ci_remote_cancellation/vm_shutdown_retry.md).
The explicit `=true` was required by CLI 5.0.466: its remote-flag removal
does not strip a bare boolean `--disable_retry` before forwarding Bazel startup
options.

**NOT a bb flag**: `--remote_header` is a Bazel flag. It must go after the
subcommand, otherwise bb puts it in Bazel startup options and Bazel rejects it.

### 2. `RunRequest` construction

Source: `cli/remotebazel/remotebazel.go` (`parseArgs`), `proto/runner.proto`

bb builds a `RunRequest` protobuf and sends it to the runner service via gRPC:

```text
RunRequest {
  repo: { url, commit_sha, patches[] }
  exec_properties: [from --runner_exec_properties]
  remote_headers: [from --remote_run_header]
  steps: [{
    run: "bazel <subcommand> <user-flags-as-is> <targets> <auto-configs>"
  }]
}
```

`<user-flags-as-is>` still contains the literal `--config=X` flags; expansion
happens on the runner.

**Auto-configs** (hardcoded in `parseArgs`): bb strips any user-supplied
`--bes_backend` and `--remote_cache`, then appends
`--config=buildbuddy_{bes_backend,bes_results_url,remote_cache}` and, for
`build` and non-remote `run`, `--remote_upload_local_results`.

For a specific `bbr build` or `bb remote build` call that needs locally
generated regular files downloaded, pass `--remote_build_event_upload=all`
after the Bazel verb. Bazel's default `minimal` BEP mode advertises their CAS
URIs without uploading them; `--remote_upload_local_results` alone does not
cover internal actions such as template expansion. `bbr` leaves this policy
to each caller. This flag does not guarantee runfiles or declared directory
contents; see the [upstream limitation](https://github.com/buildbuddy-io/buildbuddy/pull/12935#discussion_r3743154048)
and [Gazelle artifact diagnosis](../debug/bb_remote_peers_exhausted.md).

### 3. Runner bootstrap

Source: `enterprise/server/cmd/ci_runner/main.go`

The runner VM receives the `RunRequest` and:

1. **Git checkout**: fetches the commit, applies patches (local diffs).
2. **Writes `buildbuddy.bazelrc`** to the workspace root (`writeBazelrc`),
   defining the auto-config values:

   ```text
   common:buildbuddy_bes_backend --bes_backend=<runner's BES endpoint>
   … (bes_results_url, remote_cache, remote_executor likewise)
   ```

   Values are dynamic — they point to the BB environment that triggered the
   run.

3. **Invokes Bazel** with startup flags (`customBazelrcOptions`):

   ```text
   --bazelrc=buildbuddy.bazelrc --noworkspace_rc --bazelrc=.bazelrc
   ```

   The workspace `.bazelrc` is explicitly loaded **after** the generated rc,
   giving its directives higher file precedence. `--noworkspace_rc` prevents
   a double load. These flags do not disable the runner's system or home rc.
   Explicit command-line flags and config expansion also affect final values.

### 4. Bazel execution on the runner

Bazel on the runner reads `buildbuddy.bazelrc` then `.bazelrc` and expands all
`--config` flags — `--config=rbe` from the workspace `.bazelrc`,
`--config=buildbuddy_*` from `buildbuddy.bazelrc`.

Remote execution requires `--remote_executor`, supplied directly or through
rc/config expansion. In this repo, the workspace `.bazelrc` imports
`devinfra/bazel/rbe.bazelrc`, which enables `--config=rbe` for build-like
commands; callers need not repeat it. `bb remote` alone does not imply
that nested Bazel actions execute remotely.

## Credential and locality boundary

`bb remote` makes two BuildBuddy hops that do not share the caller's Agentplane identity. The
local `bb` CLI sends the outer `BuildBuddyService.Run` request, which a local egress proxy can
authenticate by substituting a placeholder in a whole header or metadata value. BuildBuddy then
starts Bazel on the hosted runner. That process reads `RunRequest.steps[].run` outside the local
Sandbox and makes its own nested BES, cache and Remote Execution requests, without the caller
Pod's workload token or egress path, so a placeholder copied into `steps[].run` stays inert.

For staging's projected BuildBuddy key, its exposure and the agent-container execution policy,
see [Agentplane hosted-run authentication](../../../agentplane/docs/buildbuddy_remote_auth.md).
Choose the client using the [Bazel execution guide](../../docs/bazel_configuration.md#execution-environments-and-entry-points).

## Git state synchronization

Source: `cli/remotebazel/remotebazel.go` (`Config`)

`bb remote` mirrors your local working tree to the runner as a base commit +
patchset —
["automatic git-state mirroring"](https://www.buildbuddy.io/docs/remote-bazel/)
in BuildBuddy's docs. Three phases:

### Phase 1: Determine remote (`determineRemote`)

Runs `git remote -v`, picks a fetch remote. With multiple remotes, prompts the
user and caches the selection in `.git/config`.

### Phase 2: Find base branch + commit (`getBaseBranchAndCommit`)

When `--run_from_branch` and `--run_from_commit` are both empty (auto mode):

1. `getCurrentRef()` → `git symbolic-ref --short HEAD` → e.g. `feature-x` (or
   parses "detached at \<ref\>" from `git branch` output)
2. `branchTrackedRemotely(remote, "feature-x")` → checks if
   `refs/remotes/origin/feature-x` exists locally
3. If yes: `commitTrackedInRemoteBranch(remote, "feature-x", "HEAD")` →
   `git merge-base --is-ancestor HEAD refs/remotes/origin/feature-x`
   - If HEAD is an ancestor of (or equal to) the remote tracking ref:
     `branch=feature-x`, `commit=<HEAD SHA>`
   - If HEAD is ahead (unpushed commits): falls through to default branch
4. **Fallback** (branch doesn't exist remotely, or has unpushed commits):
   - `branch = defaultBranch` (e.g. `devel`)
   - `commit = git rev-parse devel@{upstream}` — the **remote-tracking** commit
     (e.g. `origin/devel`), so an unpushed local `devel` tip is never used as
     the base; unpushed commits are sent as patches instead. Falls back to
     `git rev-parse devel` (the **local** ref) only when `devel` has no
     upstream configured.
   - Resolving `@{upstream}` needs a **local** `devel` branch with tracking
     config — see Gotchas for the CI case.

Net effect: with the current ref on the remote and HEAD an ancestor of it, the
base is HEAD and patches carry only uncommitted changes; in every other case
(unpushed branch, HEAD ahead, detached ref not on remote) the base is
`devel@{upstream}` and patches carry everything since it.

### Phase 3: Generate patches (`generatePatches`)

A patchset of everything that differs between the base commit and the current
working tree:

1. `git diff --binary <baseCommit>` — all tracked changes in one patch
   (`--binary` is inert for text diffs and the only applyable form for binary
   ones, deletions included)
2. `git ls-files --others --exclude-standard` → for each untracked file,
   `git diff --no-index --binary /dev/null <file>` (synthetic "add file" patch)

Patches travel as `RepoState.Patch[]` in the `RunRequest`; the runner clones
at the base commit/branch and `git apply`s each, reproducing your local
working tree.

### Gotchas

- **Fallback base is `origin/devel` via `@{upstream}`**: needs a **local**
  `devel` branch with tracking config. A CI checkout (`actions/checkout`)
  creates only `origin/devel`, so both `@{upstream}` and the
  `git rev-parse devel` fallback fail — `bench-remote-bazel.yml` creates a local
  `devel` ref, and `bazel-ci.yml` avoids the fallback with `run_from_commit`. A stale `origin/devel` puts the diff base hundreds of
  commits behind HEAD: a huge patchset — on `bb` < 5.0.445, possibly an
  unappliable one (next bullet) — instead of the small diff you expect.
  `devinfra/buildbuddy/bbr/bbr.py`'s `check_base_branch_freshness()` **refuses to run** when
  the tracked base looks stale (`BBR_ALLOW_STALE_BASE=1` overrides); it
  deliberately never fetches (the incident heads-up in the next bullet is its only network call), so on
  that error run `git fetch <buildbuddy-remote> <default-branch>` (and the
  current branch, if pushed, so bb can base on it directly) and retry. Session
  setup (`devinfra/claude/reconcile_bbr_remote.sh`) fetches once, at session
  start.
- **`bbr` warns about open BuildBuddy incidents:** before a real run it reads the open `status`+`build-buddy-cloud`
  issues of `buildbuddy-io/buildbuddy-status` (the data behind status.buildbuddy.io, which the page's own "up"
  badge does not reflect for remote execution) and prints them on stderr. Advisory only: 3-second timeout, cached
  5 minutes in `$XDG_CACHE_HOME/bbr/`, skipped for `--dry-run` and with `BBR_SKIP_INCIDENT_CHECK=1`. A failed
  lookup prints one line saying the status is unknown.
- **A deleted binary file made the patchset unappliable on `bb` < 5.0.445**:
  `generatePatches` ran `git diff --binary` only for files it detected as
  _modified_ — `isBinaryFile` ran `file --mime` on the working-tree path,
  which cannot classify a deleted file — so a binary file **deleted** since
  the diff base landed in the plain-text patch as a content-less stub, and the
  runner's `git apply` died with
  `cannot apply binary patch to '<file>' without full index line`: every run
  broke during git setup, even on a fresh base, until the deleting commit was
  pushed (moving the base past it). Fixed upstream in
  [buildbuddy#13067](https://github.com/buildbuddy-io/buildbuddy/pull/13067)
  (unconditional `--binary`), released in `bb` 5.0.445; the repo consumes the
  stock release.
- **`--run_from_commit` disables patches**: the runner checks out exactly that
  commit. Patches are only generated when BOTH `--run_from_branch` and
  `--run_from_commit` are empty. Do NOT use `--run_from_commit` in wrapper
  scripts — it silently drops all uncommitted local changes.
  CI deliberately supplies both flags: the commit pins the source while the
  event's branch populates BuildBuddy's `BRANCH_NAME` metadata and branch filters.
- **Local clone sources cannot be fetched by hosted runners**: `bbr` rejects
  filesystem paths and `file://` remotes after applying Git's `insteadOf` rewrites.
  Configure a reachable Git remote and select it with
  `git config buildbuddy.remote-bazel-remote-name <name>`.
- **Large patchsets**: all untracked files are included — a stale `bazel-bin`
  symlink or large generated files can bloat the patchset (`.gitignore`'d
  files are excluded via `--exclude-standard`).
- **Repo-scoped Claude sessions' git `insteadOf` rewrite defeats the
  `github-no-proxy` remote**: web sessions rewrite `origin` to a local
  git-mirroring proxy (`http://127.0.0.1:<port>/git/...`) that the cloud
  runner can't reach, so `devinfra/claude/web_setup.sh` and
  `devinfra/codex_cloud/setup.sh` add a `github-no-proxy` remote pointing
  straight at GitHub, selected via `buildbuddy.remote-bazel-remote-name` (bb
  resolves the URL via `git remote get-url`, which applies the effective
  config). Some sessions ALSO install a **global**
  `url."http://local_proxy@127.0.0.1:<port>/git/".insteadOf = https://github.com/`
  rule, which rewrites **any** remote matching that literal prefix —
  `github-no-proxy` included — back to the same unreachable proxy. Fix: give
  `github-no-proxy` a URL outside the literal prefix, e.g.
  `https://github.com:443/<owner>/<repo>` (functionally identical but not
  literally prefixed, so `insteadOf` skips it).

## Flag taxonomy

- `--runner_exec_properties=K=V` (bb CLI → `RunRequest.ExecProperties`):
  runner VM platform (disk, recycling)
- `--remote_run_header=K=V` (bb CLI → `RunRequest.RemoteHeaders`): gRPC
  metadata for the runner execution request
- `--remote_header=K=V` (Bazel, after the subcommand): gRPC metadata for RBE
  actions (API keys, container image overrides)
- `--build_metadata=K=V` (Bazel, after the subcommand): BES metadata —
  `ROLE=X` → invocation role, `TAGS=a,b` → tags

For bbr's layered configuration (repo config, session bazelrc, env vars), see
`bbr --help`.

## Bazel linux-sandbox and Docker

Bazel's linux-sandbox (non-hermetic mode, the default) creates a new mount
namespace but **inherits the entire host filesystem read-only**, then
selectively makes output paths writable. It does NOT hide host paths.
([`linux-sandbox-pid1.cc`](https://github.com/bazelbuild/bazel/blob/master/src/main/tools/linux-sandbox-pid1.cc)
`MakeFilesystemMostlyReadOnly()` iterates `/proc/self/mounts` and remounts
everything `MS_RDONLY` except whitelisted writable paths.)

**Docker socket access**: `/var/run/docker.sock` is always accessible inside
the sandbox — Unix socket `connect()` works through read-only mounts
(read-only blocks file creation/modification, not socket operations).
`--sandbox_add_mount_pair` is only needed in hermetic mode (`-h`, with
`pivot_root`).

**Docker load gotcha**: `tarfile.TarFile.add()` on symlinks (like Bazel
runfiles) records them as symlink entries with absolute target paths; Docker
extracts and follows them, failing on sandbox-internal targets. Fix:
`tarfile.open(..., dereference=True)` to store file content instead.

## Firecracker VM boot sequence

BuildBuddy Cloud selects action isolation with `workload-isolation-type`; its
current [RBE platform documentation](https://www.buildbuddy.io/docs/rbe-platforms/)
lists `oci` as the default and `firecracker` as an option.

Two hosted actions on 2026-11-11 ([first](https://app.buildbuddy.io/invocation/98e6f327-4c37-43e4-9de0-ef2d953656ab),
[second](https://app.buildbuddy.io/invocation/8d31c267-07dc-49cd-a960-47e95f89ba94))
reported `/dev/vda` mounted at `/` and `/dev/vdb` mounted at `/workspace`, both
`ext4`, in `peakFileSystemUsage`. Their boot logs show writable `rootfs` and
`workspacefs` drives, with the workspace hot-swapped per action and no `/dev/vdc`
or overlay setup. This is evidence for these hosted actions only; the service's
BuildBuddy revision and overrides are not exposed. `peakFileSystemUsage` itself
reports only `/` and `/workspace`, so it is not a complete guest mount table.

### BuildBuddy v2.321.0 source behavior

The checked-in source reference is BuildBuddy v2.321.0, commit
[`1d2cfd8`](https://github.com/buildbuddy-io/buildbuddy/commit/1d2cfd8b2b8e3c37342c68b972f1218247ff00d4).
The hosted revision is unknown, so this version is a comparison, not a claim
about the hosted service. Its [Firecracker configuration](https://github.com/buildbuddy-io/buildbuddy/blob/v2.321.0/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L1841-L1884)
supports two layouts:

- With chunked snapshot sharing enabled, the host supplies a writable merged
  `rootfs` on `/dev/vda` and the writable `workspacefs` on `/dev/vdb`.
- Otherwise, it supplies read-only `containerfs` on `/dev/vda`, writable
  `scratchfs` on `/dev/vdb`, and the writable `workspacefs` on `/dev/vdc`;
  `goinit` overlays `scratchfs` over `containerfs` for the root filesystem.

In a boot without `-defer_rootfs_mount`, the [v2.321.0 `goinit`](https://github.com/buildbuddy-io/buildbuddy/blob/v2.321.0/enterprise/server/cmd/goinit/main.go#L240-L282)
is the VM's init process, not the image's `/init`. It mounts the selected root
filesystem, sets `PATH` to
`/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, and mounts the
guest pseudo-filesystems. The [v2.321.0 `vmexec`](https://github.com/buildbuddy-io/buildbuddy/blob/v2.321.0/enterprise/server/vmexec/vmexec.go#L420-L450)
service mounts and unmounts the workspace at `/workspace` for each action; the
host communicates with it over vsock.

### Implications for container images

These details follow from the v2.321.0 init path; the hosted service may use a
different revision or configuration.

- **`goinit` does NOT run the container's `/init` or `systemd`.** NixOS activation
  scripts, `envfs`, and the `programs.nix-ld.enable` `systemd` unit never run.
- **`PATH` is hardcoded** to FHS paths. NixOS tools at
  `/run/current-system/sw/bin/` are not on `PATH`.
- **`envfs` never starts** — `/bin/bash` must be a real file/symlink, not a FUSE
  resolution.
- `goinit` writes `/etc/hostname`, `/etc/hosts`, and `/etc/resolv.conf` during
  boot.
- **Container rootfs is `ext4`** — all symlinks into `/nix/store/` resolve
  correctly (the whole store is in the `ext4` image).
- **NixOS glibc searches `nix-store` paths only** — not
  `/lib/x86_64-linux-gnu/`, `/usr/lib/`, or `/etc/ld.so.cache`. A
  dynamically-linked binary downloaded at runtime (like Bazel from `bazelisk`)
  fails to find `libstdc++.so.6` unless `LD_LIBRARY_PATH` is set or `nix-ld` is
  active.

## Limitations

### Run shell commands with `bb remote --script`

`bb remote` dispatches recognized Bazel subcommands, including `mod` and
`vendor`, to the runner. For shell commands or bb-specific commands, use
`--script`. Disable client retries for a one-shot run.

```bash
bb remote --disable_retry=true --script 'git --no-pager status --short'
```

The CLI can treat a canceled invocation as a transient error and submit the script
again under a new ID. If a raw client is still running with retries enabled, stop
that client before canceling its remaining invocations. Check the outer runner
and any child Bazel invocations separately.

**Gotcha: `git` can page inside `--script`.** A `git diff` there stopped at `less`'s `:` prompt
and hung the run until the client's 28-minute timeout (2026-09-26); the same script with
`git --no-pager` finished in about a minute. Use `git --no-pager`, or `export GIT_PAGER=cat` at
the top of the script.

### Output stream separation

Source: `cli/remotebazel/remotebazel.go` (`streamLogs`, `printLogs`),
`cli/log/log.go`

Remote Bazel output (event log chunks) and ANSI cursor control both go to
**stdout**; CLI messages (`log.Printf`, `log.Warnf`) go to **stderr**.
Interactive mode (`terminal.IsTTY(os.Stdin) && terminal.IsTTY(os.Stderr)`):
`streamLogs()` polls `GetEventLogChunk()`, redrawing "live" chunks with ANSI
cursor escapes. Non-interactive (piped): `printLogs()` waits for each chunk to
finalize and writes raw bytes, no ANSI escapes.

**Extracting clean output programmatically**:

1. **Make stdin or stderr non-interactive** — piping stdout alone does not
   disable the interactive renderer, which checks stdin and stderr. Redirecting
   stderr in this example selects raw chunk output:

   ```bash
   RESULT=$(bb remote query 'deps(//foo)' 2>/dev/null)
   ```

2. **Pass `--invocation_id=<uuid>` after the verb**, then fetch logs post-hoc
   via the BuildBuddy API. `bbr` does this automatically, prints the ID before
   and after the run, and records it with `--invocation-id-file=PATH`
   (§ Invocation IDs).
3. **`--script` + file redirect** — redirect bazel output to a file on the
   runner, download via `--remote_download_regex`.

## Invocation IDs

A remote run produces two invocations:

- **Outer (runner)**: minted server-side by hostedrunner, passed to ci_runner
  via `--invocation_id`, returned to the CLI in `RunResponse` — the ID
  `--invocation_id_file` records. Carries the runner log; its recorded command
  is `remote <cmd> <first-target>`.
- **Inner (Bazel)**: the `bazel` invocation ci_runner executes, carrying
  targets, test results, and artifacts. Bazel mints its ID randomly unless
  `--invocation_id=<uuid>` appears after the verb — bb forwards bazel args
  verbatim, and ci_runner's bazel wrapper strips the flag only from the
  `EXPLICIT_COMMAND_LINE` UI metadata, not from the real command. It links
  back to the outer run via `PARENT_INVOCATION_ID` build metadata.

`bbr` mints the inner ID itself (uuid4, appended after the verb) and prints it
before the run and in the post-run summary. For scripting, either pass your
own `--invocation_id=<uuid>` after the verb (adopted, not overridden) or use
bbr's own `--invocation-id-file=PATH` flag, which writes the ID to that path
before the run. If the task already has a scratch directory, set `scratch` to it.

```bash
scratch="${scratch:-${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/build-diagnosis}"
bbr --invocation-id-file="$scratch/invocation-id" test //devinfra/buildbuddy/ci:test_live_test_status
bbapi invocation "$(cat "$scratch/invocation-id")"
```

Use the inner ID for a single Bazel invocation. With the outer ID,
`bbapi artifact list` includes both the child Bazel outputs and any files
the runner uploaded from its steps.

**Rejected: reading the ID back from `--invocation_id_file`.** bb writes that
file once, at the end of a successfully tracked run, and bbr pointed every run
at one shared per-user path — so a concurrent, failed, or interrupted run
leaves another run's ID in place for the post-run read to report (observed
2026-08-27: a `bbr test //cluster/...` run reported a concurrent run's
`remote test //haku/console/x/...` invocation). A per-run file would fix the
race but still name only the outer invocation; the outer ID stays discoverable
from bb's own "Streaming remote runner logs to:" line. A bbr-written shared
default file (`~/.cache/bbr/last_invocation_id`) has the same cross-run
trampling for whoever reads it — recording is opt-in and per-run via
`--invocation-id-file`.

## Downloaded artifacts land under `bb-out/bazel-out/`, NOT `bb-out/bazel-bin/`

Outputs fetched back by `--remote_download_outputs=toplevel` or
`--remote_download_regex=...` land at
`bb-out/bazel-out/<config>/bin/<pkg>/<name>`; `<config>` is `k8-fastbuild` for
our standard Linux x86_64 RBE builds. **There is NO
`bb-out/bazel-bin/<pkg>/<name>` convenience symlink** — it exists only in
local Bazel workspaces. Consumers of bb-remote-built artifacts (e.g.
`publish-oci-image.yml`) must use the full path. For a worked example, see the [Python lockfile workflow](../../docs/lockfiles.md#python-requirements).

### Run repository writers remotely and retrieve a patch

For generators that modify tracked workspace files, run them through `bbr --script`
and upload a patch from `$BUILDBUDDY_ARTIFACTS_DIRECTORY`. This avoids downloading
an entire executable runfiles tree. On 2026-11-21, `--run_remotely=false` built
`//model_catalog:generate_nix` successfully but its downloaded Python runtime failed
with `ModuleNotFoundError: No module named 'encodings'`; the remote script below
completed both generators and returned a patch that applied locally.

From the checkout, with the generator edits already present and generated files clean:

```bash
scratch="${TMPDIR:-/tmp}/agents/2026_11_21/model-rosters"
mkdir -p "$scratch"
bbr --script='set -eu
bazelisk run //cluster/cdk8s:generate_manifests
bazelisk run //model_catalog:generate_nix
mkdir -p "$BUILDBUDDY_ARTIFACTS_DIRECTORY"
git diff --binary -- cluster/generated cluster/k8s cluster/parked model_catalog/claude-wrappers.json > "$BUILDBUDDY_ARTIFACTS_DIRECTORY/model-manifests.patch"'
```

Use the task's start date and scratch name. Set `invocation_id` to the **outer** invocation ID from
`Streaming remote runner logs to:`. The script's Bazel invocations have separate IDs.
Keep these generated files unchanged locally until applying the patch. The diff above
captures tracked files only; a generator adding files also needs `git add -N` for those
output paths on the remote runner before exporting the diff.

After the script exits successfully, download the patch by its step label and filename.
In Agentplane, check `agentplane egress rules` and set `BUILDBUDDY_API_KEY` to the
reviewed `agentplane-credential-buildbuddy` placeholder for the local `bbapi` command.

```bash
bbapi artifact download "$invocation_id" 'steps[0]/model-manifests.patch' -o "$scratch/model-manifests.patch"
git apply --check "$scratch/model-manifests.patch"
git apply "$scratch/model-manifests.patch"
bbr test //cluster/cdk8s:test_generate_manifests //model_catalog:test_nix
```

The script runs on BuildBuddy, where the runner supplies its own Bazel credentials.
Do not pass Agentplane's literal credential placeholder as a Bazel `--remote_header`
to that remote process: substitution happens at the Sandbox egress proxy, not on the
remote runner.

### Checking a generated tree after download

A successful local writer only shows that it processed the input it received; it
does not establish that the downloaded tree matches the current build outputs.
Run the adapter's review-tree equality check and its normal smoke check. If the
diff shows removed files left behind or stale bytes at file ends, preserve the
writer's downloaded input and destination, then compare both with the remote
invocation artifact when available to identify which side is stale.

If the local downloaded tree is stale, stop commands using that checkout and
move aside only its idle, clone-owned `bb-out/` directory. Rerun the same
`bbr` command with the same remote-cache settings, then repeat the equality and
smoke checks. Keep the old tree for comparison; do not clear shared caches or
disable remote caching as a first response.

## Server-side: how `Run` becomes an RE action

Source: `enterprise/server/hostedrunner/hostedrunner.go`

`runnerService.Run()` translates the bespoke `RunRequest` into a standard
Remote Execution API action:

1. Uploads the input root (ci_runner + support files) to CAS, and each
   `RepoState.Patch[]` blob via bytestream — CAS URIs become `--patch_uri`
   args
2. Base64-encodes the steps YAML into `--serialized_action`
3. Builds a `Command` proto running ci_runner with backend endpoints
   (`--bes_backend`, `--cache_backend`, `--rbe_backend`), repo state
   (`--target_repo_url`, `--pushed_branch`, `--commit_sha`, `--patch_uri`),
   and `--invocation_id`
4. Calls standard RE `Execute()` (`SkipCacheLookup: true`,
   `DigestFunction: BLAKE3`), waits for the first `Operation` (execution
   created), returns the invocation ID to the CLI

### Client-side completion tracking

The CLI tracks the execution over two parallel paths:

- **BB bespoke API** (`BuildBuddyServiceClient`): `GetEventLogChunk` for live
  log streaming, `GetInvocation` for final invocation metadata, `GetExecution`
  to look up the execution ID, `CancelExecutions` on interrupt
- **Standard RE API** (`ExecutionClient`): `WaitExecution` on the execution ID
  for the final `ExecuteResponse` (exit code)

The bespoke APIs exist because RE `WaitExecution` only provides `Operation`
status updates, not live stdout or invocation-level metadata.

### Lost remote runners

`wait for run result: wait execution: rpc error: code = Internal desc = stream closed with task still claimed`
is the scheduler's terminal verdict for the runner task, not a client stream timeout: `bbapi execution
<outer invocation>` shows `COMPLETED`, status 13, with that message and no worker timestamps.

- **Mechanism** (`enterprise/server/scheduling/scheduler_server/scheduler_server.go`, `LeaseTask` and
  `reEnqueueTask`): the executor running the task lost its lease stream (stream error or lease expiry). A task
  may wait for its executor to reconnect only if it is retryable or the scheduler itself is shutting down.
  Remote Bazel always sends `DisableRetry: true` (`cli/remotebazel/remotebazel.go`; the CLI retries itself
  unless `--disable_retry=true`, which we pass), so the scheduler deletes the task and fails the execution.
- **Effect:** the runner's own and child Bazel invocations end `DISCONNECTED`; there is no verdict to
  reattach to. Outer IDs `7846bcb0`, `fd8816bd`, `f0cb499a`, `ea1d448f` (2026-12-01) all show this.
- **Handling:** `bb-remote` annotates the job (`BuildBuddy remote runner lost`) and
  [`rerun-lost-ci-runner.yml`](../../../.github/workflows/rerun-lost-ci-runner.yml) reruns a first attempt
  whose only failures carry that annotation. `bbr` users resubmit by hand. Executor loss itself is upstream;
  BuildBuddy does not expose which executor died or why.

## Configuration sources and precedence

### CLI options: `.bbrc`

Source: `cli/cmd/bb/bb.go` (`resolveBBCliCommandArgs`),
`cli/parser/parser.go` (`consumeBBRCFileOptions`, `parseBBRCConfig`),
`cli/parser/bbrc/bbrc.go`

`bb remote` supports native repository and user configuration. `.bbrc` uses
rc-style sections for **bb CLI options**, including outer runner properties:

```text
remote --runner_exec_properties=workload-isolation-type=firecracker
remote --runner_exec_properties=recycle-runner=true
remote:large --runner_exec_properties=EstimatedComputeUnits=8
```

Select the named section with `bb remote --bb_config=large build //target`.
Bazel options belong in `.bazelrc`; Bazel named configs use `--config`, not
`--bb_config`.

The workspace root is the first ancestor of the current directory containing
`MODULE.bazel`, `WORKSPACE`, or `WORKSPACE.bazel`. Intermediate directories
do not contribute additional `.bbrc` files.

Files are read in increasing precedence order:

1. Workspace `.bbrc`.
2. Home `~/.bbrc` (higher precedence than workspace).
3. Explicit, repeatable startup flags `--bbrc=PATH`, in argument order.

Command-line options follow the default rc options. Repeatable options
accumulate; precedence does not replace an entire property list. Named configs
expand where selected. `--ignore_all_bb_rc_files` disables all these files;
`--bbrc=/dev/null` stops subsequent explicit files, but does not disable the
implicit workspace/home files.

The repo's root `.bbrc` supplies the runner image, resource defaults, snapshot
policy, and clock workaround. Both `bbr` and the GitHub `bb-remote` action
invoke native `bb remote`, so they share these settings without parsing rc
files themselves. CI overrides resources and candidate images explicitly.
`devinfra/update_image_pin.py` updates the runner image in `.bbrc` when repinning
`devinfra/image_pins.json`.

`bbr` adds session metadata (`BBR_BAZELRC`), a stale Git-base check, mounted
credential-file loading, and inner invocation-ID reporting/recording. Remote
options go before the Bazel verb, e.g. `bbr --timeout=10m test //target`.
Its dry-run prints the forwarded command; native `.bbrc` expansion happens
only when `bb` executes.

Validation on 5.0.466 (the 2026-10-30 pin): an explicit `.bbrc` containing
`remote --timeout=cli-doc-audit-invalid-duration` caused the remote parser to
reject that exact duration before submitting a remote run.

### YAML configuration and Git settings

Source: `cli/config/config.go`, `cli/storage/storage.go`, `cli/login/login.go`,
`enterprise/server/workflow/config/config.go`

- CLI YAML files are **`~/buildbuddy.yaml`** and
  **`<workspace>/buildbuddy.yaml`**, loaded in that order. Their CLI schema
  contains `plugins` and `local_cache`, not runner platform defaults.
- `$BUILDBUDDY_CONFIG_DIR` controls CLI storage (default OS user config dir +
  `/buildbuddy`), **not the location of that YAML file**.
- Hosted BuildBuddy workflows use `actions` in `buildbuddy.yaml`. That server
  schema includes per-action `platform_properties`, `container_image`, and
  `resource_requests`; it is a separate consumer from `bb remote`.
- `.git/config [buildbuddy]` stores API key (`api-key`), selected remote name,
  and default branch. `Warning: Failed to cache default branch … in .git/config`
  (seen when `bbr` ran from a Claude Code session; cause not traced) is cosmetic:
  `bb remote` re-detects the default branch on every run.

For `bb remote`, an API key supplied in the command's
`--remote_header=x-buildbuddy-api-key=…` takes precedence over
`BUILDBUDDY_API_KEY`, then `.git/config`, then interactive login. These are
resolution sources, not instructions to copy credentials between environments.

Other environment settings:

- `BUILDBUDDY_CACHE_DIR` — overrides CLI cache storage.
- `BB_USE_BAZEL_VERSION` — overrides Bazel version, ahead of `USE_BAZEL_VERSION`.
- `BB_DISABLE_SIDECAR=1` or `true` — disables the local sidecar. `CI` or
  `--build_metadata=ROLE=CI` instead enables synchronous sidecar writes when
  needed; CI alone is not the explicit disable switch.
- `GIT_REPO_DEFAULT_BRANCH` — overrides default branch detection for
  `bb remote`.
- `BUILDBUDDY_REMOTE_RUNNER` — overrides the `bb remote` runner endpoint.
- `BAZELISK_SKIP_WRAPPER=true` — makes bb behave as plain Bazelisk.

Bazel flags for `bb remote` are forwarded to the hosted Bazel process, which
reads its own rc files, including the checked-out workspace `.bazelrc` and
ci_runner's generated `buildbuddy.bazelrc`. Caller-local Bazel rc files are
not implicitly copied there.
