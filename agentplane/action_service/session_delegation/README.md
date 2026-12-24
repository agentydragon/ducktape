# Actions on existing Environments and Sessions

Agent workflow: [Session delegation](../docs/agents/session_delegation.md), available with
`agentplane guide /actions/session_delegation.md` and MCP `get_guide(path="/actions/session_delegation.md")`.

Each Action group has its own executor, input contract and binding.

| Action group   | Executor kind        | Implementation                               |
| -------------- | -------------------- | -------------------------------------------- |
| `environments` | `environments`       | [Environment Service](../environments/)      |
| `sessions`     | `session_dispatcher` | [Session Dispatcher](../session_dispatcher/) |
| `history`      | `history`            | [History Service](../history/)               |

[Shared execution code](../internal/serviceexec/) selects one authority for all calls in an
execution, holds the worker lease and classifies RPC failures. The Dispatcher executor also
checks the Environment and execution Identity when a command requires it.

For caller delegation, History uses `session_delegation_history`. Dispatcher Actions use
`session_delegation_dispatcher`. Environment RPCs use `environment_service` when configured and
otherwise share the delegated Dispatcher endpoint. Orchestration with a caller profile still needs both delegated peers.
During rollout the reader accepts `session_delegation` for the three known groups and resolves it
to the corresponding executor. Discovery reports `SESSION_DELEGATION` for those settings. Native
settings report `ENVIRONMENTS`, `SESSION_DISPATCHER` and `HISTORY` respectively. Both forms use
the same structured results. Update MCP Edge and the sampler before switching settings.

- `caller_identity` forwards the retained caller Identity name and UID with the durable Action request
  and execution UUIDs. Unprofiled Actions use the same path. Receivers check the live Identity and its
  own access. A missing, replaced or legacy ServiceAccount caller cannot use Identity delegation.
- `action_service` uses Actions' direct service SVID. Each receiver independently checks the grant for the RPC
  the selected Action calls. Admission still follows the caller's policies and can require an
  operator decision. A decision covers the submitted Action and its arguments.

Caller Identity discovery shows only Environments currently bound to that exact Identity. A direct
Actions inventory grant can expose a bounded page of the deployment's Environments. Both paths
return opaque continuation tokens that must be used with the same authority. Exact reads can answer
not found for an absent resource or one outside the selected authority's visibility.

For `sessions/create`, caller Identity needs `session_access.create` on the execution Identity
and `bind_session` on the Environment. Supply `execution_identity` with its exact name and UID
for cross-Identity creation. Omit it to create as the caller.
Service authority confirms the exact Environment and reads its named, live execution Identity from
PolicyService. Dispatcher rechecks the Environment and Identity at Session admission in both cases.
Input, interrupt, model and reasoning-effort commands go directly to Dispatcher by Session ID.
Caller Identity requires control of the Session's execution Identity. Cancellation
checks the command's Session and kind with Dispatcher before requesting cancellation.

Environment discovery lists native runtime choices. Obtain a central model name from the operator
when selecting `HARNESS_CENTRAL_SAMPLER`.

## Reviewed operations

Action group/action names remain the approved contract names. MCP Edge exposes each configured
direct tool as `<group>__<action>`:

| Action                             | Direct MCP tool                     |
| ---------------------------------- | ----------------------------------- |
| `environments/list`                | `environments__list`                |
| `environments/get`                 | `environments__get`                 |
| `environments/resume`              | `environments__resume`              |
| `sessions/create`                  | `sessions__create`                  |
| `sessions/submit_input`            | `sessions__submit_input`            |
| `sessions/cancel_input`            | `sessions__cancel_input`            |
| `sessions/get_session`             | `sessions__get_session`             |
| `sessions/list_sessions`           | `sessions__list_sessions`           |
| `sessions/get_dispatch`            | `sessions__get_dispatch`            |
| `sessions/interrupt_turn`          | `sessions__interrupt_turn`          |
| `sessions/change_model`            | `sessions__change_model`            |
| `sessions/change_reasoning_effort` | `sessions__change_reasoning_effort` |
| `history/get_session_summary`      | `history__get_session_summary`      |
| `history/read_session_events`      | `history__read_session_events`      |
| `history/list_session_turns`       | `history__list_session_turns`       |
| `history/read_turns`               | `history__read_turns`               |
| `history/wait_for_turn`            | `history__wait_for_turn`            |

The input schemas are the typed Go records in the [Environment](../environments/contract/inputs.go),
[Session Dispatcher](../session_dispatcher/contract/inputs.go) and
[History](../history/contract/inputs.go) contracts. Unknown fields are rejected.
Target references include namespace, name and immutable UID. Session and command IDs are
caller-minted UUIDs. Creation accepts one offered runtime configuration and optional setup script;
`additional_instructions` is an additive standing brief and does not start a turn. Submit the first
task separately with `sessions__submit_input`.

Every listed Action supports both execution modes where the deployment offers the corresponding
profile. Discover profile IDs and descriptions with `list_execution_profiles` and allowed IDs with
`get_action`. In generic MCP `request_action`, supply `execution_profile_id` beside `action` and
`arguments`. Auto-approval of a profiled Action requires a policy scoped to that exact profile ID.
A deployment can pin a direct MCP tool to one allowed profile with `direct_tool_profile_id`.

`environments__list` returns the owning Discovery page. Continue by passing its `next_page_token` as
`page_token` with the same authority. At cutover from the previous input schema, resubmit in-flight
reads with the same opaque cursor value under `page_token`. `environments__get` immediately refreshes
one exact incarnation.
It has no wait fields and never resumes a target. `environments__resume` sends
one explicit request using the exact target and opaque token from a fresh get; its result is
acceptance, not readiness. Environment Service enforces the selected authority and lifecycle policy.
`sessions__get_session` returns the Dispatcher's retained Session projection, and
`history__get_session_summary` returns History's summary of the same Session. Asking both is two
calls, and each fails on its own when that service does not have the Session.
`history__read_turns` returns `sessionclient.ReadTurns`' compact retained turns, cursor coverage,
gaps, continuation cursor and sanitized History error. Incomplete turns remain unfinished when a
read stops early. These cursors are continuation hints scoped to a Session and carry no authority.
`history__read_session_events` and `history__list_session_turns` take History's
`ReadSessionEventsRequest` and `ListSessionTurnsRequest` in ProtoJSON with proto field names, and
return its responses: selections, kinds and view filters are History's
([History Service](../../history_service/README.md#read-and-follow-one-session)).
`history__wait_for_turn` follows retained History until the first turn completion after its
`after_cursor`, the requested wait ends, or this Action’s remaining execution budget does. An
elapsed wait succeeds with the cursor reached so a later read can continue from there.

Create returns the minimal Dispatcher Session in a `session` result envelope; submit and cancel wrap
the owning Dispatcher’s ProtoJSON Dispatch receipt, and interrupt returns its typed ProtoJSON
response. Each read returns its owning RPC’s ProtoJSON response, and History’s turn
projection is the one shaped result in these groups. Protobuf enum strings keep their generated
domain names. All successful values are stored and returned by MCP Edge as structured JSON with
the same JSON text fallback.

## Authorization and recovery

Only policies already bound to the caller can auto-approve these Actions. Receivers enforce the
Identity or component grants for the selected authority.

Session creation and input submission retain caller-held Session/command UUIDs for backend idempotent
lookup. Cancellation verifies the authorized receipt's command ID, Session ID and input operation
before requesting queued cancellation. Resume refusals preserve structured eligibility or
wake-assessment details. An ambiguous resume reply becomes `execution_unknown`. Refresh the exact
target before issuing another explicit resume request.

Explicit resume uses `EnvironmentService.ResumeEnvironment`. Caller Identity resume is subject to
its `resumePolicy`, and direct resume requires the receiver’s operator grant. The Dispatcher evaluates
wake-on-send independently for submitted input.

## Acceptance

`//agentplane/mcp_edge/cmd:external_actions_integration_test` drives these Actions from an external
MCP client after real Connection consent, with no App process or Kubernetes API server.
`//agentplane/sampler:test_gateway_integration` drives them from a parent Session
through the CLI with scripted model calls.
