# Native GitHub stacks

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
