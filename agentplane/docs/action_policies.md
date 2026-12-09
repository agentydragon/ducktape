# Action policies

How the single operator configures bounded auto-approval for both caller classes of the Action
Service: external MCP Connections and harnesses running in Sandbox Threads. The contract is in the
[Action Service specification](../action_service/SPEC.md) § Action policies, the implementation in
its [README](../action_service/README.md) § Action policy sets and bindings, the integration app's
binding writer and Sandbox view in the [app README](../app/README.md) § Policy bindings, and presets
in [launch presets](launch_presets.md). This document records the model's shape and the reasons
for it.

## Model

Two PolicyService kinds, `PolicySet` and `PolicyBinding`, plus the `Identity` kind as the caller
principal. GitOps declares both as `agentplane.m.allegedly.works/v1alpha1` records of the Agentplane
Crossplane provider (`cluster/providers/agentplane`),
whose `spec.forProvider` carries the spec in the table; the Action Service watches the records the
provider reconciles.

| Kind            | Spec                                                                                               |
| --------------- | -------------------------------------------------------------------------------------------------- |
| `PolicySet`     | `rules`: typed rules; each Action auto-approval rule holds one policy                              |
| `PolicyBinding` | `subject` (an Identity `name`, or a ServiceAccount `{namespace, name}`), `policySets`, `expiresAt` |

Both are shared with the other rule types' readers ([Policy Controller](../policy_controller/SPEC.md));
the Action Service reads `action_auto_approve` rules. Set `policy.executionProfileId` to a profile ID
to match it exactly, including when the Action selects its sole profile implicitly. A null or omitted
selector matches only unprofiled requests. Each rule also checks the Action and its configured
argument or resource constraints. A profile with no matching grant takes the ordinary operator
approval path. [Example PolicySet rule](../action_service/README.md#execution-profiles)

**Every caller is an Identity.** A workload acts as the Identity its SVID's `WorkloadCredential`
names, and an MCP Connection as the Identity the operator bound it to, so there is one identity
vocabulary and one subject shape. A live `PolicyBinding` naming the Identity incarnation is what
admits it at all, however it arrives: the consent UI lists the policy namespace's live Identities
for the operator to pick one for a Connection. An Identity no live binding names is refused at the
transport, directly or through a Connection. Removing its last binding or the Identity is the
disable, and it takes effect on the next call rather than at the next consent. A ServiceAccount is
no caller: its token admits nothing, and a binding naming one decides no request.

**Every policy kind is a typed contract.** Kubernetes carries `type` and parameters; the Go Action
Service owns evaluation, while Python models validate and render those shapes. A constraint the
wire format cannot express is a new kind, never a DSL. Kinds that consult state outside the
arguments use the Go runtime's corresponding lookup, as `github_public_repository` does for
repository visibility.

**A policy set is the shared unit** and the only thing a subject references; a one-off grant is a
small set of its own. An `action_auto_approve` rule auto-approves a matching request; a request matching nothing
takes the human path. A set has no deny form; see [Rejected](#rejected) for the design rationale.

**A binding joins one subject to sets, by reference only.** A subject may have many bindings; the
effective policy is the union of the bindings' sets. An expired binding is equivalent to an absent
one: the Policy Controller deletes it at `expiresAt`. A subject is every caller proving that account, so bind only an
account dedicated to one workload. No caller-controlled field selects a binding: subjects resolve
from the authenticated workload principal or the Connection's bound Identity, never from a claimed
Thread ID or type.

## Ownership

Each object is owned by Git through Flux or by a runtime writer (the integration app, or the
operator with `kubectl`); the split is per object, never per kind.

- Policy sets and caller ServiceAccounts normally live in Git next to the environment's Action
  Service settings (`cluster/k8s/agentplane-staging/`); one created at runtime is simply
  not Flux-owned.
- The integration app writes one `PolicyBinding` per Sandbox it launches, naming the
  ServiceAccount it gave that Sandbox to run as, with an `ownerReference` to the Sandbox so it is
  garbage collected with it.
  Which sets a preset selects is the app's knowledge, kept in its own labels and annotations; the
  Action Service reads `spec` only and never sees preset language.
- Widening one Sandbox later is another binding for the same subject, written through the app or
  `kubectl`, usually with `expiresAt`. Re-resolving a preset touches only the bindings the app owns.
- ServiceAccount bindings are ordinarily Git-managed; a runtime, expiring one works the same way.

## Evaluate once

Policies are evaluated at admission against the objects as they are then, and never again for that
Action: a later edit, expiry or deletion changes the next Action's Decision, not this one's, the
same as a human approval is not withdrawn by a later change of mind. Dispatch keeps the
caller-authority checks (an active grant, an eligible ServiceAccount) and adds no policy
re-evaluation; stopping approved-but-unclaimed work is an operator cancel, not a policy concern.
The Decision records binding names and `resourceVersion`s, set generations, and the leaf policy
that matched, so it explains itself after the objects change. Until the informer has synced, every
caller is human-only; a set with a rule that fails validation contributes nothing, and valid sibling
sets can still grant. The operator's `agentplane actions policy` view shows current missing, refused
and resolved sets from the same index admission uses; these diagnostics are not stored on the
PolicyBinding.

Evaluation finishes before the request is persisted, and an auto-decision commits in the same
transaction as the insert. A request is therefore never observable as `decision_pending` unless it
is waiting for a human, so nothing that watches for pending requests -- the operator queue, Web
Push -- surfaces one a policy is about to decide. The cost is that a caller cannot find or cancel
its request while evaluation runs; it holds the submit call instead, and a lost response is
recovered by idempotency key once the request commits. Every policy is blocking in this sense; a
non-blocking kind, whose request is persisted and shown to the operator while the policy runs,
would need its own state, so that `decision_pending` keeps meaning a human is being asked.

## Example

Staging's Git-owned half is the `github-reads` set, the `claude-ai` `Identity` and its
`k8s-account-claude-ai` account, and the `claude-ai` `PolicyBinding` naming that Identity, defined in
`cluster/cdk8s/agentplane/actions_staging_policies.py` and generated into
`cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml`. The runtime half,
for a Sandbox `coder-7f3a` acting as Identity `coder-1`, launched from a preset naming `github-reads`:

```yaml
# Written by the integration app at launch.
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicyBinding
metadata:
  generateName: coder-7f3a-
  namespace: agentplane-staging
  labels: { app.agentplane.allegedly.works/managed-by: integration-app }
  ownerReferences:
    - { apiVersion: agentplane.allegedly.works/v1alpha1, kind: Sandbox, name: coder-7f3a, uid: 2c1d9e1a-… }
spec:
  forProvider:
    subject: { identity: { name: coder-1 } }
    policySets: [github-reads]
---
# The operator widens that one Sandbox for the afternoon.
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicyBinding
metadata:
  name: coder-7f3a-ducktape-push-20260912
  namespace: agentplane-staging
  ownerReferences: [same owner]
spec:
  forProvider:
    subject: { identity: { name: coder-1 } }
    policySets: [ducktape-push]
    expiresAt: "2026-09-12T20:00:00Z"
```

A `search_code` auto-approves for the Sandbox's Identity and for a Connection acting as `claude-ai`
alike;
removing that action from `github-reads` makes the next one wait for the operator for both, with no
binding edited; at 20:01 the push grant is gone and the Decisions it produced still name the
binding revision they used.

## Rejected

- **A policy DSL or expression language.** Every constraint is a reviewed Go implementation with a
  typed wire model; the YAML can only select and parameterize kinds, so what a set can grant is
  bounded by code review, not by what an expression can reach.
- **An `identities:` map in the Action Service settings as the external principal.** It was a
  second identity vocabulary beside the Sandbox's ServiceAccount-backed one, with its own
  enable/disable and no native permissions; a labeled ServiceAccount is one principal for both.
- **PostgreSQL or app configuration as the policy store.** Ownership is per object: Git through
  Flux for the reviewed sets and callers, a runtime writer for per-Sandbox bindings that must be
  garbage collected with the Sandbox. Kubernetes objects give both writers one authority, an
  `ownerReference` cascade, and a status condition for validation feedback; either alternative
  needs a second sync path for one of the writers.
- **Preset language on the binding** (a `<sandbox>-<preset>` name or a preset field). The service
  would then hold something only the app defines and nothing reads; the binding carries only the
  app's managed-by label, and the preset stays on the Sandbox's own annotation.
- **`autoDenyIf` and `autoDenyUnless` as accepted-but-unevaluated fields.** A set once carried two
  more lists beside the auto-approve one that were parsed and validated, were
  reported to callers and to the Sandbox page, and decided nothing. A `Ready=True` said the spec
  parsed, so a deny-only set was indistinguishable in `kubectl get` from a fence, and
  `get_action_policy` told an agent its denials were real when nothing enforced them -- the one
  surface where a reader is guaranteed not to double-check, and the opposite of the guarantee this
  page makes, that what the view reports and what a Decision decides cannot drift. An inert control
  is worse than an absent one, so the fields are gone; `v1alpha1` makes each cheap to add back when
  an evaluator exists to make it true. A future request to add a deny would first need to decide
  whether a deny belongs on the set at all, since a set is the _shared_ unit and a deny is per-subject.
  The two cases that look like a deny -- hiding a tool the operator will never approve, and refusing
  what the caller's own identity already covers -- are a catalog question and a caller-side one
  rather than policy kinds.
- **Re-evaluating policy at dispatch.** An approval a later object edit could withdraw is a
  different contract from a human approval; dispatch re-checks caller authority only.
- **Persisting the request before evaluation and deciding in a second transaction.** The request
  is committed as `decision_pending` for the length of the evaluation, and every reader of pending
  requests sees it: Web Push notified the operator about requests the policy approved
  milliseconds later, as a notification with nothing left to decide. A separate "policy pending"
  state fixes that too, but every reader of the state then has to handle it, and a crash
  mid-evaluation leaves a row that needs a sweep; deciding first leaves nothing behind.
