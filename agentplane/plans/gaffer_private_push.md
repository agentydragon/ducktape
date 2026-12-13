# Agent pushes and PRs to `agentydragon/gaffer-private`

Goal: all operator agents can read private `agentydragon/gaffer-private`, `git push` branches in an
agent namespace, and open PRs from those branches. Direct writes to `main` and tags are restricted;
an agent may merge an approved PR if the selected merge policy permits it.

`gaffer-private` must remain private. The operator accepts granting access equally to all Sandboxes
holding the shared bot credential; per-Sandbox or per-session separation is not required. The
operator would like agents to edit and close only PRs opened by their shared bot identity.
The operator does not want to rely on a protection bypass to merge their own PRs.

## Current direction

Keep the repo personal and private. Pilot repository-specific Git over HTTPS and GitHub REST
handlers in the [central egress proxy](../egress/README.md), preserving the standard client
interfaces. The proxy already authenticates the workload, resolves its current
[policy bindings](../docs/egress_composition.md), and substitutes credentials. Add checks on Git refs
and PR operations there. GitHub rulesets can provide an independent layer of protection.

Use a dedicated GitHub App installation token for both Git and REST. GitHub authenticates pushes
as the App installation and attributes new PRs to the App's bot account. The App is shared across
the pilot Identities. Do not use the operator's PAT or an App user token acting as the operator:
a PR author check would then match PRs the operator opened personally.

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

## Pilot credential and policy

Install a dedicated App (working name `agentplane-gaffer`) on gaffer-private only, with
`contents: write`, `pull_requests: write`, and `metadata: read`. Omit workflows, Actions write, and
administration permissions. Keep it separate from `ducktape-automation`, which is a ruleset bypass
actor and Flux's Git auth. The proxy presents a short-lived installation token via Git Basic
(`x-access-token` as username) or REST Bearer authentication. Agents only get the credential
placeholder. The pilot write credential must be usable only through the typed handlers.

### Proposed configuration

Add two typed rules to `PolicySet`: `gitSmartHttp` for Git's smart HTTP protocol over HTTPS and
`githubApi` for the GitHub REST API. The Git rule covers smart service discovery,
`git-upload-pack` for clone and fetch, and `git-receive-pack` for push. It does not cover SSH,
`git://`, or dumb HTTP. A Git rule can be granted on its own for a non-GitHub host; a GitHub API rule can
be granted without Git access. Each rule specifies its upstream directly and references an
`EgressCredential`. Reuse `PolicyBinding` to grant sets to Identities. These examples show the policy schema; rollout requires the corresponding gates and credentials.

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata:
  name: gaffer-private-read
  namespace: agentplane-staging
spec:
  forProvider:
    rules:
      - type: gitSmartHttp
        credentialRef: gaffer-private-reader
        gitSmartHttp:
          repositoryUrl: https://github.com/agentydragon/gaffer-private.git
          fetch: true
      - type: githubApi
        credentialRef: gaffer-private-reader
        githubApi:
          repository: agentydragon/gaffer-private
          pullRequests:
            read: true
---
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata:
  name: gaffer-private-contribute
  namespace: agentplane-staging
spec:
  forProvider:
    rules:
      - type: gitSmartHttp
        credentialRef: gaffer-private-bot
        gitSmartHttp:
          repositoryUrl: https://github.com/agentydragon/gaffer-private.git
          fetch: true
          push:
            - refs: "refs/heads/agent/*"
              operations: [create, forcePush]
      - type: githubApi
        credentialRef: gaffer-private-bot
        githubApi:
          repository: agentydragon/gaffer-private
          pullRequests:
            read: true
            create:
              headRefs: ["refs/heads/agent/*"]
            edit:
              author: credentialPrincipal
            close:
              author: credentialPrincipal
          credentialPrincipalId: "123456"
---
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicyBinding
metadata:
  name: finance-agent-gaffer-private
  namespace: agentplane-staging
spec:
  forProvider:
    subject:
      identity:
        name: finance-agent
    policySets: [gaffer-private-contribute]
```

The pilot supports only the `pullRequests` section of `githubApi`. Future versions can add
separate sections for features such as issues or stacks, with explicit permissions for each.
Reject unsupported sections and operations in policy configuration. Omitted permissions do
not grant API access. The reader references a separate read-only credential. The
contributor set allows force pushes to matching agent branches and grants no branch deletion, tag
writes, or merges. Keep merge
authorization separate pending the [merge policy decision](#main-branch-merge-policy).

### Upstream URLs

`repositoryUrl` is the HTTPS clone URL. `apiBaseUrl` defaults to GitHub.com's REST API at
`https://api.github.com` and can be set to another HTTPS API root. The API rule's `repository` identifies the repo at that endpoint. There is no named upstream
registry. Clients send requests to the configured URLs and the proxy matches them against the
rules.

A URL in a rule does not expand where a credential can be sent. Register permitted destinations
with each credential independently of the rules that reference it. Reject mismatched destinations
and do not follow authenticated redirects outside the credential's scope. The pilot App credential
can explicitly allow both the Git and REST destinations for gaffer-private.

Tests can point either rule at a fixture over HTTPS using a fixture-only credential. A standalone
Git test needs no REST fixture. Use a disposable GitHub.com repo to verify actual App and ruleset
behavior.

### Git ref and PR checks

- **Git:** Match fully qualified destination refs using the destination pattern from
  [Git push refspecs](https://git-scm.com/docs/git-push): an exact ref or a single `*` that can span
  `/`. Thus `refs/heads/agent/*` matches both `agent/fix` and `agent/finance/fix`. Do not accept
  the full `[+]<src>:<dst>` grammar in policy. Parse every ref command in `git-receive-pack` and
  reject the whole push before forwarding if any command is disallowed. Old and new object IDs
  distinguish creates and deletes. `forcePush` allows any update to an existing matching branch.
  A `fastForward`-only rule requires checking ancestry or relying on a verified upstream rule
  that blocks non-fast-forward updates. The client's `+` isn't sent to the server.
- **PR creation:** Validate that the head belongs to the configured repo and matches `headRefs`
  using the same ref pattern syntax. The base can be any branch in that repo, including `main` or
  another agent branch for a stacked PR. There is no base allowlist in the pilot. Opening or
  retargeting a PR grants no push or merge permission.
- **PR edits and closures:** For `author: credentialPrincipal`, look up the PR and compare its
  numeric GitHub author ID with the GitHub account ID associated with the credential. For an
  installation token, that means the App's bot account ID. Use trusted GitHub or credential
  metadata for both IDs and deny if either cannot be established or they differ. This condition
  applies to any GitHub account type. All agents using the same App can edit or close PRs opened by
  that App; they cannot edit or close operator-authored PRs. Authorize the fields and state changes
  of each REST update so a permitted edit cannot carry an unauthorized close or reopen.
- **Other routes:** Deny unsupported operations with the pilot credential, including general
  contents and ref writes, GraphQL mutations, and merges. A narrow rule does not revoke another
  grant. Audit alternate REST, GraphQL, Git, credentials, and Actions routes for every bound
  Identity. Preserve the existing bot PAT's public-repo workflows without giving it an
  unrestricted write path to gaffer-private. The PR author check does not protect a human PR's
  commits if its source branch is itself writable by agents.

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

The test shows why the pilot must check PR authorship in the REST handler rather than forwarding
unrestricted `PATCH .../pulls/*` with an App token. It did not exercise the proposed App, the proxy,
Git pushes, or other PR operations.

## Git ref enforcement choice

The proxy checks refs, and GitHub can enforce additional protections independently. For a private
repo, the GitHub options include:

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

The estimate predates the typed policy rule. It excludes that rule and its integration with
PolicyService, the REST handler, and any local ancestry checking. Estimate those separately.

## Other access models

These are alternatives to the pilot. All preserve repo privacy.

- **Shared bot collaborator:** grant `agentydragon-agent` access and protect refs with rulesets.
  This reuses the existing credential and proxy policy; the operator accepts access for every
  Sandbox holding it. The bot can manage other people's PRs. Rules for `main` alone leave other
  branches and tags writable. A private collaborator's fine-grained PAT support needs verification.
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

## Pilot rollout

1. **Operator:** Create the dedicated App and install it on gaffer-private only. Store its private
   key using the GitOps Secret pattern for the existing GitHub App credentials. Mint repo-scoped
   installation tokens; expose the token to the proxy through an `EgressCredential`.
2. **Proxy and policy:** Add the typed rule and the Git and REST handlers. Verify the supported
   clients and refusal cases with a disposable repo before binding the production credential.
3. **Rulesets:** Configure independent branch and tag safeguards where they fit the merge policy.
   Verify the App can't bypass them, and test both shallow and nested agent branches; GitHub's
   ruleset patterns need not use Git's refspec semantics. Allow force pushes on pilot agent branches.
   Inventory Flux and other trusted writers
   before changing protection on `main`.
4. **Before binding:** Review workflow triggers, scripts, token permissions, and secret access.
   Agent pushes can trigger workflows that run agent-controlled code with credentials. Verify
   that privileged CI jobs cannot extend the granted write authority; rejecting workflow-file
   edits alone is insufficient.
5. **Cutover:** Bind the new policy to the intended Identities and retire
   `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET` as the replacement goes live. Verify that other
   routes don't grant broader writes. Include rollback steps and post-Flux checks for the new
   bindings and credential.

## Open decisions

- TODO: Consider whether the PR author selector should accept a GitHub username or another
  explicit principal instead of or in addition to `credentialPrincipal`. Preserve numeric account
  ID comparison at enforcement time.
- If a future grant needs fast-forward-only pushes, decide between upstream rulesets and proxy
  ancestry checks.
- Which `main` merge policy to use and which trusted automation needs write access.
- Which CI credentials and effects to allow when workflows run agent branch code.

## Pilot acceptance

From a bound Sandbox, verify end to end:

- Clone and fetch the private repo, create and rewrite both shallow and nested `agent/` branches,
  and open PRs to `main` and to another agent branch. GitHub attributes PRs to the App.
- Reject direct pushes outside `agent/`, tag writes, branch deletions, and changes
  touching `.github/workflows/`. A mixed allowed/disallowed push changes no refs.
- Edit and close App-authored PRs; reject the same operations on operator-authored PRs.
- Refuse merges, alternate REST/GraphQL writes, and writes to other repos with the pilot credential.
  Verify that effective Sandbox grants and Actions don't provide a broader route to this repo.
- Verify the operator's normal merge path without a protection bypass once the merge policy is
  selected.
