# Agent writes to `agentydragon/gaffer-private`

Keep the repository private and personally owned. Extend scoped reads,
`agent/*` pushes and PR creation to all intended operator agents.
The operator accepts shared bot authority across Environments. Keep PR edits
and closures limited to the bot's own PRs. Preserve normal operator merges
without bypassing protection.

[Staging grants](../egress/README.md#staging-contributors) ·
[App trial and workflow audit](../debug/2026_12_05_gaffer_access.md)

## Before extending access

1. **Review current grants first.** [Preset defaults](../../cluster/cdk8s/agentplane/staging_config.py)
   include the two-repo contributor policy on Public Coder. Check effective
   Identity and Environment bindings, Actions, direct Secret access, Git, REST,
   GraphQL and ordinary HTTP substitutions. Decide whether each additional
   caller should also receive Ducktape access. Preserve public fork/PR flows.
2. **Resolve branch deletion.** The original pilot required denial.
   [Current rules](../../cluster/cdk8s/agentplane/egress_staging_credentials.py)
   permit deletion under `agent/*`. Set the intended scope per repo before
   expanding it. Check human PRs whose source branch is writable by agents.
3. **Decide CI authority.** Use the [workflow audit](../debug/2026_12_05_gaffer_access.md#private-repository-workflow-audit)
   to review current PR and dispatch paths. Determine which credentials,
   caches and effects are acceptable to branch-controlled jobs, especially
   the automation App key. Preserve CI and publishing. Test isolation
   without exposing live secrets.
4. **Review other credentials.** Check actual reach of the shared bot PAT,
   [approved consumers](../../cluster/cdk8s/external_creds/app.py) and
   [exporter](../../cluster/cdk8s/github_exporter/app.py). Keep the token
   out of broader Gaffer write paths. Review the
   [Finance exception](../../cluster/cdk8s/agentplane/actions_staging_policies.py)
   separately. Its linked operator can create a branch outside the agent
   namespace and opens PRs under a different author.

## Main branch merge policy

Select one option. Inventory Flux and other trusted writers. Preserve CI
checks independently of any automation exceptions. A PR with zero
approvals and autonomous agent merge is outside the accepted choices.

- **Operator-controlled.** Limit merges to the operator or trusted
  automation. Demonstrate a normal merge of an operator-authored PR
  without an admin bypass.
- **Operator-approved.** Permit agent or automatic merge after operator
  approval and required checks. Check `CODEOWNERS` coverage and require
  fresh approval after changes. Prove a bot or alternate credential
  cannot substitute for the operator. Resolve operator-authored PRs
  separately. A second eligible owner could also approve agent PRs.

Verify independent branch and tag protection on GitHub, including nested
agent refs. Keep the contributor App out of bypass lists. If fast-forward-only
updates become necessary, choose verified upstream enforcement or
an ancestry check. A client's `+` is absent from the wire.

## Separate contributor credentials

1. Install a dedicated GitHub App on Gaffer only. Request `contents: write`,
   `pull_requests: write` and `metadata: read`. Omit workflow, Actions write
   and administration grants. Keep the key separate from
   [Flux automation](../../secrets/ducktape_automation.README.md).
2. Update the [token generator](../../cluster/cdk8s/agentplane/gaffer_archive.py),
   credential targets, rule principal and [client instructions](../../cluster/cdk8s/agentplane/native_stacks.md)
   together. Keep the read-only archive route independent. Expose only
   placeholders to agents. Use typed routes exclusively for writes.
   Verify destination restrictions independently of each new rule.
   Reject credential use on mismatched hosts and redirects outside scope.
3. Inventory open PRs and stacks authored by the old App. Decide who
   finishes them before switching the bot ID. If author configuration
   accepts usernames later, still compare trusted numeric GitHub IDs.
4. Test with fixture-only HTTPS credentials and a disposable private repo
   before binding the replacement. Record rollback for tokens, principals
   and bindings. After Flux reconciliation verify the actual grants.
   Retire `GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET` when Finance can
   use the replacement without losing required access.

## Acceptance

From a bound Environment after reconciliation, verify the following.

- Clone, fetch, create and rewrite both `agent/fix` and `agent/finance/fix`.
  Exercise the deletion decision. Deny tags, other branches and workflow
  file changes. A mixed denied push must change no refs.
- Open App-authored PRs against `main` and another agent branch. Edit
  and close only App-authored PRs. Test denied reopen, author lookup
  failure and [stack membership checks](../egress/README.md#github-native-stacks).
- Deny merges on the scoped route, general API writes, cross-repository
  credential use and broader alternate paths. Verify permitted
  [draft operations](../egress/README.md#github-cli-draft-operations).
  Exercise the selected merge policy for agent and operator PRs.

## If personal ownership cannot meet the constraints

Compare a broker for writes, private staging with promotion, or human
approval per write. A shared bot collaborator alone gives no author
restriction. Verify fine-grained PAT and private fork permissions before
relying on either. An [organization transfer](https://docs.github.com/en/repositories/creating-and-managing-repositories/transferring-a-repository)
requires a separate decision and review of privacy, integrations, URLs,
Apps, credentials, Actions, webhooks, Terraform and Flux.
[Prior options](../debug/2026_12_05_gaffer_access.md#ownership-alternatives-considered).
