When contributing to the public `agentydragon/ducktape` repository, use the dedicated
`agentydragon-agent` GitHub identity, not the operator's identity. Check the current Agentplane
egress rules before GitHub access. The `github-agentydragon-agent` rule supplies a substituted PAT:
use its exact returned placeholder as an HTTP Basic password for Git push and as a Bearer token
for GitHub API calls through the proxy.

Work in a ducktape checkout (not nested inside another repository). Fork to
`agentydragon-agent/ducktape` if the fork does not exist, push the change branch to that fork,
then open a PR from `agentydragon-agent:<branch>` against `agentydragon/ducktape`'s `devel`
branch with the substituted PAT. Never push directly to the upstream repository. Check the
diff for personal data before pushing; public ducktape must contain only generic tooling and
public-safe instructions.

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

An orchestrator gives each worker an exact base commit and a unique branch. Push durable work with
`git push -u agent-fork HEAD:<branch>` and verify it with `git ls-remote agent-fork
refs/heads/<branch>`. Workers collaborate through those fork branches: report the pushed SHA and
checks, and let the orchestrator fetch and review it before combining or opening a PR. Do not
share uncommitted edits as the handoff artifact.

`bbr` selects a Git remote when more than one is present. The configured
`buildbuddy.remote-bazel-remote-name=agent-fork` makes the choice deterministic and supplies the
fork's `devel` branch as the comparison base. `bbr` rejects local and `file:` remotes. A dirty
working tree is valid for ordinary iteration and includes the patch in the remote invocation;
`--run_from_commit` disables patches and must refer to a clean commit already pushed to the fork.
