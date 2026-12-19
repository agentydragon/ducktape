# `tmp_pack_*` inflation in wyrm2's ducktape clone

Status: root cause found and repaired on wyrm2 (2026-12-19 02:30 PST); verify no new files
appear. Config was never changed: `maintenance.auto` is still git's default. Per-clone policy
lives in `devinfra/git/clone_config.sh`; linked worktrees share its config.

## Symptom

- `~/code/ducktape/.git/objects/pack/tmp_pack_*`: complete, mode `0444`, ~286 MiB each. They show
  up as `garbage` in `git count-objects -v` (`size-garbage` is in KiB).
- 151 files / 40.5 GiB on 2026-12-18 (root partition 99% full); regrew to 51 files / 14 GiB
  within hours.
- Bursts 20–60 s apart during heavy agent activity.
- Each file is a different pack with ~801K objects; the repo has ~785K reachable objects, so each
  is about a whole-repo repack, not a fetch.

## Root cause

A zero-byte loose object, `.git/objects/99/5650e5ce…`, dated 2026-12-12 22:43 (root partition
nearly full). A worktree index (`.git/worktrees/tree1`, an agent staging a test file at that
minute) still referenced it.

`git maintenance run --auto --detach` (started after `commit`/`fetch` in any worktree) runs
`git repack -d -l --cruft --cruft-expiration=2.weeks.ago --write-midx`, whose `pack-objects` uses
`--all --reflog --indexed-objects`. It wrote the whole pack, then aborted reading the empty object
(`fatal: loose object … is corrupt`, exit 128, ~19 s). Git does not remove the finished temp pack,
so every maintenance run left one. Detached maintenance discards stderr, so nothing showed it.

## How it was found

- `/proc` watcher (poll `git` processes with `maintenance|repack|pack-objects|index-pack`, log
  command line, `cwd`, parent chain every ~0.25 s): caught the chain `maintenance` → `repack` →
  `pack-objects` in an agent worktree, 22 s before a new file appeared.
- Tetragon exit events in Loki (90-day retention; `kubectl -n loki port-forward svc/loki-read
31000:3100`): ``{namespace="tetragon",container="export-stdout",node_name="wyrm2"} |= "process_exit"
|~ `"binary":"[^"]*/git"` ``. They carry binary, parent, `cwd`, `status`, `signal`; `process.arguments`
  is stripped on purpose (`fieldFilters` in `cluster/cdk8s/tetragon.py`: command lines can hold
  tokens). They showed `pack-objects` exiting 128, not signal kills.
- The same repack run by hand, with stderr visible, printed the error.

## Repair

1. Delete the empty object file; the repack then failed with `unable to read <id>`, naming the
   index that references it: scan `.git/index` and `.git/worktrees/*/index` for the id's 20 bytes.
2. Recreate it from the file on disk when `git hash-object <file>` equals the id:
   `git hash-object -w <file>`. This adds one object and leaves the worktree alone.
3. Rerun the repack (exit 0: 17 packs → 2). Delete the temp files:
   `find .git/objects/pack -name 'tmp_pack_*' -mmin +5 -delete` (check that no `git repack` or
   `pack-objects` is running).
4. `git fsck --connectivity-only` printed only stale commit-graph errors (the repack pruned
   unreachable commits that the commit-graph still listed). `git commit-graph write --reachable
--changed-paths` fixed it: `fsck` then exits 0.

## Open

- A zero-byte loose object can recur whenever the root partition fills: it makes every later
  repack fail and leaves a ~286 MiB temp pack per run. Find one with
  `find .git/objects -type f -size 0`.
- Whether to enforce a maintenance policy (`maintenance.auto=false` plus a scheduled, locked run)
  through `ducktape-clone-config`. Not decided.
