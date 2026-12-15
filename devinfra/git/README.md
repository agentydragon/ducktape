# Ducktape clone configuration

`ducktape-clone-config check [directory]` reports fetch-policy drift;
`ducktape-clone-config apply [directory]` applies the policy. Both default to
the current directory. The policy lives in `nix/packages/ducktape-clone-config.nix`.
The shared Home Manager profile applies it on activation to `~/code/ducktape`
by default; `ducktape.cloneConfig.paths` can override the paths or disable it
with `[]`. Activation uses `apply-if-present`, which reports and skips missing
paths. Manual `check` and `apply` fail for missing paths. Other independent
clones can be configured manually; linked worktrees share their clone's Git
configuration.

The policy fetches `origin/devel` by default. To update another remote-tracking
branch on demand, use `git fetch origin '+refs/heads/BRANCH:refs/remotes/origin/BRANCH'`.
Existing remote-tracking refs outside the policy are left untouched, including
by `git fetch --prune`; cleanup is separate. The policy leaves tags and other
remotes alone. Git configuration includes can contribute additional fetch rules;
inspect them with `git config --show-origin --get-all remote.origin.fetch`.
