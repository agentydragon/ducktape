# Gaffer GitHub access — 2026-12-05

[Current staging routes](../egress/README.md#staging-contributors) ·
[Open decisions](../plans/gaffer_private_push.md)

## App authorship trial

Disposable private repository, two PRs from `agent/` heads (one owner,
one `ducktape-automation[bot]`). Repository-scoped installation token,
`contents: write` and `metadata: read`. Active ruleset restricted ref
creation, updates and deletion outside `agent/`. Admin bypass only.
GitHub reported rules on `main`, none on `agent/human`.

| Request                                                    | Result                   |
| ---------------------------------------------------------- | ------------------------ |
| Edit title/body, close, reopen with `pull_requests: write` | HTTP 200 on **both** PRs |
| Edit with `pull_requests: read`                            | HTTP 403 on both         |
| Create `agent/probe` via refs API                          | HTTP 201                 |
| Create `outside-probe` via refs API                        | HTTP 422                 |

Branch rules did not enforce authorship. The [REST handler](../egress/internal/github_api/pull_requests.go)
checks it separately. The trial covered neither the proxy, a dedicated
App, Git pushes nor other PR operations. Both PRs closed and test repo deleted.

## Private repository workflow audit

Read-only review of `gaffer-private` at `46ee3aaac72e`. Rechecked workflow
paths against `71548afc8675` on 2026-12-25. No untrusted workflows run,
no disclosure observed. [Credential sources](../../tf/gitops/github-secrets-sync/main.tf).

- **Same-repo PRs.** `bazel-ci.yml` supplies BuildBuddy and repository-fetch
  credentials to a local composite action from the checkout. The workflow
  token's `contents: read` restriction does not limit those separate secrets.
  Protecting workflow files alone leaves branch-controlled build steps.
  `pre-commit.yml` runs repository configuration without explicit repository
  secrets. Include checkout credentials and caches in the review.
- **Publishing.** `nix-attic-push.yml` accepts pushes to `main` and manual
  dispatch. The selected checkout supplies local steps in a job that later
  uses the automation App key. `push-images.yml` checks
  `github.ref_name == 'main'` on its publish job. Shared PAT dispatch
  authority was unverified.
  [Fork secret restrictions](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/use-secrets)
  · [Dispatch refs](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_dispatch).

### December 5 observations only

- Private repo, Actions enabled, workflow-token default read. Recent
  same-repo PR runs existed. The operator accepts agent BuildBuddy access.
  That leaves the scope of raw CI credentials and effects to decide.
- `REPO_TOKEN` (`gaffer-repo-fetch-pat`, operator fine-grained PAT) read
  contents. Only Gaffer appeared among private repos. PR, issue, Actions
  and Actions-secret reads, an invalid-target ref creation and workflow
  dispatch returned 403. No resources changed. No token value was printed
  or stored. These probes establish neither exhaustive permissions nor
  current reach.
- The shared bot policy appeared on `claude-ai` and `haku-agent` bindings.
  Public Coder variants, Haku and Finance launch defaults also included it.
  Finance had operator-linked branch/PR creation. The archive token
  granted reads. The [scoped contributor grant](https://github.com/agentydragon/ducktape/pull/22537)
  and [two-repository extension](https://github.com/agentydragon/ducktape/pull/22717)
  came later.

## Ownership alternatives considered

The operator reported personal Pro after [Free refused enforcement](../../tf/gitops/github-branch-protection/README.md#github-plan-limits).
An admin bypass conflicts with the operator's requirement for normal merges.
An organization push allowlist could distinguish the operator from the bot
but would still leave PR metadata to protect. Free organizations did not
offer the private branch protections under consideration. December's
Team estimate for owner plus bot collaborator was $8/month before tax
and usage. Recheck availability and per-seat costs before reconsidering.

[Rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)
· [Push restrictions](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches#restrict-who-can-push-to-matching-branches)
· [Branch protection](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/managing-a-branch-protection-rule)
· [Team](https://docs.github.com/en/get-started/learning-about-github/githubs-plans#github-team)
· [Pricing](https://github.com/pricing)
· [Billable users](https://docs.github.com/en/billing/reference/github-license-users#organizations-on-github-team)
