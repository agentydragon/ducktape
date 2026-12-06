# Agent pushes and PRs to `agentydragon/gaffer-private`

Goal: selected Sandboxes `git push` branches to private `agentydragon/gaffer-private` and open PRs,
limited to an agent branch namespace, never `main`, tags or other repos.

`gaffer-private` must remain private. The operator would like agents to edit and close only PRs
opened by their shared bot identity; distinguishing sessions using that identity is not required.

## Today

- `github` Action group runs GitHub MCP as the operator's linked account
  (`cluster/cdk8s/agentplane/staging.py`). `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET`
  (`actions_staging_policies.py`) auto-approves `create_branch` + `create_pull_request` on
  gaffer-private, bound only to `finance-agent`. Content writes (`push_files`,
  `create_or_update_file`) are human-approved per call; commits go through the API, not git;
  PRs are authored by the operator.
- Egress `gaffer-private-archive` (`cluster/cdk8s/agentplane/gaffer_archive.py`) already mints a
  repo-scoped `contents: read` App token and presents it only on tarball GETs. Pattern to extend.
- `github-agentydragon-agent` egress PAT: unpathed write across the bot's repos. Not used here:
  making the bot a gaffer-private collaborator would hand gaffer-private write to every Sandbox
  holding that policy.
- gaffer-private has no branch protection: GitHub Free refused rulesets on private repos
  (`tf/gitops/github-branch-protection/README.md`). Operator is now on a paid plan.

## Candidate: dedicated App with four limits

1. **App permissions.** New GitHub App (working name `agentplane-gaffer`), installed on
   gaffer-private only: `contents: write`, `pull_requests: write`, `metadata: read`. No
   `workflows` (GitHub rejects pushes touching `.github/workflows/`), no `administration`.
   Separate from `ducktape-automation`, which is a ruleset bypass actor and Flux's Git auth.
2. **GitHub rulesets** (branch/tag limit; the proxy can't see refs inside `git-receive-pack`):
   - all branches except the agent namespace: restrict creation, update, deletion; bypass admin
     `RepositoryRole` + `ducktape-automation`. The experiment below used `refs/heads/agent/**/*`;
     verify both shallow and nested branch names before deployment.
   - `main`: require PR (0 reviews), block force-push and deletion.
   - all tags: restrict creation, update, deletion; same bypass.
3. **Egress PolicySet** (repo/route limit), credential targets `_BEARER` + `_BASIC_PASSWORD`
   (git sends `x-access-token:<token>`; covered by
   `agentplane/egress/internal/presentation/presentation_test.go`):
   - `github.com` GET/POST `/agentydragon/gaffer-private{,.git}/{info/refs,git-upload-pack,git-receive-pack}`
   - `api.github.com` GET/POST `/repos/agentydragon/gaffer-private/pulls`, GET/PATCH `.../pulls/*`
   - nothing else: no `/merge`, contents API, refs API, other repos.
4. **Binding.** Only named presets; not `claude-ai` by default.

## Finding: App PR write permission is not limited to the App's PRs

On 2026-12-05, we tested a disposable private repo using a repo-scoped installation token for
`ducktape-automation` with `contents: write`, `pull_requests: write`, and `metadata: read`. An active
branch ruleset restricted creation, updates, and deletion outside `agent/`, with an admin bypass but
no App bypass. Both test PRs used `agent/` branches; one was opened by the App and one by the human
owner.

- The App edited the title and body, closed, and reopened **both** PRs (HTTP 200 for every update).
- A token narrowed to `pull_requests: read` and `contents: write` could edit neither PR (HTTP 403).
- The App created `agent/probe` (HTTP 201); creating `outside-probe` failed (HTTP 422). This used
  the Git refs API, not a Git push. GitHub reported the branch rules on `main` and none on
  `agent/human`.
- The App-created PR's author was `ducktape-automation[bot]`. Both PRs were closed and the
  disposable repo was deleted after the test.

The proposed unrestricted `PATCH .../pulls/*` route therefore allows changes to human-authored PRs.
To limit PR metadata updates to PRs opened by the shared App, an ownership-aware Action or service
could fetch the PR and check its GitHub author against the App bot's account ID before updating it;
the Sandbox must not have another route to unrestricted PR writes. This check would not protect the
contents of a human PR whose source branch the App can push to. The test did not exercise other PR
operations, the proposed new App, or the egress proxy.

Residuals to resolve or accept:

- One App identity for all agents: any holder can rewrite another agent's branch under `agent/`.
  Per-preset Apps with separately enforced branch namespaces could separate them.
- The proposed PR `PATCH` route allows edits and closures of other authors' PRs. An ownership-aware
  Action or service, with no alternate unrestricted PR-write credential, could enforce the
  operator's preference; see the finding above.
- App-token pushes can trigger workflows, and an agent can edit scripts they run. Those scripts may
  receive workflow credentials and secrets. Audit gaffer-private workflows and move sensitive
  secrets to Environments restricted to `main` before binding; the workflows are private.

## Other access models

These are alternatives or layers, not approved implementation decisions. All preserve repo privacy.

- **Shared bot collaborator:** grant `agentydragon-agent` access and protect refs with rulesets.
  This reuses the existing credential and proxy policy, but grants access to every Sandbox holding
  that policy, and the bot can manage other people's PRs. Rules for `main` alone leave other
  branches and tags writable. A private collaborator's fine-grained PAT support needs verification.
- **Dedicated App:** the candidate above scopes a separate token to this repo and selected Sandboxes.
  GitHub protects branches and tags; the direct PR `PATCH` route is still broad unless replaced
  with an ownership-aware operation.
- **Brokered writes:** keep the write credential in a trusted service and expose specific operations
  such as opening a PR or updating an App-authored PR. This can enforce author checks and narrower
  permissions, but adds a service or Action boundary. Decide separately how native Git pushes reach
  GitHub and retain GitHub rulesets as a separate ref boundary.
- **Private staging then promotion:** agents write to a private staging repo or existing Forgejo and
  a more trusted actor publishes to GitHub. This separates agent writes from the target repo, at the
  cost of a promotion path and synchronization. A private GitHub fork is one variant, but verify
  its permissions and credential scope; a fork alone does not guarantee author-only PR management.
- **Human-approved writes:** keep the existing GitHub Action path and require approval for content
  writes, or have the operator publish a prepared change. This minimizes unattended authority but
  costs an approval or operator action.

For every model, inventory all credentials and Action policies bound to the same Sandbox: a wider
credential can bypass a narrower path. Branch protection does not constrain PR metadata, and neither
one prevents a workflow from exercising its own credentials when it runs agent-controlled code.

## Steps

Independent PRs; 1 and 2 don't wait on each other.

1. **Operator:** create App (perms above), install on gaffer-private only. Commit private key as
   `secrets/agentplane-gaffer.<date>.private-key.sops.pem` + README beside
   `secrets/ducktape_automation.README.md`; get it into a cluster Secret ESO's
   `GithubAccessToken` generator can read (as `flux-system/ducktape-automation-github-app`).
2. **Rulesets PR** in `tf/gitops/github-branch-protection`: gaffer-private provider/resources;
   confirm `github-secrets-sync-pat` has Administration R/W on gaffer-private (README says ducktape
   only); drop the Free-plan caveat from `main.tf`/README. Before merging, list direct pushers to
   gaffer-private `main` (Flux image automation, workflows) and confirm each is a bypass actor.
3. **Egress PR** (after 1): generator + `ExternalSecret` beside `gaffer_archive.py`
   (`repositories=["gaffer-private"]`, write permissions), `EgressCredential` + PolicySet per
   §Design 3, binding to chosen presets. Staging-risk PR: state rollback (revert; check the
   PolicySet and Secret are gone after Flux applies).
4. **Optional:** retire `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET` once git push works, or keep it
   for the Action path.

## Open decisions

- Branch prefix: `agent/` proposed.
- Presets bound: `finance-agent` proposed (already holds the gaffer Action set).
- One App for all presets vs per-preset Apps (see residuals).
- Whether to enforce App-authored-only PR updates now, and through which Action or service.

## Acceptance

From a bound Sandbox, observed end to end:

- clone, push `agent/<x>`, open PR via API: succeed; PR author is the App bot.
- push to `main`, push a non-`agent/` branch, push a tag, change `.github/workflows/`: rejected by GitHub.
- `PUT .../pulls/<n>/merge`, push to any other repo: refused by egress.
- Sandbox without the binding: clone of gaffer-private fails.
