# Agent RPCs under caller and operator authority

**Proposal.** Let MCP Edge and Central Sampler call explicitly enabled Agentplane reads
directly as the agent. Keep Action Service in the path when an agent asks to borrow
authority or explicitly requests a durable receipt.

Consider two calls to [`ReadThread`](../thread_service/api/threads.proto) with identical
arguments. A participant reading its own thread needs a membership check. An agent asking
the operator to share a private thread needs a decision about **who may receive which
messages**. The RPC descriptor is the same. The authority and recovery requirements differ.

## Where the paths split

Today even a [direct MCP tool](../mcp_edge/internal/mcpserver/direct.go) submits an
Action with `decided_only`. [Code Mode](../sampler/internal/residentruntime/session/codemode_actions.go)
uses the tool intent as a submission key and waits for the receipt. For an Identity using
the group's caller profile, [admission](../action_service/internal/rpc/submit.go)
automatically allows the request with reason `OWN_IDENTITY`. The target still checks
access. We persist arguments, a decision, execution state and another copy of the result
even for a read that the caller could simply repeat.

| Agent asks for                  | Route                                      | Who decides                                                          |
| ------------------------------- | ------------------------------------------ | -------------------------------------------------------------------- |
| An enabled read as itself       | Edge or Sampler → target                   | Target authorizes the Identity                                       |
| A durable caller-profile Action | Action Service → target                    | Same Identity check, with a receipt                                  |
| Action Service's own authority  | Existing `action_service` profile          | Action policy or operator, then target checks service credentials    |
| One use of operator access      | Proposed operator-approved Action → target | Explicit operator decision, then target verifies that specific grant |

A permission error ends the call. Neither client escalates, changes credentials or
submits an Action automatically. An agent can make a separate, visible request.

## Reading as the agent

Both hosts use the [delegated authorization contract](delegated_authorization.md).
The mTLS certificate identifies the actor. The delegation names the effective Identity
by UID and carries exactly one kind of provenance.

- **External agent:** MCP `tools/call` selects `threads__ReadThread`. Edge resolves the
  OAuth bearer against the active Connection grant on each call. It derives the UID,
  Connection ID and grant ID from that [verified binding](../mcp_edge/internal/actionclient/core_client.go).
  The bearer stays at Edge.
- **Central Session:** Code Mode invokes the Threads tool. Sampler reuses the
  [Session binding](../sampler/internal/actions/client.go) established by the runtime:
  Identity UID and Session ID. The Sampler process outside a Session gets no participant
  access merely by presenting its workload certificate.

The host calls ThreadService over native gRPC. Tool arguments contain only the read
request. [Threads](../thread_service/internal/rpc/service.go) currently requires Action
provenance for delegated identities. Extend admission on the selected methods to accept
Edge with Connection provenance and Sampler with Session provenance. Keep existing Action
delegation for durable requests. Resolve the live UID and run the same participant check
for all three. A Session or grant ID alone conveys no access.

This grants each host real trust to assert Identities on those methods. Configure exact
actor, method and provenance combinations at the receiver. A general service allowlist
is insufficient. An alternative synchronous proxy in Action Service would centralize
routing but still need a way to represent these calls without inventing Action IDs,
and its outage would still block reads.

Return the result through the normal tool adapter. A repeated read can see newer data.
Code Mode can retain its tool intent and output for the conversation; neither path needs
an Action worker or receipt. Trace method, actor, provenance and status without logging
message bodies.

## Asking the operator to share a result

The MCP agent uses `request_action`; Code Mode selects the same proposed operator
profile in submission metadata. Both submit as the agent with the original provenance.
Neither supplies an operator credential. The existing `action_service` profile uses
workload credentials; Threads recognizes the App as operator. Giving Action Service
blanket operator access would let unrelated calls bypass participant checks.

1. Action Service accepts this profile only for methods whose receiver supports it.
   Freeze the target service, full RPC method, validated arguments including defaults,
   requesting UID, originating Session or Connection grant, and expiry. Reject a changed
   binding at dispatch. Require an explicit operator decision even if policy would
   auto-allow the same method. Denial or expiry ends the request without dispatch.
2. Show the disclosure in the approval UI: “Share the latest 20 messages of thread T
   **at execution time** with agent A in Session S?” Show the cursor and any other
   selection fields. A grant for one page excludes a refresh, another page, and
   subsequent participation. If the operator needs to review the exact text first,
   a separate snapshot flow must pin message revisions before approval.
3. Action Service dispatches as the authenticated executor. Keep the requester as the
   effective Identity and use Action provenance. Threads must independently verify
   that this execution has a matching operator grant before applying operator access.
   For example, Threads could redeem the grant through a narrow authenticated RPC to
   Action Service. Check the receiver, execution, requester, method and actual arguments
   against the approved request and atomically mark the grant used. Recheck expiry
   and operator authority. Fail closed on mismatch, replay or verifier outage.
   An execution ID alone proves nothing. The agent never receives a reusable grant.
4. Store one result for recovery. Bind release to the approved recipient and originating
   context, including on lookup by idempotency key, watches and history views. Recheck
   the live Identity and Session or Connection grant before release. Keep the payload
   out of general receipt listings, notifications and logs. Define retention and
   enforce equivalent visibility on downstream copies before enabling this mode.

Recover a lost submission reply with the original submission key. Recover a lost
delivery from the stored result without rereading Threads. If dispatch consumed the
grant but no result was saved, report an unknown outcome and require fresh approval
for a new query. A later read might disclose different messages.

## One tool definition, two execution paths

Share a descriptor adapter between Edge, Sampler and Action Service. It maps an
explicitly exposed tool to a configured peer, exact method, validated request and
response conversion. A read annotation alone does not grant access. Each host needs
its own trusted peer configuration and a way to load descriptors independently of
Action Service. Do not accept a model-supplied endpoint, method path or caller UID.
Keep a single tool name per operation and bind the selected route before dispatch.

Carry the full method path on both direct tool events and Action receipts. The
[renderer registry](../frontend/actions/presentation.ts) can select the same preview
for both. A direct event needs no synthetic Decision or receipt link. Keep group
lookup for historical records without a method pin. Rendering never selects authority.

## Rollout and checks

- Start with `ReadThread` and `ListThreads`. Deploy receiver grants before enabling
  either host. Test the same Identity through both hosts, including a foreign thread,
  revoked Connection, replaced Identity and swapped provenance. Disable Action Service
  and verify discovery and direct reads still work. Compare latency and stored payloads
  with the existing Action path.
- Keep explicit receipt requests, writes and other executors on their current paths.
  Before moving a write, require a target-level idempotency and reconciliation plan
  for both hosts. A submission key cannot resolve a lost downstream reply on its own.
- Roll out operator access separately. Test policy bypass attempts, argument changes,
  concurrent redemption, a lost reply and retrieval from a different Session of the
  same Identity. Decide the grant verification protocol and result retention window
  before enabling the first method.
