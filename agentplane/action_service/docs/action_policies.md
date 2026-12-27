# Action policies

[Action Service specification](../SPEC.md) · [Policy evaluation](../README.md#action-policy-sets-and-bindings)
· [PolicySets and bindings](../../docs/adr_policy_sets.md) · [Launch presets](../../app/docs/launch_presets.md)

## Model

Authenticate the workload's bound Identity or the Identity selected at MCP
Connection consent. Require a live binding for that exact Identity. Removing
the last binding or deleting the Identity disables access as the change reaches
the service. A ServiceAccount token or a claimed Thread ID grants nothing.

For auto-approval, a matching `action_auto_approve` rule must cover the Action,
its arguments or resources and the exact `policy.executionProfileId`, even when
the only profile is implicit. Null or omitted selectors match only unprofiled
requests. [Execution profiles](../README.md#execution-profiles)

**Every policy kind is a typed contract.** The PolicyService record carries `type` and parameters;
the Go Action Service owns evaluation, while Python models validate and render those shapes. A constraint the
wire format cannot express is a new kind, never a DSL. Kinds that consult state outside the
arguments use the Go runtime's corresponding lookup, as `github_public_repository` does for
repository visibility.

Grants union across live bindings. A request with no matching grant needs human
approval. Sets have [no deny form](#rejected).

## Ownership

[PolicyService](../../policy/SPEC.md#grants) owns the records. Crossplane declares
standing sets and bindings under `spec.forProvider`. The app can grant sets to
an exact Identity at launch or later. Action Service evaluates the resulting
rules independently of preset names.

## Evaluate once

Policies are evaluated at admission against the objects as they are then, and never again for that
Action: a later edit, expiry or deletion changes the next Action's Decision, not this one's, the
same as a human approval is not withdrawn by a later change of mind. Dispatch keeps the
caller-authority checks (a live Identity and active grant) and adds no policy
re-evaluation; stopping approved-but-unclaimed work is an operator cancel, not a policy concern.
The Decision records binding names and `resourceVersion`s, set generations, and the leaf policy
that matched, so it explains itself after the objects change. When the caller-admission view is
unavailable, Identity calls are refused as `UNAVAILABLE`. A set with a rule that fails validation contributes nothing, and valid sibling
sets can still grant. The operator's `agentplane rpc actions GetActionPolicy '{}'` view shows current missing, refused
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
