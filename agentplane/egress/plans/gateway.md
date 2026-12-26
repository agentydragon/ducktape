# Egress gateway and inference rollout

Apply the [boundary review](../../plans/service_and_storage_boundaries.md#how-to-choose-a-boundary)
to workload traffic. Keep independent deployments possible for inference alone,
egress alone and [Actions over MCP](../../plans/service_and_storage_boundaries.md#what-agentplane-must-support)
with neither listener.

## Move inference into the proxy

**Decided.** Run one gateway when both features are enabled. The
[combined binary](../README.md#inference-handler-capability) supports separate
listeners. The [staging chart](../../../cluster/cdk8s/agentplane/chart.py) still
configures standalone ingress. Combined operation exposes inference code to
the proxy's interception CA and upstream credentials. Review those permissions
against the [standalone network policy](../../../cluster/cdk8s/agentplane/llm_ingress.py).

1. Validate the [opt-in endpoint](https://github.com/agentydragon/ducktape/pull/21805)
   beside the existing Service. Test egress alone without a model key or catalog,
   inference alone without a CA for interception or an egress database. Leave
   budgets and routing to LiteLLM. Keep [ModelConfig](../../llm_ingress/api/model_config.proto)
   and the Codex catalog readable from local configuration during a LiteLLM outage.
2. Check both [authentication paths](../../llm_ingress/README.md#trusted-central-session-attribution)
   before switching backends. Hosted Codex uses HTTP with `/v1` through the sidecar,
   which presents the workload SVID over opaque CONNECT through `egress:8888`.
   Sampler uses direct HTTPS, its service SVID and typed Session delegation.
   Keep that delegation route-specific. Strip untrusted attribution, stamp verified
   claims and stream provider-native responses. Send the virtual key only to the
   configured upstream. Ordinary key substitution cannot establish Session identity.
3. Preserve `llm-ingress.agentplane-staging.svc.cluster.local:8080` through cutover
   and rollback. At each switch, run a direct sampler call and reconnect an existing
   hosted Session with its original credential. Send another input. A roll can break
   a tunnel or stream. Preserve uncertain provider outcomes without duplicate spend.
   Warn before any disruption requiring operator recovery.
4. Drain and retire standalone ingress only after both paths pass in staging.
   [Service addresses](../../../cluster/cdk8s/agentplane/llm_ingress.py) · [Forward proxy](../../../cluster/cdk8s/agentplane/egress.py)

[Isolated K3s evidence](https://github.com/agentydragon/ducktape/pull/21805) covers
a hosted turn after restart and direct inference during a history outage that
refused new CONNECTs. The gateway was already serving. Combined startup still runs
[egress migrations](../README.md#decision-history) before opening listeners.

### Who may spend?

[Ingress](../../llm_ingress/README.md) accepts any live workload Identity.
[Egress grants](../../../cluster/cdk8s/agentplane/egress.py) for keys such as
`litellm-cheap-experiments` cover a separate path.

**Proposal.** Reuse PolicySets and PolicyBindings for funded inference. Choose the
rule shape. Include it by default for hosted and centrally sampled agents. Verify
that an external agent bringing its own model can submit an Action over MCP without
gaining spend authority. Grant and withdraw funding mid-turn. Check the effective
Identity on each call. On observed loss or expiry of the last grant, refuse new
calls and cancel streams. Upstream charges may precede cancellation.
[Revocation bounds](../../plans/service_and_storage_boundaries.md#proxy-revocation-requirement)

## How do clients find services?

Compare proxy-only authorities with names that HTTP and gRPC clients resolve directly.
Try `gateway-control.agentplane` and `history-ingress.agentplane` for runner interfaces,
`notifications.agentplane` and `actions.agentplane` for agent calls. Show how each
client discovers available APIs and effective access without knowing the namespace,
cluster domain or port. Treat these names as proposals.

- Bind each exact alias to a deployment-owned endpoint, expected server identity,
  caller credential or audience and network policy. A name grants no access.
  Reject unknown or unavailable reserved routes without wildcard expansion or fallback
  to DNS or public egress.
- Test proxy exclusions, TLS authority and Pod and guest resolution. Check the collision
  between `gateway.agentplane` and Kubernetes Service/namespace shorthand.

## Where should first-party routes terminate?

[HTTP origins and gRPC service prefixes](../README.md#sidecar-routes) use separate
tables. Compare the following choices for each, including [reload and stream drain](../README.md#sidecar-configuration-updates).
Can central handle all outbound traffic and move a backend without restarting the sidecar
or weakening caller proof? Preserve backend authorization on every route. Treat [Runtime control](../../docs/runner_control.md#environments-receiver)
and History push separately. Control already uses direct mTLS. Streaming gRPC alone
does not rule out a proxy.

- **Tunnel by logical name.** Keep end-to-end mTLS. A misroute must fail the handshake.
  Decide whether to standardize names or add logical DNS names to certificates.
  `sessions` currently maps to `spiffe://agentplane/session-dispatcher`.
- **Terminate centrally.** Central authenticates the workload, verifies the backend
  and opens a new connection. Dispatcher sees only the gateway SVID. For `SubmitInput`,
  the [current caller proof](../../controlplane/session_dispatcher/dispatcher/SPEC.md#caller-proof)
  requires Action provenance for delegation. Tunnel admission provides no receipt.
  Prefer keeping this power out of central. A compromised gateway with such a grant
  could submit as another live Identity without a request from that workload.
- **Mixed.** Let the embedded inference handler use the Identity authenticated at
  the gateway while Sessions verifies the workload directly. Is this worth two
  route types? Compare caller audit and stream revocation with either uniform rule.
- **Direct relay or client.** Compare availability without central policy or proxy
  readiness against distributing service routes, credentials and updates to Pods
  and VMs. Weigh implicit identity attachment against explicit client authentication.
  Decide who logs decisions and enforces access when a call bypasses central.

A Pod network policy allowing the relay to reach a service also lets the agent try it.
Compare replay of a stolen credential directly and through central, where host, method,
path and substitution can constrain it. Decide separately whether agents may hold their
own credentials. Keep substituted upstream secrets out of the Sandbox and beyond its
ServiceAccount's reach.

For deployments needing neither filtering nor substitution, compare external traffic
blocked independently with unrestricted networking and agent-held credentials. Omitting
the proxy leaves networking unchanged. Specify discovery, identity, authorization and
lost diagnostics in each mode. Test actual control, History push and reconnect, Actions
and Notifications calls and denials, including a failed proxy and intentional omission.

### Who can assert an Identity?

Review every new [delegation](../../docs/delegated_authorization.md) by method,
source of the UID and what the receiver can verify. A provenance ID alone cannot
prove caller consent. Compare with these paths in source.

- [MCP edge](../../mcp_edge/README.md#authority) vouches for a Connection and grant.
  [Actions](../../action_service/SPEC.md#caller-admission-and-connection-authority)
  can act on its retained request after disconnection. Calling Dispatcher then
  needs a separate grant. The receiver still checks Session rights.
- [Sampler](../../sampler/SPEC.md#identity-and-admission) asserts the Session's
  recorded Identity for inference, History and Actions. Executor traffic uses
  component authority. Per-Identity client keys would need a separate decision
  on issuance, renewal, scope and attribution across Sessions sharing an Identity.
- Compare [workload issuance](../../docs/workload_authentication.md#workload-registrations)
  for Runtimes, sidecars and Action boxes with [broker](../../action_service/orchestration_v1/README.md#the-contract)
  and [wake](../../controlplane/environments/lifecycle/SPEC.md) powers. Substituting
  an upstream key or impersonating a Kubernetes account does not authorize central
  to assert workload identity to Dispatcher.

## Where should the proxy run?

Prefer a restricted proxy process. Sharing a policy binary can reuse code.
Sharing a process saves a deployment and service identity but grants the policy
writer's privileges to workload-facing code. Keep grant validation with the
credential definition in policy. Forwarding needs only the effective grant and
credential resolution. Preserve [admission history](../README.md#decision-history)
and its read APIs on the proxy. Reads may wait through a complete proxy outage.
Consider an explicit history-off mode only if a deployment needs it. Never bypass
a failed or ambiguous admission commit.

### Should egress own a copy of the grants?

Compare the [PolicyService watch](../internal/informer/informer.go) with a controller
provisioning Identity references and rules into a proxy-owned store. Would independent
operation justify duplicate state, reconciliation and a new write contract (API or
direct tables)? [Kubernetes account access](../../policy/SPEC.md#kubernetes-access)
uses GitOps for native bindings and live Agentplane authorization for impersonation.

- Revoke a credential grant during an open stream while the controller cannot
  reach the proxy. What can operators observe? Test local expiry, a delayed grant
  for a replaced UID and the [partition bound](../../plans/service_and_storage_boundaries.md#proxy-revocation-requirement).
  Catalog validity and Crossplane status prove neither replica convergence nor
  credential usability. Exercise the proxy.
- For OpenClaw without Kubernetes, resolve a static secret from another source
  without changing workload grants or proxy use. Compare an external secret store
  with PostgreSQL only when needed. [Definitions](../../policy/SPEC.md#egress-credential-definitions)
  currently reference Secrets or ServiceAccounts. [Destination restrictions](credential_transport.md)
