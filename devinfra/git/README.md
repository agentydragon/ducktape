# Ducktape clone configuration

`ducktape-clone-config check [directory]` reports fetch-policy drift;
`ducktape-clone-config apply [directory]` applies the policy. Both default to
the current directory. The policy lives in `nix/packages/ducktape-clone-config.nix`.
Home Manager applies it on activation to the clone paths explicitly listed in
each host's configuration. Other independent clones can be configured manually;
linked worktrees share their clone's Git configuration.

The policy fetches `origin/devel` by default. To update another remote-tracking
branch on demand, use `git fetch origin '+refs/heads/BRANCH:refs/remotes/origin/BRANCH'`.
Existing remote-tracking refs outside the policy are left untouched, including
by `git fetch --prune`; cleanup is separate. The policy leaves tags and other
remotes alone. Git configuration includes can contribute additional fetch rules;
inspect them with `git config --show-origin --get-all remote.origin.fetch`.
