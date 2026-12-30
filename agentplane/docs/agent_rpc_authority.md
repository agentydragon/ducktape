# Agent RPCs under caller and operator authority

**Proposal.** Let MCP Edge and Central Sampler call annotated unary Agentplane RPCs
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
| An annotated RPC as itself      | Edge or Sampler → target                   | Target authorizes the Identity                                       |
| A durable caller-profile Action | Action Service → target                    | Same Identity check, with a receipt                                  |
| Action Service's own authority  | Existing `action_service` profile          | Action policy or operator, then target checks service credentials    |
| One use of operator access      | Proposed operator-approved Action → target | Explicit operator decision, then target verifies that specific grant |

A permission error ends the call. Neither client escalates, changes credentials or
submits an Action automatically. An agent can make a separate, visible request.

## Calling services as the agent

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
and its outage would still block direct calls.

A lost write reply has the same ambiguity on both paths: the target may have
committed before the host or Action worker lost contact. An Action receipt
proves submission, but only the target can reconcile that mutation. For example,
[Threads](../thread_service/internal/store/store.go) checks its mutation receipt
before checking for stale edits. Repeat the same request with its original key to
recover the revision. Without such a contract, report an unknown outcome and
avoid automatic retries. Dispatcher records the host and effective Identity for
direct calls, leaving the Action IDs empty.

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

Use full gRPC server reflection from the first integration. Extract a shared Go
library from [Action Service discovery](../action_service/cmd/main.go) and
[unary binding](../action_service/internal/serviceexec/binding.go). Each process
connects to its configured peers using its own service credentials. For each
configured service, fetch the descriptor set including imports, resolve the service,
and derive tools from annotated unary methods. Use those descriptors for input
schemas, validation, dynamic invocation and response conversion. No host needs a
compiled Threads client or a second list of methods for discovery.

Each host owns its connections and publishes an immutable snapshot per service.
Refresh services independently with deadlines. A broken peer must not block unrelated
tools. If reflection fails, mark that service unavailable for direct calls. Publish
a replacement only after validating the whole service. Reject stale calls if the
registered method, schema, effect or authority binding changed; do not reroute them.

Keep caller credentials and visibility decisions out of the shared snapshot. Reflection
describes methods; receiver grants and host exposure settings determine which routes
are available. Merge routes for the same operation into one tool, rejecting conflicting
method bindings. Never accept a model-supplied endpoint, method path or caller UID.

Carry the full method path on both direct tool events and Action receipts. The
[renderer registry](../frontend/actions/presentation.ts) can select the same preview
for both. A direct event needs no synthetic Decision or receipt link. Keep group
lookup for historical records without a method pin. Rendering never selects authority.

## Rollout and checks

Use the existing `action_group` and `action` annotations as the tool catalog for
configured services. Both hosts expose annotated unary methods. Effect controls the
read-only hint. The receiver checks the effective Identity on each request. Threads
therefore exposes post and edit alongside its reads, but not thread creation.

1. Extract reflection and dynamic invocation. Make Action Service the first consumer.
   Check parity against a live reflection server, including an imported message type.
2. Build the shared catalog and route selection. Test a changed descriptor, a
   conflicting binding and an unavailable peer.
3. In parallel, configure receiver grants and peer connections. Grant access to
   reflection (for example, [Threads reflection](../thread_service/cmd/main.go))
   separately from delegated calls. Test a foreign thread, revoked Connection,
   replaced Identity and swapped provenance.
4. Integrate Sampler alongside its existing Action watches.
5. Integrate Edge. Move the synchronous `ListActionGroups` call out of
   [HTTP request setup](../mcp_edge/internal/mcpserver/server.go).
6. Apply the Dispatcher migration and deploy every receiver and both hosts before
   enabling the new peer settings. Older Dispatcher replicas expect Action IDs on
   every delegated write and cannot read a direct writer's attribution. To disable
   direct calls, remove the host routes and grants while keeping support for
   reading those rows.
7. Enable annotated tools across services. Cold-start both hosts with Action Service
   down. Verify the same Identity can discover and invoke tools on Threads and a
   second independent service, then reconnect without duplicate tools. Compare
   latency and stored payloads with the existing Action path.

- Test a refused write with Action Service unavailable. Verify the host makes one
  target call and never submits an Action. Replay a successful Threads mutation with
  the same key and verify it returns the stored revision.
- Roll out operator access separately. Test policy bypass attempts, argument changes,
  concurrent redemption, a lost reply and retrieval from a different Session of the
  same Identity. Decide the grant verification protocol and result retention window
  before enabling the first method.
