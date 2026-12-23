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

## Follow every PR you open

Immediately subscribe to each PR, including drafts and each PR in a stack. Use the base
repository and PR number:

```bash
agentplane notifications subscribe github pr OWNER/REPO#NUMBER --checks --feedback --conflicts --lifecycle
```

Save the subscription ID and confirm the watch is active. Report any gap. Then read the
PR on GitHub: conversation comments, inline comments, submitted reviews, checks and
mergeability. Unchanged older comments stay quiet, even with `--feedback`.
See `agentplane guide /notifications/github.md`.

When delegating, pass on the operator's feedback and these instructions. At handoff,
confirm who owns follow-up. A new owner must subscribe and read the PR too.

Follow up without waiting for a reminder: verify the current head, fix CI failures and conflicts,
address reviews and check the result after pushing. Report blockers. Once GitHub confirms merge
or closure, run `agentplane notifications cancel SUBSCRIPTION_ID`.

## Checkout and worker handoff

Ducktape Threads already use upstream `https://github.com/agentydragon/ducktape.git` as `origin`.
Standalone workers must reproduce the fork settings before committing, pushing or building
from a clean commit:

```bash
git remote add agent-fork https://github.com:443/agentydragon-agent/ducktape.git
git config --local remote.pushDefault agent-fork
git config --local buildbuddy.remote-bazel-remote-name agent-fork
git config --local buildbuddy.remote-bazel-default-branch devel
```

The setup may install a local credential helper containing the literal placeholder
`agentplane-credential-github-pat`; Agentplane substitutes it at the egress boundary. If the
`github-agentydragon-agent` policy is missing, stop before pushing and request that narrow binding;
`github-clone` is a read-only public clone route.

An orchestrator gives each worker an exact base commit and a unique branch. For fork-based work, push with
`git push -u agent-fork HEAD:<branch>` and verify it with `git ls-remote agent-fork
refs/heads/<branch>`. Workers collaborate through those fork branches: report the pushed SHA and
checks, and let the orchestrator fetch and review it before combining or opening a PR. Do not
share uncommitted edits as the handoff artifact.

`bbr` includes dirty edits by default. With multiple remotes, set the BuildBuddy remote as
above to avoid a prompt. Local and `file:` remotes are unsupported. `--run_from_commit` omits
patches: use a clean commit already pushed to `agent-fork`, even when publishing stacks upstream.
