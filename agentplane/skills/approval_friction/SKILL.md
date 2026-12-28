---
name: approval_friction
description: >-
  Mine Agentplane Action logs for requests that waited on the operator's manual approval, cluster
  them by recurring shape, and propose the narrowest change that would stop each cluster from
  needing a click: a new or widened PolicySet, a requestable time-limited grant, a new
  auto-approval policy kind, a read-only credential route, or a narrower wrapper Action. Use for
  "what am I approving all the time", "reduce approval prompts", "approval fatigue".
---

# Approval friction audit

Goal: fewer operator clicks, with no authority beyond what the operator already approves. Output:
a ranked proposal menu. Read-only until the operator picks items.

## Read first

Read these docs rather than relying on summaries; the constraints in them decide which proposals are valid.

- [Action policies](../../action_service/docs/action_policies.md): model, evaluate-once semantics, Identity-only
  callers, and § Rejected (no DSL, no deny form).
- [Action Service SPEC § Action policies](../../action_service/SPEC.md#action-policies): current
  policy kinds and matching rules. Code: `action_service/internal/admission/policies/`.
- [Action Service README](../../action_service/README.md): § Execution profiles (selector matching,
  roll order for new rule fields), § Action catalog (Action groups and executors).
- [Policy sets ADR](../../docs/adr_policy_sets.md): live semantics, who may write sets.
- [Agent guide: Kubernetes and temporary grants](../../action_service/docs/agents/kubernetes.md):
  how agents request an expiring binding.
- [Egress credentials](../../egress/docs/agents/credentials.md) and the
  [egress README](../../egress/README.md): credential routes, including the
  `agentplane-postgres-read` reader.
- [Sandbox Actions](../../action_service/sandbox/README.md) and
  [session delegation](../../action_service/session_delegation/README.md): existing wrapper-Action
  mechanisms.
- [Agent RBAC](../../../cluster/docs/agent_rbac.md) § Kubernetes accounts: how `kubectl` access works.
  The proxy impersonates an account named by a `k8s-account-<name>` use set, so binding another
  account's use set (optionally with `expiresAt`) adds that account's roles.
  Declarations: `cluster/cdk8s/agentplane/kubernetes_accounts.py`.
- Staging declarations: `cluster/cdk8s/agentplane/{actions_staging_policies,staging_config,egress,egress_staging_credentials}.py`,
  `cluster/cdk8s/agent_access_profiles.py`, builders in `cluster/cdk8s/providers/agentplane/policy_set.py`.

## 1. Access

You may run on the operator's workstation or inside an Agentplane Environment. Probe which access you
have, then use the first route that works:

- **Direct `kubectl`** (e.g. the operator's machine): the service databases are on the CNPG cluster
  `postgres` in `agentplane-staging`. Query a replica pod
  (`-l cnpg.io/cluster=postgres,cnpg.io/instanceRole=replica`) with
  `kubectl exec … -c postgres -- psql -d <db> -X`, read-only. Policy records are also visible as
  `kubectl get {policysets,policybindings,identities,egresscredentials,kubernetesrolesets,serviceaccountgrants}.agentplane.m.allegedly.works -n agentplane-staging`.
  Those objects are only the Crossplane declarations; runtime grants live in the `policy` database.
- **Inside Agentplane**: the `agentplane-postgres-read` route from the egress credentials doc. If you
  don't hold it, ask the operator for a short binding (kubernetes.md).

Databases: `actions`, `egress`, `policy`, `sandbox_service` (History). The reader route sees only
[reader_tables.py](../../../cluster/cdk8s/agentplane/reader_tables.py); keep to those tables on the
direct route too. Never write. The data crosses Identities. Report shapes and counts, quote
arguments only to justify a rule, and never copy secrets or message bodies.

## 2. Extract

Schema: `action_service/migrations/`. Enumerate the real `action_decision` `provider`/`verdict`/`reason_code`
and `action_request.state` values before filtering.

Human-path set: requests decided by an operator (`operator_subject IS NOT NULL`), plus requests
pending or cancelled with no decision. Default window: 30 days; state it. Also collect:

- auto-approved counts per (group, action), to show where policy already works;
- egress denials (`egress_decision`), joined to the grant request or workaround that followed;
- the current sets and bindings (`policy.policy_object`, cross-checked against the staging declarations);
- a sample Session per cluster (History, via `provenance_session_id`), to learn why the agent asked.

**Judge against today, not the log's era.** Policies, presets, accounts and guides change. An old
cluster may already be fixed. For each cluster, answer against the current state:

1. Would a set the caller's preset holds today auto-approve it?
2. If not, does a set exist that an agent could **request** with an expiring binding, such as an
   Action set, an egress credential, or a `k8s-account-*` use set?
3. If one exists, would an agent find it and know to ask? Check the guides agents read (sources:
   `agentplane/*/docs/agents/`, platform instructions in `cluster/cdk8s/agentplane/*instructions*`)
   and whether its kubectl account can list sets.

**Date every fix.** A fix that exists today may have landed mid-window. For each cluster whose fix
names an existing set, credential, Kubernetes account, guide line or tool default, find when it
appeared: `policy_object.object->'metadata'->>'creationTimestamp'` for policy records, `git log -S`
for guide text and defaults. Split the cluster's requests into before and after that time. The
before share is "already addressed", naming the change. Project clicks saved, and draw supporting
evidence ("N requests needed stats views"), from after-fix requests only.

**A sharp drop within a cluster is a signal.** Look for a fix that landed just before it before
explaining it as the work ending.

**Measure adoption; don't infer it from bindings.** Expired bindings are deleted, so "no current
binding" doesn't mean "never used". Count use directly: `egress_decision` rows by policy and
subject Identity for egress and credential routes, `action_decision` auto-approvals by set for
Action sets.

## 3. Iterate until diminishing returns

Work the human-path pool greedily:

1. Cluster what remains (see below) and pick the largest recent cluster that isn't keep-human.
2. Draft the cheapest proposal that covers it (§ 4), considering every bucket.
3. Backtest it over the **whole** pool. It may cover other clusters too. Remove every request it
   covers, then read the remaining requests again with that filter applied.
4. Repeat until the next proposal would save only a few clicks a month, or what remains is
   keep-human, one-offs or agent behaviour.

After each pass, check whether an earlier proposal can be merged into a broader or simpler later one.
Report the cumulative coverage curve: requests and clicks covered after proposals A, A+B, ….

Cluster by `(action_group, action_name, execution profile)`, then by argument shape. Note which
fields stay constant and which vary. Assign one bucket:

| Bucket                    | Signal                                                                                | Typical fix                                                                                                                                                            |
| ------------------------- | ------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Would match now**       | A set the Identity holds matches it today                                             | None if the set was added later; otherwise a bug (wrong profile selector, refused set)                                                                                 |
| **Requestable, unused**   | A set an agent could bind covers it, but agents ask per call after it existed         | Guide/instruction fix so agents request the binding; check how they discover sets                                                                                      |
| **Not bound**             | An existing set covers it; this Identity/preset lacks it                              | Add the set to the preset                                                                                                                                              |
| **Standing, constant**    | Always approved; the risky fields are constant                                        | `argument_schema` / `github_repository` set pinning them                                                                                                               |
| **Bursty / task-scoped**  | Approval bursts within one Session                                                    | Requestable set, bound with `expiresAt` per task                                                                                                                       |
| **Needs inspection**      | Approval depends on facts outside the arguments                                       | New typed policy kind (precedents: `github_public_repository`, `home_assistant_entity_control`)                                                                        |
| **Generic tool too wide** | The operator approves only one safe mode of a multi-mode tool                         | Wrapper Action with a narrow schema, then `exact_actions`                                                                                                              |
| **Credential/route gap**  | Approvals to read a system the agent could query directly with a scoped credential    | A read-only role in that system (Postgres, Grafana, Authentik, …) plus an egress credential and use set; see below                                                     |
| **Kubectl verb gap**      | `kubernetes_admin` calls for verbs the preset account lacks (logs, pod deletes, exec) | Narrow Kubernetes account (role set + use set) agents bind with `expiresAt`; or a scoped auto-approve on the `kubernetes_admin` Action; or widen the preset's role set |
| **Agent behaviour**       | Duplicates, re-keyed retries, needless requests, denials                              | Agent guide or platform-instruction fix, not policy                                                                                                                    |
| **Keep human**            | Irreversible or exfil-capable, or the request is itself a grant write                 | Leave on the human path; say why                                                                                                                                       |

A denied cluster never becomes an auto-approval.

**Extend Agentplane to new systems.** Agentplane is meant to grow integrations. A proposal may give
agents scoped access to a system they currently reach only through approved Actions or not at all.
The usual shape:

1. a read-only (or narrowly scoped) principal in the target system;
2. its secret held only by the egress proxy, which substitutes it for a placeholder;
3. an egress rule pinning host and methods, in a use set that agents hold standing or request
   with an expiring binding.

Follow existing examples in `cluster/cdk8s/agentplane/egress_staging_credentials.py` (Grocy, Home
Assistant, ActivityWatch, the `agentplane-postgres-read` reader) and the
[egress README](../../egress/README.md). Name the existing credential sources and route kinds it can
reuse. Where the system's credential or protocol doesn't fit them, say what new support the proxy needs.

## 4. Proposal fields

- **Rule sketch** in the existing cdk8s style, checked against the Action's live schema
  (`agentplane rpc actions GetAction '{"groupKey":"GROUP","actionKey":"ACTION"}'` or MCP `get_action`, whichever you have), with the correct
  profile selector.
- **Backtest** over the window: human-path requests covered, approved ones missed. Any **denied** or
  cancelled request that would match blocks the proposal.
- **Blast radius**: the worst admitted call the operator never approved.
- **Grant shape**: standing, requestable, or one-off.
- **Cost**: config only, new credential route, new policy kind (Go), or new Action. Give a rough
  LOC/files estimate. Staging risk per
  [agentplane AGENTS.md § Changes that can break staging](../../AGENTS.md#changes-that-can-break-staging).
- **Clicks saved/month**, from the after-fix rate when part of the cluster is already addressed.

## 5. Report

Write a Markdown report in the task scratch dir:

1. Window, sources, totals, median operator wait, coverage curve.
2. Cluster table with IDs `A`, `B`, …: group/action, count, Identities/presets, bucket, fix, fix
   existed since, requests before/after it, clicks saved, risk.
3. One section per proposal (§ 4).
4. Keep-human, agent-behaviour and already-addressed lists.
5. Gaps.

Rank by clicks saved ÷ (risk × cost). Other things equal, the operator prefers the option with fewer
lines and less new machinery. Reusing an existing set, credential kind or policy kind beats adding
one, and a guide fix beats new config. When two options fix the same cluster, show both with
their LOC. Ask which IDs to execute. Each chosen item becomes one small PR.
Mark a new policy kind as needing design review.

## 6. Attribution

Tag everything this skill produces so its results can be found and measured later:

- Apply the GitHub label `approval-friction` to every PR, including each PR in a stack. If the
  label doesn't exist yet, create it once.
- Put `#approval-friction` in every commit message as the trailer `Goal: #approval-friction`, and
  on its own line in the PR description. This repository's squash merges copy the description, so
  `git log --grep='#approval-friction'` finds the merged work.
