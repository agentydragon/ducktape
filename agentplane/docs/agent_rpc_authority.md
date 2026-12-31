# Agent RPC authority

The receiver authorizes every call. Choose the route according to whose authority the call needs.

| Agent asks for                                          | Route                                                           | Who decides                                                                                              |
| ------------------------------------------------------- | --------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| An annotated RPC as itself                              | MCP Edge or Central Sampler → receiver                          | The receiver checks the agent's Identity.                                                                |
| A reflected RPC under another Identity                  | An Action with a named caller profile and `run_as_identity_uid` | A person signed in with that Identity's login approves, then the receiver checks that Identity's grants. |
| `history_wait/wait_for_turn` as itself                  | Action Service, caller profile without a named UID → History    | `OWN_IDENTITY` auto-approval, then History checks the caller's Identity.                                 |
| The Action Service's own authority, while still offered | Action Service, `action_service` profile → receiver             | Action policy or the operator, then the receiver checks the service's grants.                            |

A refused call ends there. Neither host changes credentials or resubmits the call as an Action
([Code Mode](../sampler/internal/residentruntime/session/codemode_actions.go)). The agent may make a separate,
visible request.

## Calling a service as the agent

Both hosts follow the [delegated authorization contract](delegated_authorization.md). Their service SVID is the
actor. The envelope names the agent's Identity UID and one provenance.

- **MCP Edge**, for an external MCP client: Connection provenance. Each call resolves the OAuth bearer to its
  active Connection grant again ([`ToolContext`](../mcp_edge/internal/actionclient/core_client.go)). The bearer
  stays at Edge.
- **Central Sampler**, for Code Mode in a central Session: Session provenance, from the Session binding the runtime
  established ([`DirectTool`](../sampler/internal/actions/client.go)). Outside a Session the Sampler has no Identity
  to act as.

A receiver turns this on with `service_delegation.tool_hosts` ([`delegation.proto`](../identity/auth/delegation.proto)).
Both hosts may then delegate on each annotated unary method it serves and read its reflection
([`ReflectionCallers`](../identity/auth/service.go)). Each handler runs its ordinary checks for the effective
Identity. Dispatcher records the actor beside the Identity; a direct call has no Action correlation.

[`exposed_services.py`](../../cluster/cdk8s/agentplane/exposed_services.py) holds one entry per service. Both hosts'
`tool_peers`, the receivers' `tool_hosts` flags, the Action Service's `grpc` groups and the CLI's service list derive
from it.

## Requesting approval for a different Identity

Look up the Identity by name with `policy/GetIdentity`, then put its UID in `run_as_identity_uid`
alongside the selected `execution_profile_id`. The original workload still owns the request. The
Action executor sends the effective Identity and the Action's request and execution IDs; the
approval is valid only for the named Identity. Use `actions/SubmitActionRequest`, or a tool whose
live input schema offers the named UID. See the [Action lifecycle guide](../action_service/docs/agents/action_lifecycle.md).

An Action runs with the named Identity's ordinary authority. Where the receiver implements an
admin grant for Actions, the approved Action can also use that grant, within that receiver:

- Actions admin can query all Action requests and their events; cancellation remains the submitter's right.
- History admin can read records across Sessions. Egress admin can read decisions for other subjects.
- Threads admin can read across Threads. Writes are recorded as the operator with Action provenance;
  edits still require an operator-authored message.
- Policy admin can manage policy records and Identities. Sessions and Environments admin Actions
  may manage other workload Identities' resources, subject to the receiver's target and binding checks.

## Tools from reflection

[`rpctool.Catalog`](../grpc/rpctool/catalog.go) dials each peer with the host's own credentials and refreshes each
service's reflection independently. A failed read withdraws only that service's tools until the next success. Each
annotated unary method becomes one tool, `<group>__<Method>`, titled `<group title>: <Method>`. It carries the
method's `action` description, a JSON schema of its request ([`schema.go`](../grpc/rpctool/schema.go)) and a
read-only hint from its effect. The host converts arguments with ProtoJSON and checks protovalidate rules before
calling; the receiver checks them again. A failure gives the agent the gRPC code, the message and any field
violations.

[`directtools`](../action_service/client/directtools/catalog.go) opens the catalog for both hosts. Edge lists these
tools beside its Action tools; Code Mode calls one when the agent supplies neither an execution profile nor a named Identity.

## Lost replies

A lost write reply can leave the outcome unknown on either route: the receiver may have committed. A write that fails with
an ambiguous code tells the agent to read its target before repeating it. Where the receiver has an idempotency
contract, repeating the request with the same key returns the stored result. For example,
[Threads](../thread_service/internal/store/store.go) checks its mutation receipt before stale edits. An Action receipt
proves submission, not the receiver's commit.
