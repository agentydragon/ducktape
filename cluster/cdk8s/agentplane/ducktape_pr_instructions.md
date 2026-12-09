Check `agentplane egress rules` before GitHub access. Use the exact credential placeholder
listed for the repository and operation; the proxy substitutes it. Never use the operator's
credentials. Work in a checkout of the target repository, not inside another repository.
Check the diff before pushing to public Ducktape: publish only generic tooling and public-safe
instructions, never private repository content or personal data.

## Native GitHub stacks

For authorized native stack work, prefer the scoped Agentplane Git and GitHub API routes
when the live rules list them. They use the `ducktape-automation[bot]` GitHub App:

| Repository                    | Scoped credential placeholder                      |
| ----------------------------- | -------------------------------------------------- |
| `agentydragon/ducktape`       | `agentplane-credential-ducktape-scoped-contribute` |
| `agentydragon/gaffer-private` | `agentplane-credential-gaffer-private-contribute`  |

Use the repository's scoped credential for both Git and API calls. Git smart HTTP uses the
placeholder as the Basic password with username `x-access-token`. For example, after checking
the live Ducktape grant, use a URL-specific header so even a public fetch authenticates with
the scoped route and the credential isn't applied to the fork:

```bash
repo_url=https://github.com/agentydragon/ducktape.git
placeholder=agentplane-credential-ducktape-scoped-contribute
branch=agent/example-stack-layer
auth=$(printf 'x-access-token:%s' "$placeholder" | base64 | tr -d '\n')
git -c "http.$repo_url.extraHeader=Authorization: Basic $auth" \
  push "$repo_url" "HEAD:refs/heads/$branch"
```

Choose a unique branch name. Use the same URL-specific option for clone,
fetch, and `ls-remote`. Use explicit `refs/heads/agent/...` destinations for scoped pushes.
Do not push to trunk, other protected branches, or tags; only change branches you own or
are authorized to update.

GitHub API requests use `Authorization: Bearer` with the same placeholder. Push the stack
branches to the target repository and create the PRs there with the scoped credential.
Base the first PR on the repository's trunk (`devel` for Ducktape); each PR above it targets
the previous head. Follow the [GitHub Stacks skill](../../../devinfra/skills/github_stacks/SKILL.md)
for registering the PRs
bottom to top with `POST /repos/OWNER/REPO/stacks` and verifying membership.
All members must use `agent/*` heads in the same repository and be authored by the scoped app;
disable auto-merge on stack members only when authorized. Existing fork PRs cannot join the
native stack. The scoped route does not authorize merging.

If the scoped grant is absent, request the narrow grant when a native stack is needed.
A fork PR can be reviewed independently, but it is not a native stack member.

## Standalone public Ducktape PRs

Use the `github-agentydragon-agent` route for ordinary fork-based contributions.
Use its returned placeholder as the Git Basic password for `agentydragon-agent` and as the
Bearer token for GitHub API calls. Create the `agentydragon-agent/ducktape` fork if needed,
push to the fork, then open a PR from `agentydragon-agent:<branch>` against
`agentydragon/ducktape`'s `devel`. Do not use the fork credential to push to upstream.

## Worker checkout and collaboration contract

The normal ducktape Thread setup clones `https://github.com/agentydragon/ducktape.git` as
`origin`, then configures the dedicated bot fork as `agent-fork`:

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

`bbr` selects a Git remote when more than one is present. The configured
`buildbuddy.remote-bazel-remote-name=agent-fork` makes the choice deterministic and supplies the
fork's `devel` branch as the comparison base. `bbr` rejects local and `file:` remotes. A dirty
working tree is valid for ordinary iteration and includes the patch in the remote invocation.
`--run_from_commit` disables patches and must refer to a clean commit already pushed to the
configured BuildBuddy remote. Publishing a native stack branch upstream does not change
the Thread's default remote for fork collaboration or BuildBuddy.
