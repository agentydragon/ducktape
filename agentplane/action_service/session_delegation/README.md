# Actions on existing Environments and Sessions

Agent workflow: [Session delegation](../docs/agents/session_delegation.md), available with
`agentplane actions guide session_delegation` and MCP `get_guide(name="session_delegation")`.

The `session_delegation` executor calls Environment Service, Session Dispatcher and History under
one authority per Action execution:

- `caller_identity` forwards the retained caller Identity name and UID with the durable Action request
  and execution UUIDs. Unprofiled Actions use the same path. Receivers check the live Identity and its
  own access. A missing, replaced or legacy ServiceAccount caller cannot use Identity delegation.
- `action_service` uses Actions' direct service SVID. Each receiver independently grants the exact
  RPCs required by enabled Actions. Admission still follows the caller's policies and can require an
  operator decision. A decision covers the submitted Action and its arguments.

Caller Identity discovery shows only Environments currently bound to that exact Identity. A direct
Actions inventory grant can expose a bounded page of the deployment's Environments. Both paths
return opaque continuation tokens that must be used with the same authority. Exact reads can answer
not found for an absent resource or one outside the selected authority's visibility.

For `sessions/create`, caller Identity must own the target Environment and hold `bind_session`.
Service authority confirms the exact Environment and reads its named, live execution Identity from
PolicyService. Dispatcher rechecks the Environment and Identity at Session admission in both cases.
Environment discovery lists native runtime choices. Obtain a central model name from the operator
when selecting `HARNESS_CENTRAL_SAMPLER`.

## Reviewed operations

Action group/action names remain the approved contract names. MCP Edge exposes each configured
direct tool as `<group>__<action>`:

| Action                             | Direct MCP tool                     | Current executor |
| ---------------------------------- | ----------------------------------- | ---------------- |
| `environments/list`                | `environments__list`                | Offered          |
| `environments/get`                 | `environments__get`                 | Offered          |
| `environments/resume`              | `environments__resume`              | Offered          |
| `sessions/create`                  | `sessions__create`                  | Offered          |
| `sessions/submit_input`            | `sessions__submit_input`            | Offered          |
| `sessions/observe_input`           | `sessions__observe_input`           | Offered          |
| `sessions/get`                     | `sessions__get`                     | Offered          |
| `sessions/read_turns`              | `sessions__read_turns`              | Offered          |
| `sessions/cancel_input`            | `sessions__cancel_input`            | Offered          |
| `sessions/interrupt_turn`          | `sessions__interrupt_turn`          | Offered          |
| `sessions/change_model`            | `sessions__change_model`            | Offered          |
| `sessions/change_reasoning_effort` | `sessions__change_reasoning_effort` | Offered          |

The schemas are defined by the typed Go input records in `contract/inputs.go`; unknown fields are
rejected. Target references include namespace, name and immutable UID. Session and command IDs are
caller-minted UUIDs. Creation accepts one offered runtime configuration and optional setup script;
`additional_instructions` is an additive standing brief and does not start a turn. Submit the first
task separately with `sessions__submit_input`.

Every listed Action supports both execution modes where the deployment offers the corresponding
profile. Discover profile IDs and descriptions with `list_execution_profiles` and allowed IDs with
`get_action`. In generic MCP `request_action`, supply `execution_profile_id` beside `action` and
`arguments`. Auto-approval of a profiled Action requires a policy scoped to that exact profile ID.

`environments__list` returns the owning Discovery page; `environments__get` immediately refreshes
one exact incarnation. It has no wait fields and never resumes a target. `environments__resume` sends
one explicit request using the exact target and opaque token from a fresh get; its result is
acceptance, not readiness. Environment Service enforces the selected authority and current lifecycle policy.
`sessions__get` returns `sessionclient.GetSession`'s independently sourced retained
Dispatcher Session and History summary. The Session part contains the Dispatcher's retained Session projection. The History part contains the
summary for that exact Session. Both sources serve these reads after the Environment is gone. Each source keeps
its observed, missing or unavailable state and sanitized error; an interrupted composite read adds
an aggregate `read_error` while preserving facts already read. `sessions__read_turns` returns
`sessionclient.ReadTurns`' compact retained turns, cursor coverage, gaps, continuation cursor and
sanitized History error. Incomplete turns remain unfinished when a read stops early. These cursors
are continuation hints scoped to a Session and carry no authority.

Create returns the minimal Dispatcher Session in a `session` result envelope; submit and cancel wrap
the owning Dispatcher’s ProtoJSON Dispatch receipt, and interrupt returns its typed ProtoJSON
response. Observation returns `sessionclient.ObserveInput`'s typed source
projections, retaining Dispatcher and History facts, gaps, resume token and sanitized source errors
separately. Protobuf enum strings keep their generated domain names. All successful values are
stored and returned by MCP Edge as structured JSON with the same JSON text fallback.

## Authorization and recovery

Only policies already bound to the caller can auto-approve these Actions. This adapter does not
change a PolicySet or caller binding. Receivers use their existing Identity and component grants for the selected authority.

Session creation and input submission retain caller-held Session/command UUIDs for backend idempotent
lookup. Cancellation reads the authorized Dispatch receipt and verifies its command ID, Session ID and input
operation before requesting queued cancellation. Reads may fail with a sanitized source error. Resume refusals preserve structured
eligibility or wake-assessment details. An ambiguous resume reply is `execution_unknown`, not a
refusal, and the Action worker never replays it. Refresh the target before making another explicit
resume request; do not replay earlier Session input.

Explicit resume uses `EnvironmentService.ResumeEnvironment`. Caller Identity resume is subject to
its `resumePolicy`, and direct resume requires the receiver’s operator grant. The Dispatcher evaluates
wake-on-send independently for submitted input.

## Acceptance

`//agentplane/system_tests/suites/mcp:test_delegation` drives these Actions from an external MCP
client through real Connection consent with the integration app scaled to zero;
`//agentplane/system_tests/suites/mcp:test_parent_delegation` drives them from a parent Session
through the CLI. Both prescribe the model's calls, so they do not show that an unaided agent finds
and uses the workflow.
