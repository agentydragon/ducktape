# `tmp_pack_*` inflation in wyrm2's ducktape clone

Status: open (2026-12-19). Config deliberately unchanged: `maintenance.auto` is still git's
default. Policy for the clone lives in `devinfra/git/clone_config.sh`; linked worktrees share its
config.

## Symptom

- `~/code/ducktape/.git/objects/pack/tmp_pack_*`: complete, mode `0444`, ~286 MiB each. They show
  up as `garbage` in `git count-objects -v` (`size-garbage` is in KiB).
- 151 files / 40.5 GiB on 2026-12-18 (root partition 99% full). Deleted those older than 30 min;
  regrew to 44 files / ~12 GiB within hours, 45 by 2026-12-19 01:48 PST.
- Bursts 20–60 s apart during heavy agent activity: 2026-12-18 23:15–23:25, 23:48–23:49,
  23:57–00:07 PST.
- Each file is a different pack with ~801K objects (801,249 → 801,708 over time). The repo has
  785,178 reachable objects (`git rev-list --objects --all | wc -l`): each is about a whole-repo
  repack, not a fetch.

## Observed once (2026-12-19 01:47:49 PST)

A `/proc` watcher caught, in an agent worktree (`…/agents/2026_12_19/meter_layout/wt`):

```text
git maintenance run --auto --quiet --detach          parent: systemd --user
└─ git repack -d -l -q --cruft --cruft-expiration=2.weeks.ago --write-midx
   └─ git pack-objects --local --quiet --delta-base-offset --honor-pack-keep
        <clone>/.git/objects/pack/.tmp-<pid>-pack --keep-true-parents --non-empty
        --all --reflog --indexed-objects
```

Tetragon exits for those PIDs: `pack-objects` and `repack` `status=128`, `maintenance` `status=1`,
about 19 s after start. A new `tmp_pack_*` appeared at 01:48:11.

## Hypothesis (not proven)

Git runs `maintenance run --auto --detach` after `commit`/`fetch` in any worktree. All worktrees
share one object store, so any agent command can start a full-repo `pack-objects`. It finishes
writing the pack, hits a fatal error (128), and git leaves the temp file.

Unknown:

- The fatal error: detached maintenance discards stderr.
- Why a repack is due each time: no `gc.*`/`maintenance.*` config, ~2.7K loose objects, 16 packs.
- Why agentplane workspace repos (`/state/workspaces/*`) run the same chain and succeed.
- Whether a manual `git maintenance run`/`gc` fails the same way.

## Ruled out

- Failed fetches: fetches in the agent transcripts succeeded, and a small fetch does not write
  800K objects.
- Signal kills: Tetragon shows only `SIGPIPE`/`SIGTERM` on `git`, no `SIGKILL`.
- Disk full: the files kept appearing with 140 GB free.
- Concurrent repack race: weakened. `git maintenance run` should hold a lock (not verified).
- Most `status=128` `git` exits: ordinary errors such as `git show origin/devel:<missing path>`.

## How to investigate

- Live: poll `/proc/*/cmdline` every ~0.25 s for `git` with `maintenance|repack|pack-objects|
index-pack`; log the command line, `cwd` and parent chain. This is the only source of arguments.
- History: Tetragon exec/exit events in Loki (90-day retention).
  `kubectl -n loki port-forward svc/loki-read 31000:3100`, then query
  ``{namespace="tetragon",container="export-stdout",node_name="wyrm2"} |= "process_exit" |~ `"binary":"[^"]*/git"` ``.
  Events carry binary, parent, `cwd`, `status`, `signal`. `process.arguments` is stripped on
  purpose (`fieldFilters` in `cluster/cdk8s/tetragon.py`: command lines can hold tokens).
- Per file: header object count and the last 20 bytes (pack checksum) distinguish repacks.

## Cleanup and options (not applied)

- Safe cleanup: `find .git/objects/pack -name 'tmp_pack_*' -mmin +30 -delete`.
- Next probe: run the same `git repack -d -l --cruft --cruft-expiration=2.weeks.ago --write-midx`
  once by hand to read the error (writes ~286 MiB, may leave one more file).
- Options: set `maintenance.auto=false` through `ducktape-clone-config` and run maintenance from a
  locked scheduled timer, or disable it entirely. Not decided.
