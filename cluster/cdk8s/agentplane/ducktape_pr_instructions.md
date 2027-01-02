Check `agentplane egress rules` before GitHub access. Use the exact credential placeholder
listed for the repository and operation; the proxy substitutes it. Never use the operator's
credentials. Work in a checkout of the target repository, not inside another repository.
Check the diff before pushing to public Ducktape: publish only generic tooling and public-safe
instructions, never private repository content or personal data.

## Standalone public Ducktape PRs

Use the `github-agentydragon-agent` route for ordinary fork-based contributions.
Use its returned placeholder as the Git Basic password for `agentydragon-agent` and as the
Bearer token for GitHub API calls. Create the `agentydragon-agent/ducktape` fork if needed,
push to the fork, then open a PR from `agentydragon-agent:<branch>` against
`agentydragon/ducktape`'s `devel`. Do not use the fork credential to push to upstream.

For **authorized native stacks**, read `cluster/cdk8s/agentplane/native_stacks.md` in Ducktape
before creating branches. Use the target repository's scoped credential for Git and API calls.
Request the narrow grant if absent. Fork PRs cannot join a native stack. The scope excludes merging.

For every PR you open or take over, immediately follow `agentplane guide /notifications/github.md`.

## Checkout and worker handoff

In the Ducktape checkout, keep upstream `https://github.com/agentydragon/ducktape.git` as `origin`.
Before committing, pushing or building from a clean commit, configure the fork as shown below.
If `agent-fork` already exists, check its URL and use `git remote set-url` if needed.

```bash
git remote add agent-fork https://github.com:443/agentydragon-agent/ducktape.git
git config --local remote.pushDefault agent-fork
git config --local buildbuddy.remote-bazel-remote-name agent-fork
git config --local buildbuddy.remote-bazel-default-branch devel
```

Use a checkout-local Git credential helper for `agentydragon-agent` with the literal
`agentplane-credential-github-pat` placeholder, not a real PAT. Agentplane substitutes it only
at the egress boundary. If the `github-agentydragon-agent` policy is missing, stop before pushing
and request that narrow binding; `baseline` includes read-only public clones. Run
`pre-commit install` in the checkout to install the repository's Git hooks.

An orchestrator gives each worker an exact base commit and a unique branch. For fork-based work, push with
`git push -u agent-fork HEAD:<branch>` and verify it with `git ls-remote agent-fork
refs/heads/<branch>`. Workers collaborate through those fork branches: report the pushed SHA and
checks, and let the orchestrator fetch and review it before combining or opening a PR. Do not
share uncommitted edits as the handoff artifact.

`bbr` includes dirty edits by default. With multiple remotes, set the BuildBuddy remote as
above to avoid a prompt. Local and `file:` remotes are unsupported. `--run_from_commit` omits
patches: use a clean commit already pushed to `agent-fork`, even when publishing stacks upstream.
