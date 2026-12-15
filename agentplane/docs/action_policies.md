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
disable, and it takes effect as the change reaches the service's policy view. A ServiceAccount is
no caller: its token admits nothing, and a binding naming one decides no request.

**Every policy kind is a typed contract.** The PolicyService record carries `type` and parameters;
the Go Action Service owns evaluation, while Python models validate and render those shapes. A constraint the
wire format cannot express is a new kind, never a DSL. Kinds that consult state outside the
arguments use the Go runtime's corresponding lookup, as `github_public_repository` does for
repository visibility.

**A policy set is the shared unit** and the only thing a subject references; a one-off grant is a
small set of its own. An `action_auto_approve` rule auto-approves a matching request; a request matching nothing
takes the human path. A set has no deny form; see [Rejected](#rejected) for the design rationale.

**A binding joins one subject to sets, by reference only.** A subject may have many bindings; the
effective policy is the union of the bindings' sets. An expired binding is equivalent to an absent
one: readers filter it at `expiresAt` and the Policy Controller deletes it. No caller-controlled field selects a binding: subjects resolve
from the authenticated workload principal or the Connection's bound Identity, never from a claimed
Thread ID or type.

## Ownership

PolicyService owns the records. GitOps manages standing sets and bindings through Crossplane;
runtime grants are written through PolicyService. Before a Sandbox launch, the app can create an
Identity and grant its selected sets with `GrantIdentityPolicyBinding`, then create the Sandbox
naming that Identity. An Identity-owned grant is deleted with the Identity. Other bindings that
reference it can block Identity deletion. Existing Sandbox-owned grants are cleaned up by the
Policy Controller and remain revocable through the legacy Sandbox operation. See
[Policy Controller grants](../policy_controller/SPEC.md#grants).

An operator can add another binding to an Identity, optionally with `expiresAt`. The Action Service
reads the resulting policy records; it does not interpret app preset names.

## Evaluate once

Policies are evaluated at admission against the objects as they are then, and never again for that
Action: a later edit, expiry or deletion changes the next Action's Decision, not this one's, the
same as a human approval is not withdrawn by a later change of mind. Dispatch keeps the
caller-authority checks (a live Identity and active grant) and adds no policy
re-evaluation; stopping approved-but-unclaimed work is an operator cancel, not a policy concern.
The Decision records binding names and `resourceVersion`s, set generations, and the leaf policy
that matched, so it explains itself after the objects change. When the caller-admission view is
unavailable, Identity calls are refused as `UNAVAILABLE`. A set with a rule that fails validation contributes nothing, and valid sibling
sets can still grant. The operator's `agentplane actions policy` view shows current missing, refused
and resolved sets from the same index admission uses; these diagnostics are not stored on the
PolicyBinding. The index follows PolicyService streams.

Evaluation finishes before the request is persisted, and an auto-decision commits in the same
transaction as the insert. A request is therefore never observable as `decision_pending` unless it
is waiting for a human, so nothing that watches for pending requests -- the operator queue, Web
Push -- surfaces one a policy is about to decide. The cost is that a caller cannot find or cancel
its request while evaluation runs; it holds the submit call instead, and a lost response is
recovered by idempotency key once the request commits. Every policy is blocking in this sense; a
non-blocking kind, whose request is persisted and shown to the operator while the policy runs,
would need its own state, so that `decision_pending` keeps meaning a human is being asked.

## Example

A Git-managed `github-reads` set can be bound to an Identity through PolicyService, either by a
Crossplane declaration or by an operator grant. A Sandbox and an MCP Connection acting as that
Identity use the same Action policy. Removing an Action from the set changes subsequent decisions
for both without editing the binding. A separate time-limited binding can widen the Identity's
policy until its expiry; earlier Decisions retain their policy evidence.

## Rejected

- **A policy DSL or expression language.** Every constraint is a reviewed Go implementation with a
  typed wire model; the YAML can only select and parameterize kinds, so what a set can grant is
  bounded by code review, not by what an expression can reach.
- **An `identities:` map in the Action Service settings as the external principal.** It would
  introduce a second identity vocabulary beside the shared PolicyService Identity.
- **Preset language on the binding** (a `<sandbox>-<preset>` name or a preset field). The service
  would then hold something only the app defines and nothing reads; the preset stays on the
  Sandbox's own annotation.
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
