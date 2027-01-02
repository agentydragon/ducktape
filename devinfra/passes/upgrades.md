# `upgrades` pass

Runs once a week. Keeps the model rosters at the newest version of each model class with the
[`update_models` skill](../skills/update_models/SKILL.md). With the
[`update_deps` skill](../skills/update_deps/SKILL.md), upgrades the software we build with and run, and removes patches and
Nix recipes we no longer need. Follow the [shared rules](README.md) too.

- **PR tag:** `#upgrades`, applied as the `update_deps` skill describes.
- **Range:** everything we pin, compared with what is released now. Use `last_run` only to find what is new since then.
- **Order between PRs:** stack the ones that must merge in order. Leave the others independent.
- **Overlap:** the daily `current_state` pass also removes old workarounds. Check its open PRs (label `current-state`)
  before removing one.
- **Extra state:** holds, meaning upgrades deliberately not taken, each with its reason and what would end it; and the
  features already pointed out, so they aren't repeated.
- **Extra access:** read `agentydragon/gaffer-private` for caller checks.

## Order of work

1. **Existing `upgrades` PRs.** Rebase, fix CI, and replace a version that is now outdated. If one was closed without
   merging, read why and record a hold.
2. **Model rosters.** Check every account, even if nothing seems new.
3. **Security fixes and expiring versions** that affect us, each in its own PR if it can't wait for the batch.
4. **Routine batch.** All patch and minor upgrades that need no change on our side, in as few PRs as CI allows.
5. **Patches and Nix recipes.** Check every one we maintain, each week. If one is still needed, a comment beside it should
   name the upstream issue or version to look at, so that the next check is quick.
6. **Larger upgrades,** one PR each. Start with those that fix a problem we have, or that block others. Split the rest
   over several weeks instead of opening them all at once.

## Report

Group the PRs into ready to merge, and drafts with the one thing each needs from the user. Add the features worth a
look, models added and removed, patches and recipes removed, and new holds. Give the number of upgrades still waiting, not a list of them.
