# Agentplane service and storage boundary review

After moving Identities to PostgreSQL, which Agentplane records should share a database, and which
capabilities need their own deployment? These are separate decisions. An Identity and its grants
can share a transaction while the proxy that enforces those grants runs in its own process.

The aim is to keep Agentplane usable in pieces. Splitting every capability into a service has
given us separate migration machinery, startup code, configuration and SPIFFE identities to
maintain. Grouping everything together risks making a small installation depend on components it
never uses. For each proposed boundary, ask what must change atomically, what can be omitted,
and which privileges or failures need isolation.

## Which capabilities can run on their own?

| Use case                                                                                                                           | What the operator needs                                                                     | What they should be able to omit                                                         |
| ---------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| **Actions over MCP.** An external client submits an Action over an authenticated Connection.                                       | Identity, bound approval policy, Action execution and a record of the decision and outcome. | Egress proxy and its CA, hosted Sandbox or Session, central sampler and Session History. |
| **Egress for OpenClaw.** An independently hosted workload uses Agentplane for network access and upstream credential substitution. | Workload authentication, Identity, bound egress rules and the proxy.                        | MCP, Actions, hosted Sandbox or Session, central sampler and Session History.            |

These are design checks. For instance, would an Actions-only installation start with the proxy
disabled and no proxy configuration? A hosted harness using host-provided networking, or running
offline when its model permits, is a further case to explore.
[MCP edge](../mcp_edge/README.md) · [Egress proxy](../egress/README.md)

## Which state belongs together?

| State                                      | Current owner or selected direction                                                                                                                          | Reason or open question                                                                                                                                           |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Identities, policy sets and bindings       | Identity records live in PostgreSQL. The selected move puts both policy kinds in the same PolicyService database.                                            | Grant creation can check the live Identity and write the binding in one transaction. Deleting an Identity can remove its owned grants in that transaction.        |
| Action records and proxy logs              | Actions owns requests, decisions and outcomes in PostgreSQL. Egress writes best-effort admission decisions to its own database.                              | The two standalone use cases need different records. Neither requires Session History. Does either store need its own deployment?                                 |
| Sandbox and Kubernetes resources           | The Sandbox is a Kubernetes CR today. Kubernetes runs its Pod or VM and applies native grants such as RoleBindings.                                          | Provisioning compute and granting an Identity access to a cluster are independent capabilities. Which Sandbox metadata, if any, belongs in Agentplane's database? |
| Session records, sampler state and History | Dispatcher owns the Session, commands and mailbox. Notifications owns subscriptions. The harness or sampler owns continuation state. History retains events. | Which records share a lifetime and need coordinated deletion? Which can an installation omit?                                                                     |

For the policy cutover, the catalog starts empty. Crossplane recreates the cdk8s-defined sets and
bindings through ordinary policy CRUD. Kubernetes holds the managed resources and reconciliation
status. Existing Identity records retain their UIDs. Core policy operations should be testable
against PostgreSQL without starting a Kubernetes API server.
[Policy migration](https://github.com/agentydragon/ducktape/pull/21170) · [Task DAG](task_dag.md#grant_objects_db_design--plan-the-policybinding-and-policyset-cutovers)

### Which Identity dependencies justify sharing a database?

Identity consumers already depend on PolicyService. A proxy checking whether an Identity is
live can look it up or watch for changes. Reading the same PostgreSQL database directly could
avoid an RPC or maintaining a local view, at the cost of coupling the reader to the database
schema and availability. The revocation bound sets how fresh the answer must be.

Session creation shows a stronger reason to share storage. With Identity claims enabled,
Dispatcher registers a claim before committing a Session and must account for a failed commit.
If an open Session should block Identity deletion, storing its open state and Identity
reference in the Identity database could enforce that rule in one transaction. If a Session
may outlive its Identity and lose access, that rule falls away. Neither choice requires its
transcript to share the database. Running components in one process is a further decision about
deployment cost and privileges.
[Dispatcher Identity claims](../session_dispatcher/dispatcher/SPEC.md#identity-claims)

### Delete one Session by ID

Today this operation would reach across several owners, including a native harness's storage in
its Sandbox or the central sampler's PostgreSQL database. If one owner is offline halfway through
deletion, what can the operator rely on, and who finishes cleanup? Use that operation to judge
whether grouping Session records would simplify their lifetime.
[Dispatcher](../session_dispatcher/README.md) · [Notifications](../notification_service/README.md) · [Central sampler](../sampler/README.md)

A future Session might pick up an authored conversation after the Session that worked on it is
deleted. That thread would likely be much smaller than a full transcript because it could omit
routine tool calls and output. Its lifetime and whether raw History can be optional are open
questions. Deletion of today's scattered Session records can be designed independently.
[Authored conversations](../x/authored_conversation/README.md)

## Where should the proxy run?

**Open.** An optional listener in the Identity and policy process would save a deployment and
service identity. A separate proxy process could read grants and write decision logs while only
the control plane can change grants. Both could ship in the same binary. Either layout must
support Actions over MCP with the proxy disabled.

### Proxy revocation requirement

Every replica must refuse new requests and close affected connections within a short bound after
an Identity is deleted, a granting permission disappears or a binding expires. An idle Kubernetes
watch must close even if the client never sends another request. The duration and mechanism are
open. A proxy using a local view must meet the bound even when updates stop.
[Revocation task](task_dag.md#egress_live_revocation--abort-traffic-when-authorization-lapses)

## Where does workload registration end and provisioning begin?

Today the proxy validates the certificate against its workload CA, looks up the credential
registration in Kubernetes and resolves the live Identity. A proposed split puts the SPIFFE URI
and its binding to an Identity in PostgreSQL. The Kubernetes environment provisioner would arrange
issuance through cert-manager and mount the resulting Secret into the Pod. Registration storage
remains open.
[Workload authentication](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)

Two independent possibilities are desirable for later. Docker or a local client program could
run an Agentplane environment and deliver its credential. An installation could also accept
certificates from an operator-configured issuer that handles renewal without cert-manager.
Neither is a prerequisite for the Kubernetes path.
