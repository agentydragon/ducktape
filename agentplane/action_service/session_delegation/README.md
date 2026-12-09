# Same-principal Session Actions

Agent workflow: [Session delegation](../docs/agents/session_delegation.md), available with
`agentplane actions guide session_delegation` and MCP `get_guide(name="session_delegation")`.

The `session_delegation` executor forwards the Identity incarnation retained with an Action request
to Environment Service, Session Dispatcher and History. These APIs enforce their normal caller-scoped
target and Session checks. Actions authenticates as its own service actor with its service SVID;
it carries the original Identity name and UID plus the durable Action request and execution
UUIDs in the shared delegation envelope. Tool arguments never select the caller. A missing or
replaced Identity fails closed. Legacy Action records attributed to ServiceAccounts remain intact for
receipt and audit reads, but execution refuses them without re-attribution or backend calls.

Environment discovery scopes an Identity to Sandboxes currently bound to it. The Dispatcher scopes
Session operations to the exact Identity recorded for the Session. `sessions/create` is
same-principal: the target Sandbox must run as the caller's own Identity, and the request names that
Identity (name and the UID recorded with the Action request) to the Dispatcher, which checks the live
incarnation and the caller's `bind_session` grant. Both native harnesses and `HARNESS_CENTRAL_SAMPLER`
are accepted when the central service is configured. Environment discovery currently lists native
runtime choices, so obtain a central model name from the operator. A Sandbox running as another Identity is refused,
even where the Dispatcher's grant would allow it; that needs a UID source for the other Identity
and its own review. Explicit Environment resume remains under its existing component/operator
authority boundary.

## Reviewed operations

Action group/action names remain the approved contract names. MCP Edge exposes each configured
direct tool as `<group>__<action>`:

| Action                             | Direct MCP tool            | Current executor |
| ---------------------------------- | -------------------------- | ---------------- |
| `environments/list`                | `environments__list`       | Offered          |
| `environments/get`                 | `environments__get`        | Offered          |
| `environments/resume`              | `environments__resume`     | Offered          |
| `sessions/create`                  | `sessions__create`         | Offered          |
| `sessions/submit_input`            | `sessions__submit_input`   | Offered          |
| `sessions/observe_input`           | `sessions__observe_input`  | Offered          |
| `sessions/get`                     | `sessions__get`            | Offered          |
| `sessions/read_turns`              | `sessions__read_turns`     | Offered          |
| `sessions/cancel_input`            | `sessions__cancel_input`   | Offered          |
| `sessions/interrupt_turn`          | `sessions__interrupt_turn` | Offered          |
| `sessions/change_model`            | Generic `request_action`   | Profile-aware    |
| `sessions/change_reasoning_effort` | Generic `request_action`   | Profile-aware    |

The schemas are defined by the typed Go input records in `contract/inputs.go`; unknown fields are
rejected. Target references include namespace, name and immutable UID. Session and command IDs are
caller-minted UUIDs. Creation accepts one offered runtime configuration and optional setup script;
`additional_instructions` is an additive standing brief and does not start a turn. Submit the first
task separately with `sessions__submit_input`.

`change_model` and `change_reasoning_effort` support caller and service modes. A deployment configures the allowed profiles. Discover their IDs and
descriptions with `list_execution_profiles`; `get_action` lists the profile IDs accepted by each
Action. A generic MCP `request_action` puts the selected `execution_profile_id` beside `action` and
`arguments`, not inside Action arguments. `caller_identity` uses the caller's normal Dispatcher
authorization. `action_service` uses the Action Service's principal after confirming the exact
Environment UID. Either mode needs a matching profile-scoped policy rule for auto-approval. These two multi-profile Actions are not
registered as direct tools while direct-tool profile selection remains undecided.

`environments__list` returns the owning Discovery page; `environments__get` immediately refreshes
one exact incarnation. It has no wait fields and never resumes a target. `environments__resume` sends
one explicit request using the exact target and opaque token from a fresh get; its result is
acceptance, not readiness. The receiving backend enforces the effective Identity's current policy.
`sessions__get` returns `sessionclient.GetSession`'s independently sourced retained
Dispatcher Session and History summary. The Session part is the minimal authorized projection; it
omits the creation spec and instructions and does not look up a live environment. Each source keeps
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
change a PolicySet or caller binding. The receiving services verify the effective Identity UID and
resource authority; neither Action approval nor this delegation path creates or changes Identity
grants.

Session creation and input submission retain caller-held Session/command UUIDs for backend idempotent
lookup. Cancellation first reads the caller-authorized Dispatch receipt, checks that its command,
Session and operation match, then asks Dispatcher to cancel it; a target UID is not needed for this
queued-only lookup. Reads may fail with a sanitized source error. Resume refusals preserve structured
eligibility or wake-assessment details. An ambiguous resume reply is `execution_unknown`, not a
refusal, and the Action worker never replays it. Refresh the target before making another explicit
resume request; do not replay earlier Session input.

This adapter only reuses existing environments and creates no target or caller grant. Explicit
resume is a reviewed request checked by `EnvironmentService.ResumeEnvironment` against the caller's
existing `resumePolicy`; it adds no caller authority. Submitted input remains governed separately by
the backend's wake-on-send policy.

## Acceptance

`//agentplane/system_tests/suites/mcp:test_delegation` drives these Actions from an external MCP
client through real Connection consent with the integration app scaled to zero;
`//agentplane/system_tests/suites/mcp:test_parent_delegation` drives them from a parent Session
through the CLI. Both prescribe the model's calls, so they do not show that an unaided agent finds
and uses the workflow.
