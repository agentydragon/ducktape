# Agent pushes and PRs to `agentydragon/gaffer-private`

Goal: all operator agents can read private `agentydragon/gaffer-private`, `git push` branches in an
agent namespace, and open PRs from those branches. Direct writes to `main` and tags are restricted;
an agent may merge an approved PR if the selected merge policy permits it.

`gaffer-private` must remain private. The operator accepts granting access equally to all Sandboxes
holding the shared bot credential; per-Sandbox or per-session separation is not required. The
operator would like agents to edit and close only PRs opened by their shared bot identity.
The operator does not want to rely on a protection bypass to merge their own PRs.

## Current direction

The operator currently leans toward GitHub API and Git proxies that enforce the desired restrictions
while retaining the standard client interfaces. Keep the repo personal and private unless another
choice proves useful. GitHub protections may still add an independent boundary. This is a design
preference, not an implementation decision. Make the Git restriction somewhat configurable
eventually; the configuration surface and timing remain open.

## Today

- `github` Action group runs GitHub MCP as the operator's linked account
  (`cluster/cdk8s/agentplane/staging.py`). `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET`
  (`actions_staging_policies.py`) auto-approves `create_branch` + `create_pull_request` on
  gaffer-private, bound only to `finance-agent`. Content writes (`push_files`,
  `create_or_update_file`) are human-approved per call; commits go through the API, not git;
  PRs are authored by the operator.
- Egress `gaffer-private-archive` (`cluster/cdk8s/agentplane/gaffer_archive.py`) already mints a
  repo-scoped `contents: read` App token and presents it only on tarball GETs. Pattern to extend.
- `github-agentydragon-agent` egress PAT: unpathed write across the bot's repos. Adding that bot as
  a gaffer-private collaborator would grant repo access to every Sandbox holding the policy; the
  operator accepts that sharing. Inventory other policies to reach the goal for all agents.
- gaffer-private has no branch protection: GitHub Free refused rulesets on private repos
  (`tf/gitops/github-branch-protection/README.md`). The operator confirms their personal account is
  now on GitHub Pro.

### Credential and Action route inventory

Configuration inspected 2026-12-05; live `PolicyBinding` objects in `agentplane-staging` checked
the same day. These are configured grants, not a complete inventory of active Sandbox identities,
external credentials, or the actual PAT's GitHub scopes and repository access.

- **Shared bot PAT:** `github-agentydragon-agent` substitutes `github-pat` as Bearer or Git Basic
  auth for unpathed GitHub Git/API requests with GET, POST, PUT, PATCH, or DELETE
  (`cluster/cdk8s/agentplane/egress.py`). It can reach whatever the PAT and bot account permit.
- **Launch presets:** `public-coder`, its ducktape and SSD variants, `haku`, and `finance-agent`
  include the shared bot policy (`app_settings.py`, `staging_config.py`). Their existing ducktape
  fork/PR workflows must keep working. Presets describe launch defaults, not all live grants.
- **Standing identity bindings:** live `claude-ai` and `haku-agent` PolicyBindings include the
  shared bot policy (`actions_staging_policies.py`). Changes to that policy affect them too.
- **Operator-linked GitHub MCP:** `finance-agent` auto-approves `create_branch` and
  `create_pull_request` for gaffer-private (`actions_staging_policies.py`). Its branch schema
  requires a nonempty name but no `agent/` prefix; calls act as the linked operator and PRs are
  operator-authored. Other writes follow the human-approval path. This is a temporary bridge to
  replace with the bot's gated flow, not a behavior to preserve.
- **Private archive:** the optional `gaffer-private-archive` grant supplies a repo-scoped App token
  with `contents: read` to the tarball route (`gaffer_archive.py`, `egress_staging_credentials.py`).
  It does not provide Git or API writes.

The `github-agentydragon-agent` Secret also has approved readers in `haku-console` and `monitoring`
(`cluster/cdk8s/external_creds.py`); monitoring's GitHub exporter uses it
(`cluster/cdk8s/github_exporter/app.py`). Trace the remaining use before rotating the source token.
Before binding a new gate, enumerate actual effective Sandbox bindings, Actions, alternate
credentials and direct Secret access; verify the PAT's actual repository reach without exposing it.

### Private repository workflow audit

Read-only inspection of `gaffer-private` GitHub `main` at `46ee3aaac72e` on 2026-12-05; no
untrusted workflow was run and no Secret value was read. The repo is private and Actions are enabled.

- `bazel-ci.yml` runs on same-repo PRs, checks out PR code, and passes `BUILDBUDDY_API_KEY` and
  `REPO_TOKEN` to a local composite action from that checkout. A PR can change that action even if
  its credential cannot edit `.github/workflows/`; it could access those secrets before review.
  Agents already have BuildBuddy access, which the operator accepts. Recent same-repo PR workflow
  runs exist. The workflow sets `GITHUB_TOKEN` to `contents: read`; that limit does not constrain the
  separately supplied secrets.
- `REPO_TOKEN` is the `gaffer-repo-fetch-pat` fine-grained PAT for the operator's account
  (`tf/gitops/github-secrets-sync/main.tf`). A live token probe on 2026-12-05 could read
  gaffer-private contents; GitHub returned 403 for PR, issue, Actions and Actions-secret reads, a
  syntactically valid ref-create request with an impossible all-zero object ID, and a workflow
  dispatch request. Listing accessible repositories returned gaffer-private as the only private
  repository. No credential value was printed or stored; probes did not create or change resources.
  These checks do not enumerate every token permission or other ways to use a leaked token.
- `pre-commit.yml` also runs on PRs and executes repo-controlled pre-commit configuration. It does
  not explicitly supply repository secrets; repo workflow-token default is `read`, as observed via
  GitHub API. Check checkout-persisted credentials and caches when designing isolation.
- `nix-attic-push.yml` runs on pushes to `main` **and** `workflow_dispatch`, checks out the selected
  ref, runs a repo-local action, and later uses the `ducktape-automation` App private key and other
  credentials. If the agent can dispatch it on an agent branch, branch-controlled code could
  interfere with that privileged job. Dispatch ability of the shared PAT is unverified; the proposed
  App omits Actions write permission. `push-images.yml` also supports dispatch but its job checks
  `github.ref_name == 'main'`.

These are source-based access paths, not observed credential disclosure or broken workflows. The
operator already accepts some agent access to CI credentials; decide which credentials and effects
are acceptable, particularly the App private key, and test the selected boundary before granting
branch-write access. Preserve normal CI and publish flows. See the
[Agentplane TODO](../TODO.md) and GitHub's
[fork secret restrictions](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/use-secrets)
and [dispatch refs](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_dispatch).

## Candidate: dedicated App with four limits

A separate App remains an option, but per-Sandbox credential isolation is not a requirement.

1. **App permissions.** New GitHub App (working name `agentplane-gaffer`), installed on
   gaffer-private only: `contents: write`, `pull_requests: write`, `metadata: read`. No
   `workflows` (GitHub rejects pushes touching `.github/workflows/`), no `administration`.
   Separate from `ducktape-automation`, which is a ruleset bypass actor and Flux's Git auth.
2. **GitHub rulesets** (branch/tag limit; the proxy can't see refs inside `git-receive-pack`):
   - all branches except the agent namespace: restrict creation, update, deletion; bypass admin
     `RepositoryRole` + `ducktape-automation`. The experiment below used `refs/heads/agent/**/*`;
     verify both shallow and nested branch names before deployment.
   - `main`: choose a merge policy from the options below, and block force-push and deletion.
   - all tags: restrict creation, update, deletion; same bypass.
3. **Egress PolicySet** (repo/route limit), credential targets `_BEARER` + `_BASIC_PASSWORD`
   (git sends `x-access-token:<token>`; covered by
   `agentplane/egress/internal/presentation/presentation_test.go`):
   - `github.com` GET/POST `/agentydragon/gaffer-private{,.git}/{info/refs,git-upload-pack,git-receive-pack}`
   - `api.github.com` GET/POST `/repos/agentydragon/gaffer-private/pulls`, GET/PATCH `.../pulls/*`
   - nothing else: no `/merge`, contents API, refs API, other repos.
4. **Binding.** Bind the credential to the agents that need it. This is a possible mechanism, not
   a requirement to distinguish agents.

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

- One shared identity lets any holder rewrite another agent's branch under `agent/`. Per-session
  separation is not required.
- The proposed PR `PATCH` route allows edits and closures of other authors' PRs. An ownership-aware
  Action or service, with no alternate unrestricted PR-write credential, could enforce the
  operator's preference; see the finding above.
- App-token pushes can trigger workflows, and an agent can edit scripts they run. Those scripts may
  receive workflow credentials and secrets. Decide which access is acceptable and how to protect
  the rest; the workflows are private.

## Shared PR-ownership gate

If we enforce bot-authored-only PR edits and closures, we will probably need to build an
ownership-aware gate regardless of the Git push or repository ownership option. GitHub's branch
rules can restrict pushes and merges, including on a Team organization, but do not provide that PR
ownership restriction. A Git-only proxy does not enforce it on GitHub API calls.

The gate could be an API-aware proxy, preserving the standard GitHub API for agents, or gated
Actions/service operations. Check the PR's immutable GitHub author ID against the shared bot
identity before allowed updates; decide which other PR operations need the same boundary. This
remains a design direction, not a chosen implementation or commitment to enforce it now. If broad
PR management is acceptable, the gate is unnecessary.

The gate is effective only if agents cannot reach an unrestricted PR-write credential through
another API, GitHub Action, or other route. In particular, the existing shared bot egress policy
would need to be accounted for. Audit alternate REST and GraphQL operations and test both bot- and
human-authored PRs. The check does not stop edits to a human PR via its writable source branch.

## Git ref enforcement choice

This is separate from the PR-ownership gate. For a private repo, the options include:

- **Personal GitHub Pro:** branch/tag rulesets can restrict updates outside `agent/`. An admin
  bypass would permit operator merges under an update restriction, but fails the no-bypass
  constraint for the operator's own PRs. Requiring PRs and operator code-owner approval could allow
  the bot to merge after approval; the operator's own PRs still need a non-bypass path because the
  operator cannot approve them. Both preserve personal ownership.
- **GitHub Team organization:** private branch/tag rulesets are available, as is the classic
  branch-protection allowlist for who can push. The latter can allow the operator to push/merge
  normally while excluding the bot; verify merge UX and checks in the actual setup. Team costs per
  billable user; the shared bot collaborator counts.
- **Private repo on Free:** GitHub does not enforce these branch/tag protections. A trusted Git
  gateway could enforce ref restrictions itself, but must inspect the Git protocol and prevent
  alternative ref writes through the GitHub API or other credentials. A generic HTTP proxy that
  only matches `git-receive-pack` paths cannot distinguish refs.

See [ruleset availability](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)
and [branch push restrictions](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches#restrict-who-can-push-to-matching-branches).

### Git push gateway: rough size estimate

Estimate **600–1,200 added lines** for a narrow gateway integrated into the existing Agentplane
egress proxy, including tests and configuration; not measured implementation work:

| Work                                                       |   Lines |
| ---------------------------------------------------------- | ------: |
| Parse and validate push commands; reject unsupported forms | 150–300 |
| Proxy integration and repo/ref policy configuration        | 100–250 |
| Tests, including real Git pushes and refusal cases         | 350–650 |

Assumes one GitHub repo, HTTPS Git, shared identity, and allowing updates only under
`refs/heads/agent/`. It excludes the API/PR-ownership gate. The existing egress proxy supplies
authentication, credential substitution, and HTTP forwarding; inspect every ref command before
forwarding, then stream the packfile. Reject unsupported encodings and protocol forms. Test create,
update, delete, tags, malformed input, and a mixed allowed/disallowed push that changes no refs.

The estimate assumes alternate ref writes through GitHub APIs and other credentials can be closed
with existing policy mechanisms. A new policy primitive or separate service would raise it; verify
the integration before treating the estimate as a commitment.

## Other access models

These are alternatives or layers, not approved implementation decisions. All preserve repo privacy.

- **Shared bot collaborator:** grant `agentydragon-agent` access and protect refs with rulesets.
  This reuses the existing credential and proxy policy; the operator accepts access for every
  Sandbox holding it. The bot can manage other people's PRs. Rules for `main` alone leave other
  branches and tags writable. A private collaborator's fine-grained PAT support needs verification.
- **Dedicated App:** the candidate above scopes a separate token to this repo and its bindings.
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
In particular, the existing bot policy allows unpathed GitHub API writes; adding the bot as a
collaborator without changing that path would bypass a separate author-checking Action.

## Agent interface preference

Prefer standard Git and GitHub APIs for ordinary operations, so agents can use familiar clients.
An API-aware proxy could preserve the standard API while enforcing the shared PR-ownership gate;
alternatively, use gated Actions or service operations for writes needing that check. Agents could
clone and push over Git and read and create PRs using GitHub's API. This is an interface preference,
not a complete API allowlist.

GitHub rulesets can enforce Git ref restrictions independently. A PR ownership check only works if
no other credential or route lets that Sandbox perform the same update directly. The
current shared bot policy has unpathed API access, and egress grants compose: a narrow allow rule
does not override a wider one. Any change to the shared policy must preserve the bot's existing
workflows in other repos and account for alternate REST, GraphQL, Git and Action paths. Test the
actual clients and both allowed and refused requests before claiming the gate works.

## Repository ownership option

An organization could own the private repo instead of the personal account. Organization ownership
is an option alongside the access models above, not a decision to transfer the repo. GitHub Free for
organizations allows private repos and collaborator roles; GitHub Team adds private branch
protection, required reviews, and code owners. As of 2026-12-05, Team is listed at $4 per user per
month: the owner and shared bot as a private-repo collaborator would be about $8/month before tax
and other usage. The organization's billing is separate from the personal plan. See
[GitHub pricing](https://github.com/pricing) and [billable users](https://docs.github.com/en/billing/reference/github-license-users#organizations-on-github-team).

On a private repo in a Free organization, GitHub does not enforce branch protection or rulesets:
granting the bot Write access also lets it write `main` unless another control, such as a proxy,
blocks it. The specific **Restrict who can push to matching branches** control is available for
private organization repos on Team or Enterprise. Required reviewers and code-owner enforcement on
private repos also need Team. See [plan features](https://docs.github.com/en/get-started/learning-about-github/githubs-plans#github-team)
and [ruleset availability](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets).

Organization roles grant repo-level access, and a protected-branch rule can further restrict which
people, teams, or Apps can push to `main`; other writers can still work on unprotected branches.
For a private organization repo, GitHub documents this branch restriction for Team or Enterprise.
Restricting who may push also affects who may merge PRs to that branch. See
[GitHub branch protection](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/managing-a-branch-protection-rule).
This is separate from a PR approval requirement, which can allow a writer to merge after review.
The standard Write role still permits managing other people's PRs, so moving the repo alone does not
enforce bot-authored-only PR updates.

On a personal repo with Pro, a ruleset restricting `main` updates with an admin bypass can block the
bot, but each operator merge relies on that bypass, contrary to the constraint for their own PRs.
With an organization branch allowlist, the operator can be an allowed pusher while the bot is not;
verify normal merge UX and required-check enforcement with the actual configuration.

Before considering a transfer, inventory repo URLs, GitHub App installations, credentials, Flux,
Terraform, Actions, webhooks, and other integrations; verify privacy, access, and protection at
the destination. See [GitHub's transfer documentation](https://docs.github.com/en/repositories/creating-and-managing-repositories/transferring-a-repository).

## Main branch merge policy

The operator accepts either of these for agent PRs, provided their own PRs can merge without
bypassing protection; the choice is open:

- **Operator-controlled merge:** only the operator or trusted automation can merge. A `main` update
  restriction with an admin bypass alone does not meet the constraint for the operator's own PRs;
  explore an organization push allowlist or another non-bypass route. Inventory automation access.
- **Operator-approved merge:** require a PR and an approval; allow an agent or GitHub auto-merge to
  merge after the operator approves and the remaining checks pass. Configure stale-approval
  dismissal and verify the permitted reviewer identities and other credentials cannot satisfy the
  approval without the operator. The operator accepts adding `CODEOWNERS` to name their GitHub
  account and requiring a code-owner review. Check the existing file and matching coverage first.
  Test direct pushes and merge behavior against the actual ruleset.

The shared bot cannot approve a PR it authored, but can potentially approve a PR authored as the
operator through the existing GitHub Action path. Test that a bot approval cannot replace the
required operator code-owner review. The operator cannot approve their own PR, so that case needs a
non-bypass route. Another eligible code owner could approve if configured, but that may also let them
approve agent PRs; no policy is selected yet.

Requiring a PR with zero approvals, allowing the agent to merge without operator involvement, is
not one of these accepted options. If bypasses and required CI checks are combined, split rulesets
as needed so a bypass of the update restriction does not accidentally bypass unrelated checks.

## Steps for the dedicated-App candidate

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
4. Retire `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET` when the replacement bot flow covers branch
   and PR creation; until then it retains its operator identity and unrestricted branch-name effect.
5. **Before binding:** assess gaffer-private branch/PR workflow triggers, scripts, token permissions,
   and secret access; decide and verify which credentials and write authority agents may exercise.
   Rejecting workflow-file edits alone is insufficient.

## Open decisions

- Branch prefix: `agent/` proposed.
- Whether to use the existing shared bot or a separate App, given all agents may have access.
- When to enforce bot-authored-only PR updates, and whether to use an API-aware proxy or gated
  Actions/service operations.
- Whether the private repo should remain personally owned or move to an organization.
- Which accepted `main` merge policy to use and which automation requires bypass.

## Acceptance for the dedicated-App candidate

From a bound Sandbox, observed end to end:

- clone, push `agent/<x>`, open PR via API: succeed; PR author is the App bot.
- Direct push to `main`, push to a non-`agent/` branch, push a tag, change `.github/workflows/`:
  rejected by GitHub. Verify the selected merge policy with an agent and the operator.
- For the candidate's no-merge route, `PUT .../pulls/<n>/merge` is refused by egress. If agents may
  merge after approval, explicitly design and test the alternate merge route or GitHub auto-merge.
- A push using the candidate credential to another repo is refused. Also test the complete Sandbox's
  effective credentials and Actions: the existing shared bot policy may independently allow it.
- All intended agents can read the private repo and create PRs using the chosen path.
