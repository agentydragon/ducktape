# Identities, workload authentication and Kubernetes accounts

The decided model (one `Identity`, three credential forms, lifetime, isolation and the
three-operation launch) is in the [Identities ADR](../docs/adr_identities.md). Status and
dependencies are DAG section [14](task_dag.md#14-identity-and-kubernetes-accounts-cutover).

The landed contracts are in the [Policy Controller SPEC](../policy/SPEC.md) (grants,
expiry, `PolicyService` Identity watches and deletes), the [egress SPEC](../egress/SPEC.md) § Decision
(impersonation), [workload authentication](../docs/workload_authentication.md) and
[agent RBAC](../../cluster/docs/agent_rbac.md#kubernetes-accounts) (the accounts staging renders).
What follows is what the cutover left open.

## Identity lifetime

The decided rules are in the [ADR](../docs/adr_identities.md#lifetime). A leaked identity costs
nothing while nothing authenticates as it, but its bindings stay latent authority for whoever can
later run as it.

Identities that exist for a single Session stay wanted from the app (operator, 2026-11-10): "create
a Session with a fresh identity just for it". Who creates one, how its lifetime follows the
Session's, its cleanup, and whether it ever needs a Kubernetes account of its own are open under
[`SESSION_IDENTITY_PROVISIONING_DESIGN`](task_dag.md#session_identity_provisioning_design--session-scoped-identities);
open question 6 below is the creator half.

**Acting as an Identity** is decided in the [ADR](../docs/adr_identities.md#isolation). Cross-Identity
sends still require `session_inbox_access`, whose current targets are Sandboxes and their tags; the
[permissions proposal](permissions.md) targets the Session's execution Identity instead.
Review grouping and launcher lifetime under
[`SESSION_ACCESS_GROUPING_DESIGN`](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments).
Broader History reads remain held by `THREAD_READ_POLICY_DESIGN`.

- **Action boxes:** creating one is lifecycle. Today it is granted explicitly, through the Action
  Service's `action_auto_approve` policy on the effective caller. **Open consideration** (operator,
  not decided): an agent creating its own boxes with automatic approval is a deliberate path, so MCP
  clients can run bash and use egress credentials; if needed it can stay a privileged component
  (the MCP edge, acting for the Identity through delegation, under policy) rather than the
  Identity's own SVID being allowed to create boxes directly.

## Changing an environment's identity

Review [changing the Environment and its Sessions together](identity_ownership.md#changing-identity-together),
including whether pausing the Environment is necessary or sufficient.

Deployed: [Environments SPEC § Identity](../controlplane/environments/SPEC.md#identity) (admission, credentials),
[EnvironmentService SPEC](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization)
(rebind) and [Dispatcher SPEC](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-binding) (retained Sessions).

## Central Sessions with no environment

Decoupling a central Session from any Sandbox, so it exists with none and attaches and detaches
environments, is an operator goal (2026-11-10). The
[creation review](task_dag.md#central_session_creation_contract--opening-a-central-session-without-an-environment)
covers how a central Session names an existing Identity independently of placement.
[Session-managed provisioning](task_dag.md#session_identity_provisioning_design--session-scoped-identities)
is a separate decision. [Dispatcher](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
checks `create` on the Identity and `bind_session` on the Environment for
Identity callers in both placements. The execution Identity UID must match the exact
Environment’s live binding. Define the replacement authority check when
there is no executor.

The central sampler already delegates its History and service calls, including the code-mode Action
`tools` namespace, for the central Session as that Identity, authenticating with its own service
SVID ([sampler SPEC](../sampler/SPEC.md#action-tools)); executor tools stay environment-bound. When
an environment is attached, its Identity must match the Session's, and the Sandbox SVID resolves to
the Environment's acting Identity; the Sandbox contract and accepted rollout are recorded in the
[rollout evidence](../docs/sandbox_identity_cutover_2026_11_12/README.md). The sampler's egress
stays its own, and a Kubernetes account grant is inert until an environment is attached.

## Operator UI

Nothing in Kubernetes owns an identity, so the app shows identities as first-class objects and lets
the operator end them (operator, 2026-11-05):

- **Identities list:** origin (git, app, Session), what references it (Sandboxes, Sessions,
  Connections), bindings with expiry, the accounts it may present, last activity, and an
  unreferenced filter so a leak is visible.
- **Delete:** refused while referenced, naming the references; git-origin identities are
  read-only. The UI preview can go stale. [PolicyService checks claims](../policy/SPEC.md#identity-claims)
  in the delete transaction. A concurrent launch that loses the race cannot register a claim.
- **Finish an agent:** the Thread's finish and a Sandbox delete offer to take the identity along when
  nothing else names it, selected by default only for an identity the app minted for that launch
  (an annotation records it at creation).
- **Start a session** (operator, 2026-11-05): a new identity takes the picked sets as its launch
  binding; an existing identity hides the set selector and shows its bindings read-only. Widening
  is a deliberate grant with its own expiry on the identity's page. The same form chooses placement
  (new environment, existing environment or none); an existing environment fixes the identity to its
  own. One submit makes `CreateEnvironment` then `CreateSession`, or just the second.

## Open questions and tricky bits

1. **Pod-bound checks per route.** Services verify the SVID themselves (decided 2026-11-05); settle
   per route what each does with the Pod-bound checks it makes today.
2. **Credential descriptions as the only instructions.** Settle the convention for that prose,
   generated by cdk8s and the controller alike, and whether the rules endpoint carries a structured
   `howToUse` for every credential kind.
3. **Stored principals.** Confirm that rewriting rows whose Sandbox still exists and marking the rest
   historical is enough for the retained Sessions the operator wants readable, since same-principal
   reads of historical rows are unavailable.
4. **Who authors role sets.** Whether the app may author `KubernetesRoleSet`s, or only grants to
   Flux-authored ones.
5. **An `IdentityGroup` kind** (operator asked 2026-11-09), only if many short-lived identities need
   one grant that cannot be their launch set. Label selection stays rejected: namespaces are named,
   never selected.
6. **Who mints identities.** Recommendation: collapse the app-minted path into Dispatcher's, so every
   non-Flux identity is Session-managed and the finish dialog deletes it through the Session; the
   launch form already calls `CreateSession`, and create-then-bind makes the Sandbox-first order
   unnecessary.
7. **API groups by domain** (operator asked 2026-11-09). Environments, Agentplane identity and
   affordances, and Kubernetes grants share one API group; the grant kinds' Go package sits in
   `policy/api`. This remains a deferred API-design question; the workload cutover did not rewrite
   these kinds or make a group move a prerequisite.
8. **Accounts per preset or per role set** (operator, 2026-11-09: per preset for now; reconsider).
   Per role set is finer-grained, but an agent then needs a different token per command.

## Exit

This plan owns the identity and lifecycle decisions until they graduate to maintained docs.
Remaining automated acceptance and the cleanup reference decision are tracked in the DAG.
