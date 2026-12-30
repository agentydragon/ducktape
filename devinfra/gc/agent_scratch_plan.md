# Agent scratch and Nix store cleanup

`workspace-gc` is part of the tooling for running agents on a Nix workstation. The observations
below inform future cleanup design; they do not establish a retention policy or authorize deleting
the contents of temporary workspaces.

## What we saw on wyrm2

On 2026-12-03, after a `workspace-gc --prune` run, an inventory found roughly 3,300 live indirect
Nix GC root links through `direnv` in 109 directories under `/tmp`. Of those directories, 90 had
Git metadata but were not registered in the Ducktape or Gaffer worktree lists. Foreign-clone
discovery currently starts from Bazel output-base workspaces, so it can miss other clones.

The live roots pointed directly to 209 distinct store paths totaling about 29 GiB in logical NAR
sizes. After the owner deleted the `agents/` trees under `/tmp/codex-agentydragon` and
`/tmp/claude-agentydragon`, roughly 1,260 of those links no longer resolved; about 2,060 remained
live elsewhere, mostly under `/tmp/agents`. Removing a workspace can leave its indirect link in
`/nix/var/nix/gcroots/auto` dangling. Nix GC can remove stale links and collect paths that no
remaining root retains.

During a subsequent Nix GC, 142 registered `-source` paths contained Ducktape repository markers
and totaled about 33 GiB of logical NAR sizes; 61 were directly referenced by live temporary
`direnv` roots. These are point-in-time counts, not physical disk usage or proven savings: store
paths may be retained by other roots and can share hard-linked files. `/tmp` is on a separate
filesystem from `/nix` on this host.

After the owner ran `nix-collect-garbage -d`, they reported it freed roughly 1 GiB. A repeat
inventory found 63 matching Ducktape source paths (~14.4 GiB logical NAR), of which 61 were
directly referenced by live temporary `direnv` roots. The drop from 142 illustrates why the
logical sum does not predict physical space recovered: many source snapshots share files.

The root flake's source-copy behavior and the available alternatives are investigated in
[devshell activation slowness](../../nix/debug/devshell_activation.md). Tracking issue
[#21885](https://github.com/agentydragon/ducktape/issues/21885) links that investigation and the
open path-based devshell proposal, [#20561](https://github.com/agentydragon/ducktape/pull/20561).
Reducing new whole-repository copies and releasing roots from old scratch environments address
different parts of the problem.

## Ideas to consider

- Discover and classify stale `direnv` environments and their Nix roots under temporary
  workspaces, including `/tmp/agents` and other `/tmp` paths, even without a Bazel output base.
  Preserve live sessions and workspace changes. Report shared roots and estimate actual
  reclaimable space without double-counting shared closures or hard links; run Nix GC only as an
  explicit step.
- Consider a manually invoked cleanup that scans dated agent scratch directories such as
  `/tmp/<subdir>/agents/YYYY_MM_DD` and prunes old, abandoned tasks. Age alone does not prove a
  directory is inactive or that its scratch work is disposable; preserve live sessions and
  unique work, and surface ambiguous cases for review.
- Alternatively, consider setting `TMPDIR` to a dated directory in agent wrappers. Determine how
  this interacts with existing session lifetimes and scratch paths before choosing that design.
- Extend the review of Claude per-session Bazel output bases in `~/.claude/session-env` to cover
  abandoned sessions whose workspace still exists. `workspace-gc` already handles bases with a
  missing or temporary workspace, but retains bases pointing at a live main checkout. On wyrm2,
  the session environments occupied about 27 GiB after the workspace cleanup. Determine session
  ownership and liveness before reclaiming a base; an absent Bazel server alone does not prove an
  idle session will not use it again.
