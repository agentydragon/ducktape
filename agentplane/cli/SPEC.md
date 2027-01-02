# Agent CLI

`agentplane` ([`cli/`](./)) is a Go command an agent runs from its shell to call the generated
Action Service, Session Dispatcher, Environment Discovery/Lifecycle, History Service
and Egress rules gRPC APIs. It adds no authority or state and no backend logic. What it takes off each agent
is the part `curl` leaves to every model turn: JSON quoting, idempotency keys, long
waits, and exit status. `agentplane --help` is what an
agent reads first; each command's `--help` says what it wraps and the exit codes that matter.
For the end-to-end child Session workflow, read the Actions
[Session delegation guide](../action_service/docs/agents/session_delegation.md) with
`agentplane guide /actions/session_delegation.md` or MCP `docs__GetGuide(path="/actions/session_delegation.md")`.

The CLI overlaps `curl` and the Action Service's MCP tools on purpose. All three reach one backend
authority (the Environment's bound Identity, authenticated by its workload SVID) and differ in what the caller has to write.
The Actions and Session Dispatcher protos are the references for the generated gRPC clients. The
guides describe workflows; live service APIs determine available operations and schemas. The older
hand-written Actions route reference is removed when this API ships. MCP serves clients that only speak MCP
([principles](../docs/principles.md#agent-facing-affordances-are-scriptable-apis)); the CLI serves an agent scripting
from its shell. None owns state the others lack. It is the CLI of the
[approved transport direction](../docs/runner_delivery_and_harness_design.md#api-transports-and-agent-workflows):
the facades keep these commands' contract, and a service that moves behind one updates the CLI atomically.

## Commands

One command group per service, each configured and failing independently: `agentplane actions` needs
only the Action Service, `environments` calls `EnvironmentService` on Environments, `session-dispatcher`
uses the Session Dispatcher, `history` uses History, `notifications`
uses the Session Dispatcher, and `egress` only the Egress rules API.
Session commands operate on an existing Environment; they do not create an environment. A command whose
configuration is absent exits `2` naming the missing
variables and leaves the others usable. Output, configuration, errors and exit codes are shared by every
group, so another service joins as one more group under them.

| Command                                                                                                                                                                                                               | Request and output                                                          |
| --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| `rpc SERVICE [METHOD [REQUEST]]`                                                                                                                                                                                      | Discover or invoke a unary RPC; calls print the full response               |
| `actions list [GROUP]`                                                                                                                                                                                                | ListActionGroups, flattened to one Action per line of ProtoJSON             |
| `guide [PATH]`                                                                                                                                                                                                        | GetGuide; omit the path for `/index.md`.                                    |
| `actions submit GROUP/ACTION --title TEXT [--description TEXT] [--arguments JSON\|@FILE\|-] [--key KEY] [--wait [--until decision\|terminal]]`                                                                        | `SubmitActionRequest`, then optional watch                                  |
| `actions get {ID \| --key KEY}`                                                                                                                                                                                       | `GetActionRequest` or `QueryActionRequests` by key                          |
| `actions result {ID \| --key KEY}`                                                                                                                                                                                    | watch to terminal, then the stored result                                   |
| `actions wait {ID \| --key KEY} [--until decision\|terminal]`                                                                                                                                                         | `GetActionRequest` and `WatchActionRequest`                                 |
| `actions requests [--state STATE]...`                                                                                                                                                                                 | `QueryActionRequests`, paged                                                |
| `actions events ID [--after SEQUENCE]`                                                                                                                                                                                | `ListActionRequestEvents`, paged                                            |
| `actions cancel ID`                                                                                                                                                                                                   | `CancelActionRequest`                                                       |
| `session-dispatcher create SESSION_UUID [--environment NAME \| --environment-uid ENVIRONMENT_UID] --spec JSON\|@FILE\|- --identity-uid IDENTITY_UID [--setup-script TEXT\|@FILE\|-] [--additional-instructions TEXT]` | `SessionDispatcherService.CreateSession` and optional Environment discovery |
| `environments get {NAME \| --uid UID}`                                                                                                                                                                                | `EnvironmentService.GetEnvironmentByName` or `GetEnvironment`               |
| `environments resume UID --resume-token TOKEN`                                                                                                                                                                        | `EnvironmentService.ResumeEnvironment`                                      |
| `environments wait UID [--timeout SECONDS]`                                                                                                                                                                           | `EnvironmentService.WatchEnvironment`; print the last response, if any.     |
| `notifications subscribe session SESSION_ID --event EVENT [--event EVENT]... [--lifetime-days N] [--key KEY] [--session INBOX_SESSION_ID]`                                                                            | `SessionDispatcherService.CreateSubscription`                               |
| `notifications subscribe github pr OWNER/REPO#NUMBER [--feedback] [--conflicts] [--lifecycle] [--checks] [--event NAME[:ACTION[,ACTION]]]... [--lifetime-days N] [--key KEY] [--session ID]`                          | `SessionDispatcherService.CreateSubscription`                               |
| `notifications subscribe github branch OWNER/REPO NAME [--head] [--checks] [--event NAME[:ACTION[,ACTION]]]... [--lifetime-days N] [--key KEY] [--session ID]`                                                        | `SessionDispatcherService.CreateSubscription`                               |
| `notifications subscribe github commit OWNER/REPO SHA [--checks] [--event NAME[:ACTION[,ACTION]]]... [--lifetime-days N] [--key KEY] [--session ID]`                                                                  | `SessionDispatcherService.CreateSubscription`                               |
| `notifications subscribe create --request-file FILE\|-`                                                                                                                                                               | `SessionDispatcherService.CreateSubscription` from protobuf JSON            |
| `notifications subscriptions`                                                                                                                                                                                         | `SessionDispatcherService.ListSubscriptions`, one subscription per line     |
| `notifications subscription ID`                                                                                                                                                                                       | `SessionDispatcherService.GetSubscription`                                  |
| `notifications renew ID [--lifetime-days N]`                                                                                                                                                                          | `GetSubscription`, then `RenewSubscription` with its version                |
| `notifications cancel ID`                                                                                                                                                                                             | `SessionDispatcherService.CancelSubscription`                               |
| `notifications send SESSION_ID {--body TEXT \| --body-file FILE\|-} [--from-session ID] [--key KEY]`                                                                                                                  | `SessionDispatcherService.AppendMailboxMessage`                             |
| `egress rules`                                                                                                                                                                                                        | `EgressRulesService.GetRules`                                               |

Every command takes `--timeout`. CLI lists that fetch pages also take `--limit` and `--after`.

`environments` calls the `EnvironmentService` entry of `AGENTPLANE_RPC_SERVICES`.
`get NAME` discovers an Environment visible to the caller and shows its UID. Use `get --uid UID`
to refresh that exact Environment. Both forms report current readiness and resume eligibility. Use the fresh descriptor's
`resume_eligibility`, `wake_generation`, and opaque `resume_token` when calling
`resume UID --resume-token TOKEN`. The token
checks the observed generation, and the backend independently checks current caller policy.
`REQUESTED` means desired running state was accepted, not
readiness. Follow with another `get` to refresh observed readiness before issuing new work. The CLI
does not retry a resume mutation; an uncertain reply exits `14` (`execution_unknown`) so the caller
can refresh the exact target and use only a fresh descriptor's token for another explicit request.
It never replays earlier input or exec.

`environments wait UID` stops on `observed_state.readiness.state = READINESS_STATE_READY`.
It writes the last watch response as ProtoJSON. A deadline, missing target, or watch failure exits
nonzero; if no response arrived, stdout stays empty. With `--timeout 0` it checks only the snapshot.

RPC discovery prints standard [protobuf descriptors](https://github.com/protocolbuffers/protobuf/blob/main/src/google/protobuf/descriptor.proto)
in ProtoJSON. `agentplane rpc sessions | jq -r '.method[].name'` lists methods from the
`ServiceDescriptorProto`. Add a method for its `method` (`MethodDescriptorProto`), `input`
and `output` (both `DescriptorProto`). For example,
`agentplane rpc sessions GetDispatch | jq '.input.field[].jsonName'` shows request keys.

Follow a field's `typeName` with `agentplane rpc SERVICE --type FULL_NAME` to print the referenced
message or enum descriptor, e.g. `agentplane rpc sessions --type .agentplane.proto.SessionSpec`.
Supply a ProtoJSON request (inline, `@FILE` or `-` for stdin) to invoke a unary method.
Use `{}` for an empty request. Calls return the full ProtoJSON response.
For example, `agentplane rpc sessions GetDispatch '{"commandId":"ID"}'` returns a receipt
under `.dispatch`. Use `CancelDispatch` with the same request to cancel a queued command.
Reflection and invocation share a deadline and the configured endpoint credentials. The server
authorizes each call separately. `SERVICE` is a name in `AGENTPLANE_RPC_SERVICES`. Managed Environments list
`actions`, `sessions`, `environments`, `history`, `policy`, `egress_rules` and `egress_admin` (the caller's own
egress decisions and proxy health); the names match the MCP tool prefixes. Threads has no Environment route.

Environment images also carry [`grpcurl`](https://github.com/fullstorydev/grpcurl), which calls streaming
methods too and describes services as proto text. Give it the host and port of the service's configured URL,
`-plaintext` for an `http` URL, and the full service name in the reflection header the sidecar routes by:
`grpcurl -plaintext -reflect-header 'agentplane-reflection-service: agentplane.egress.EgressRulesService' HOST:PORT describe agentplane.egress.EgressRulesService`.
Add `-d '{}'` and `SERVICE/METHOD` to call a method, or `-msg-template` to `describe` a request message
as a template. Set `-max-time`; grpcurl has no default deadline. It exits 64 plus the gRPC status code. A
refused proxy CONNECT shows only as a dial timeout, and a service the sidecar does not route as "server does
not support the reflection API".

Dispatcher mutations require caller-supplied IDs; the CLI does not mint or replace them and gRPC retries
are disabled. `SESSION_ID` is the idempotency key for `create`; `COMMAND_ID` is the caller's key for
`rpc sessions SubmitInput` and `rpc sessions InterruptTurn`. After an unknown create outcome, use `rpc sessions GetSession`
with the same ID. After an unknown input outcome, use `rpc sessions GetDispatch` with the same
command ID.

`create` requires `--identity-uid UID` and a placement kind in `--spec`. To create a Sampler Session
without an Environment, use `{"placement":{"centralSamplerV1":{}}}` and omit Environment flags,
`cwd` and `--setup-script`. The CLI calls only the Dispatcher.

For an Environment-hosted placement, use a spec such as
`{"placement":{"environmentHosted":{"harness":"HARNESS_CODEX"}}}`. Supply the rest of the spec for
the selected harness and model. Pin the Environment with `--environment-uid UID` or its UID in the spec.
With both UIDs the CLI calls only the Dispatcher. For discovery, use `--environment NAME` without a
Environment UID. The CLI checks the returned name and any reported acting Identity UID before
submitting just the UIDs. It reports the discovered UID even on a Dispatcher refusal.

Use a Dispatcher and Sampler that accept the Environment-free placement before rolling out this CLI.
The Dispatcher checks the supplied UIDs under the caller's authority. JSON output preserves the returned
placement and Identity labels. After reconciling an uncertain reply, retry with the original placement,
Identity UID and Session ID. Repeating
discovery by name could select a replacement Environment.
Send model input separately. For Session reads and turn waits, use
`agentplane guide /actions/session_delegation.md`.

`sessions__GetDispatch` reads the current receipt for one command ID. A missing receipt does not prove
the command was never accepted or delivered. Retained conversation answers separately through `history__ListSessionTurns` and
`history__ReadSessionEvents`.

The `history` commands expose the backend's typed summary and retained event page directly. Managed
workloads call the local gRPC route, which authenticates with the workload SPIFFE certificate; History
checks the exact Identity incarnation. Event pages include removed ranges and settlements, so callers
must account for coverage rather than assuming the entries are complete.

`agentplane rpc sessions ListSessions '{"limit":50}'` discovers current Dispatcher Session records, including waiting and failed
materialization with no History yet. It requires only the Sessions URL and never contacts an
environment. Results use retained owner authorization; the configured service-caller read scope
also applies. `--limit` is 1-100 (default 50), and `--after` accepts the returned continuation token.
The response is one page object with `sessions`
and `nextPageToken`. Ordering is ascending Session UUID, with current reads rather than a frozen
snapshot. Deleted Session records remain absent even if History is retained. This does not discover
environment-free central Sessions.

Dispatcher lists only Session records visible to the caller; History separately scopes retained reads
to its recorded Identity. Environment discovery lists current Environments bound to the calling Identity.
Follow the continuation returned by each service. An empty list or `NOT_FOUND` can mean a target falls
outside that view. For a task requiring broader access, use `agentplane rpc actions GetAction '{"groupKey":"GROUP","actionKey":"ACTION"}'` to
find the caller profile for named approval and `agentplane guide /actions/session_delegation.md` for the read workflow.

Left out on purpose:

- **Following an Action by subscription,** and operator and cluster-internal routes. The CLI never calls
  operator services such as `OperatorActionService` or `ConnectionService`, or the egress `/decisions` read side.
- **Selecting rules by host, method or path.** `egress rules` prints the caller's view and `jq` selects
  from it; the matching semantics belong to the proxy, so a CLI-side matcher would be a second copy to
  drift.
- **Client-side argument validation.** `submit` sends `--arguments` as given (it must be JSON); the
  service validates against the current schema, so there is one validator to drift. Argument values are
  JSON because the Action's schema is JSON; there is no `key=value` form whose typing a caller would
  have to guess.

`actions requests --state` takes an exact `ActionState` enum name, such as `ACTION_STATE_SUCCEEDED`.

## Output

The `agentplane` CLI prints API responses as ProtoJSON, as the protos define them, and never reshapes
them (Rai, 2027-01-02). Preserve the full response, including wrappers and pagination fields.
The command descriptions record current behavior, including existing departures from this rule.

- **API output** is compact ProtoJSON: one value for a unary command and one value per line for a
  CLI list, in the service's order. `rpc sessions ListSessions '{"limit":50}'` returns the page object, including `nextPageToken`, so scripts can resume.
  `jq` reads either form, and `jq -s` collects line-oriented lists. Action and Session
  commands print canonical ProtoJSON from the generated gRPC messages: protobuf field names are lowerCamelCase,
  enum values keep their protobuf names, and 64-bit integers such as `version` are strings. For example,
  ActionRequest fields `idempotency_key`, `created_at` and `updated_at` become `idempotencyKey`,
  `createdAt` and `updatedAt`; nested `decided_at`, `started_at`, `completed_at` and `reconciled_at`
  become `decidedAt`, `startedAt`, `completedAt` and `reconciledAt`. The Environment commands keep
  the original protobuf field names, such as `environment_uid` in the resume response.
  Dispatcher `Session` JSON is the minimal authorized projection: Session ID, placement, timestamps
  and nested `SessionStatus` with materialization, reason, delivery blocker and wake assessment where
  present ([contract](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-resource)). It contains neither
  the full `SessionSpec` nor instructions. Dispatch JSON retains its
  delivery state, reason and timestamps where present. History commands print the generated History
  responses as ProtoJSON. Composite Session Action results follow the Action result contract.

- `notifications` and `egress` commands emit ProtoJSON. A subscription RPC response wraps each answer in
  a named field (`{"subscription": {...}}`, `{"subscriptions": [...]}`); the `notifications` commands
  generally print that field's value. Reflected RPCs always print the whole response.
- `rpc sessions ReadMailbox` returns `mailbox` and up to 100 `entries` after the exclusive `afterCursor`.
  Use `rpc sessions AcknowledgeMailbox` with `throughCursor` only after processing the entire prefix.
- **`rpc actions ListActionGroups '{}'` is large:** the service returns every Action's full description and input
  schema inline. `actions list` prints the same Actions one per line. With an explicit group,
  an unavailable group exits 3, an unknown group exits 5 and an available empty group exits 0.
- **`guide`** prints the full `GetGuideResponse` as ProtoJSON. Use `jq -r .markdown` to print only the document.
- **Never TTY-dependent.** An agent's shell may or may not allocate a terminal, so output mode, color,
  paging and prompting do not depend on one. The CLI never prompts.
- **stdout carries the answer, stderr the diagnostics.** After an error (exit `1`-`5` or `15`) stdout is
  empty, except for `wait`, `result` and `submit --wait` ending in exit `3` ([Waiting](#waiting)). The
  outcome exits (`10`-`14`, `16`, `17`) print what the command answered: the receipt, Action result,
  or cancellation result.
- **`get`** prints the receipt and exits `0` whatever its state. **`submit`** without `--wait` prints
  the receipt and exits `0` once the request is recorded, whatever its state.
- **`result`** prints the stored `execution.result` when the Action succeeded: the tool's own answer
  for an MCP group (a `CallToolResult`) and the executor's JSON for a service group. For any other state it
  prints the receipt, so the reason (a Decision note, `execution.error`) is visible.
- **Timestamps** are RFC 3339 UTC, as the services emit them.

## Configuration and credentials

The CLI reads its service configuration from environment variables. `AGENTPLANE_RPC_SERVICES` lists the services,
each under the name `agentplane rpc` takes; a typed command calls the one entry serving its proto service. Commands
that discover an Environment, including Session creation by Environment name, use the EnvironmentService entry. Actions,
Sessions (including the `notifications` commands), Environments and Egress use generated gRPC over HTTP/2.

| Variable                                                                 | Value                                                                                                                                                                                                                                                                                                                                                             |
| ------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `AGENTPLANE_RPC_SERVICES`                                                | ProtoJSON of [`RpcServices`](config.proto): `{"services":[{"name":"sessions","service":"agentplane.runner_gateway.dispatcher.SessionDispatcherService","url":"http://HOST:PORT"}]}`. Each `url` is a gRPC service origin (`http` or `https`; defaults to port 80 or 443), with no credentials, path, query or fragment. Fields the CLI does not know are ignored. |
| `AGENTPLANE_<NAME>_CREDENTIAL`, such as `AGENTPLANE_SESSIONS_CREDENTIAL` | optional inert placeholder for the egress proxy or direct sidecar route, sent to the entry `NAME` names                                                                                                                                                                                                                                                           |
| `AGENTPLANE_SESSION_ID`                                                  | this Session's public ID for `subscribe` and the default `fromSession` label on `send`                                                                                                                                                                                                                                                                            |

Managed Pod and VM environments supply service URLs through their shared CLI environment and omit
service bearer credentials on workload SVID routes. When a credential is configured, the CLI sends it
as bearer Authorization metadata for the service or forwarder to authenticate. Custom environments may
configure one when required; the CLI itself never projects a token or adds a route. Direct History reads need the History URL and backend authority; the Action-backed delegation tools
use the Action Service's configured peers instead.

New native and central Sessions receive their public ID as `AGENTPLANE_SESSION_ID`. Older central
Sessions retain the prompt frozen when they were opened; it may still show a Sandbox-shaped
destination and refer to `AGENTPLANE_DESTINATION`. The CLI has no compatibility reader for that
variable. Pass `--session ID` to notification subscription commands in such a Session, or open a new
Session to receive the current prompt and environment. Stored prompts and History are not rewritten.

The Action and Session gRPC clients use `HTTPS_PROXY` for proxy resolution even when their configured service URL is
`http`; they open an HTTP CONNECT tunnel, carrying h2c to the egress proxy. `NO_PROXY` excludes targets
from proxying. Egress rules use a local sidecar gRPC route, bypassing the forward proxy. `subscribe` also accepts `--session ID`, which wins over the metadata variable.
Only that Session ID is sent to the subscription API; the service resolves its exact native placement.
The CLI reads a raw Session ID; it has no Environment identity or destination envelope.

Credential scope:

- A configured placeholder is sent as `authorization: Bearer <placeholder>` gRPC metadata on each
  RPC. Environment SVID routes need no bearer. The CLI never
  prints the value and has no flag to supply another credential, bypass the proxy, or skip certificate
  verification.
- First-party service calls use the Environment's bound Identity via its workload SVID
  ([workload authentication](../docs/workload_authentication.md)). `rpc actions GetActionPolicy '{}'` reports that Identity.
  A separately granted Kubernetes credential lets the egress proxy impersonate its named
  ServiceAccount for Kubernetes API calls.
- A destination and Session ID address an inbox. They are not credentials.
- Variable names avoid `TOKEN`, `KEY` and `SECRET`, which a harness that filters credential-looking
  names might drop.

## Errors and exit codes

Action, Session and Egress RPC failures use the returned gRPC status code and message.
The proxy and sidecar use a single JSON `X-Agentplane-Egress` header on HTTP refusals
([egress spec](../egress/SPEC.md)). Error envelopes use the same
gRPC status vocabulary. They appear
as one line of JSON on stderr:

```json
{
  "error": {
    "code": "NOT_FOUND",
    "message": "action request not found",
    "source": "grpc",
    "retry_after_seconds": null
  }
}
```

`source` is `grpc` for gRPC failures, whose status and message may originate in the service or
its transport, or `client` for CLI errors. Direct HTTP callers can decode the diagnostic header
as JSON. grpc-go can embed a CONNECT refusal, including headers and body, in its transport error
message. The CLI preserves that message. Missing routes and `UNAUTHENTICATED` failures direct users to
`/platform/rpc_troubleshooting.md` and list configured service names. `PERMISSION_DENIED` preserves
the policy refusal without route hints. Both kinds of refusal redact any echoed bearer values. `retry_after_seconds` is the
`google.rpc.RetryInfo` delay.
`NOT_FOUND` exits `5`; `ALREADY_EXISTS` and `ABORTED` exit `4`; `RESOURCE_EXHAUSTED`,
`UNAVAILABLE` and `DEADLINE_EXCEEDED` exit `3`; other service errors exit `1`.

Exit codes say what the caller should do next. `0` and `128 + signal` follow shell convention; no code
is `126` or `127`.

**Exit status is the platform's answer, never a payload's.** It reports whether the platform did what was
asked, from the service's own state (for an Action, its `state`). The CLI never reads what a service
passes through to decide it: an Action's `execution.result`, a notification's payload, the contents of an
egress rule. An Environment script that exits `3` is a `succeeded` Action whose `execution.result.exit` holds
the `3`, so `submit --wait` exits `0`; an MCP tool's `isError: true` is the same. A number the CLI
returns is never a script's, even when they coincide. A caller that needs the payload's verdict reads it,
and the CLI has no wiring specific to one kind of Action:

```bash
agentplane actions submit GROUP/ACTION --title TEXT --arguments @args.json --wait |
  jq -e '.execution.result.exit.exit_code == 0'
```

Propagating a payload verdict would be a new code after `17`, without renumbering.

Codes below `11` are shared by every group and never change meaning:

| Exit | Meaning                                                                                                  | Next step                                              |
| ---- | -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| `0`  | Success. For `wait`, `result` and `submit --wait`: the awaited condition holds and the Action succeeded. | Proceed.                                               |
| `1`  | Refused or invalid, or an unclassified CLI error.                                                        | Report; do not retry unchanged.                        |
| `2`  | Usage or configuration error, found before any request.                                                  | Fix the command or environment.                        |
| `3`  | Transient: unreachable, deadline, rate limit, draining.                                                  | Retry a read; reconcile a write by its caller-held ID. |
| `4`  | Conflict: a repeated idempotency key, a stale subscription `version`, or a cancelled key.                | Read the existing object.                              |
| `5`  | Not found, or not owned by this account.                                                                 |                                                        |
| `10` | Deadline reached before the condition. The current receipt is on stdout.                                 | Keep waiting, or subscribe.                            |

A group defines outcome codes only for answers the caller must branch on, from `11` up. They are
allocated once and never reused, so a script's `case` on an exit status means the same thing whichever
group it called. `notifications` and `egress` define none. The `actions` outcomes:

| Exit | Meaning                                             | Next step                              |
| ---- | --------------------------------------------------- | -------------------------------------- |
| `11` | Denied.                                             | Report the Decision note.              |
| `12` | Failed without a result.                            | Report `execution.error`.              |
| `13` | Cancelled.                                          |                                        |
| `14` | `execution_unknown`.                                | Check the effects; never replay.       |
| `16` | `cancel`: `too_late`; dispatch was already claimed. | Follow the original to its outcome.    |
| `17` | `cancel`: `already_finished`.                       | Read the original; do not repeat work. |

`cancel` exits `0` only for `cancelled` and `already_cancelled`: exit `0` is the condition under which
the [recovery guide](../action_service/docs/agents/recovery.md) allows an independent alternative.

## Submitting

`--key` is optional. Absent, the CLI generates a random UUID and writes it to stderr before sending the
`POST` as `{"idempotency_key": "KEY"}`, so a killed process
leaves it in the captured stderr; the receipt on stdout carries it too. A repeated key is refused, so the
key is the handle on a request whose response is lost: use the printed key with `get --key`
to investigate before considering another submission. The CLI never sends a second `POST`
for a key.

- `ALREADY_EXISTS` on `SubmitActionRequest` exits `4`. Use `get --key` to inspect the existing request.
- A failed submission returns its error without looking up the key or retrying. The caller can
  use `get --key` to investigate; an absent request is not proof it will never arrive. The CLI does
  not resubmit.
- `--wait` submits once, then watches the returned receipt ID under the same command deadline. A receipt
  that already satisfies the condition is not watched again.

`notifications subscribe` derives its idempotency key from the canonical source (the events in sorted
order), so repeating the command returns the same subscription; `--key` overrides it. The service
returns a **cancelled** subscription when a cancelled key is reused, so `subscribe` exits `4` when the
response is cancelled and says to pass a new `--key`. A changed `--lifetime-days` under the same key is a
`409` (exit `4`); `renew` changes the lifetime. `--event` replaces the subject's default events rather
than adding to them when used alone. When an interest flag is also selected, `--event` adds its filter to
that selected group.

`notifications subscribe session` follows one exact Session. The positional ID is the target.
`--session` chooses the receiving inbox and defaults to `AGENTPLANE_SESSION_ID`. The key defaults
to `session:SESSION_ID`. Pass one or more `--event` flags with exact `SessionEventName` values:
`SESSION_EVENT_NAME_TURN_STARTED`, `SESSION_EVENT_NAME_TURN_ENDED`, `SESSION_EVENT_NAME_CLOSED`,
`SESSION_EVENT_NAME_FAILED` or `SESSION_EVENT_NAME_STATUS_CHANGED`. Order and repeats do not change
a subscription. Use a different key
to follow the same Session with different interests. See [Session status subscriptions](../controlplane/session_dispatcher/README.md#session-status-subscriptions)
for permissions and the coalesced snapshot contract.

The GitHub `pr` command keeps the service defaults when no interest flag is given. `--feedback`,
`--conflicts`, `--lifecycle` and `--checks` select composable event groups. `--checks` selects an
unfiltered `check_run` and `status`, including in-progress check runs and the service's current-fact
repair. `--event` alone replaces defaults. Alongside an interest flag, it adds its filter to the selected
groups. The `branch` command explicitly selects `push`, `create` and `delete` by default. `--head`
selects those same ref events, and `--checks` adds CI events. With only `--checks`, it selects CI without
ref events. Branch and commit CI selections follow webhook activity and do not enable periodic CI repair.
A bare `commit` command keeps the service defaults. `--checks` explicitly selects check runs and statuses.
`--event` works on all three commands and replaces defaults when used alone. It takes an exact
`GitHubEventName`, optionally followed by webhook actions, e.g.
`--event GITHUB_EVENT_NAME_ISSUE_COMMENT:created`.

`notifications send` generates a random key when `--key` is absent and writes it to stderr before the
`POST`, as `submit` does. The service answers an identical retry under the key with the message it already
accepted, so a send that failed or lost its response is retried with `--key KEY` and the same text; the key
with other text is `409` (exit `4`). A message is not a subscription: identical text sent twice is two
messages, so the key is not derived from it. `--from-session` defaults to `AGENTPLANE_SESSION_ID` and
is omitted without it.

## Waiting

`wait` blocks until the receipt satisfies a condition. The conditions are the service's own
(`WatchUntil` in the Action proto):
`decision` holds once the state is not `decision_pending`; `terminal` (the default) once it is
`succeeded`, `failed`, `denied`, `cancelled` or `execution_unknown`. `result` waits for `terminal`.

- The total budget is `--timeout` (seconds as `30` or `2.5`, or a duration such as `30s`), default 30 s.
  It is the deadline on each unary RPC and the whole `WatchActionRequest` stream. `--timeout 0` sets no
  deadline; a waiting command then reads once. An agent's shell tool call has its own time limit, so
  longer waits belong to a notification subscription
  ([subscription guide](../subscriptions/docs/agents/subscriptions.md)); the CLI's job is the
  short wait.
- `wait` reads the receipt at once, then opens `WatchActionRequest`; the stream sends the current receipt
  immediately and subsequent committed changes until the condition holds. A deadline ends the stream
  with the latest receipt on stdout and exit `10`. The receipt is current state, not an event; opening
  the watch starts from the current state, so a change between the read and watch is not lost.
- A failed attempt that is transient (exit `3`) backs off and reconnects within the remaining budget;
  any other failure ends the wait. If the service stays unreachable, exit `3` carries the last receipt
  read on stdout. A receipt in a state the CLI does not know is exit `1`.
- Waiting is event-driven on the server, never a polling loop in the CLI. `wait --key` first resolves
  the ID with `QueryActionRequests`.

## Pagination, streams and interruption

| Command                    | Server paging                                    | CLI                               |
| -------------------------- | ------------------------------------------------ | --------------------------------- |
| `groups`, `list`, `policy` | none; the catalog is bounded                     | prints all                        |
| `requests`                 | `after_id` and `limit`, at most 128 a page       | follows pages; `--after ID`       |
| `events`                   | `after_sequence` and `limit`, at most 128 a page | follows pages; `--after SEQUENCE` |
| `subscriptions`            | `afterId`, 128 a page                            | follows pages; `--after ID`       |

`rpc sessions ListSessions '{"limit":50}'` reads one page of up to 100 Sessions; use its opaque
`nextPageToken` with `pageToken`. The lists in the table follow server pages until `--limit` items (default 50; `0` is unlimited). To resume, pass the
last printed item's `id`, `sequence`, or subscription `version` to `--after`. A list prints only once complete, so a failure on a later page leaves stdout empty.

`actions wait`, `result` and `submit --wait` use the generated gRPC server stream. The CLI emits the latest
receipt as ProtoJSON; it reconnects a transiently failed stream from the request ID and does not replay
mutations. `events` has no `--follow` because the service has no push source for it.

`SIGINT` and `SIGTERM` end the local command and exit `128 + signal`; they do not issue a remote cancel,
and a mutation's outcome may be unknown. Use the command's caller-held ID to inspect the result where a
read operation exists before deciding what to do next. `rpc sessions GetDispatch` also reads interrupt
receipts. `actions cancel` and
`notifications cancel` are explicit operations, and neither implies the other.

## What the CLI relies on in the Action Service

The generated client calls `ActionService.GetActionRequest` for one receipt,
`ActionService.QueryActionRequests` for key lookup and pages, and `ActionService.WatchActionRequest` for
waiting. The watch starts with the current receipt, emits changes until `WatchUntil` holds, and ends
when the client deadline expires. A failed watch can be reopened by request ID without missing a state
change. The CLI uses the generated gRPC API
([Action Service spec](../action_service/SPEC.md), [proto](../action_service/api/action_service.proto)).

At the Go service cutover, refresh the runner image/CLI in every existing Environment before it resumes.
Older CLI binaries call the removed HTTP receipt wait parameters and emit the legacy JSON field and enum
names; the generated client and this ProtoJSON shape ship together with the Go service.

## Rejected alternatives

- **Exit `0` whenever an answer arrives, with an opt-in failure flag** (the shape of
  `gh run watch --exit-status`). Approval is not execution success, and `execution_unknown` is not
  permission to retry, yet `agentplane actions wait ID && deploy` would proceed on a denied or unknown
  Action. Stdout carries the receipt in every case, for a script that wants the reason.
- **Polling in the CLI for `wait`, or an `events --follow` over polling.** Every polling agent adds
  load and latency the service's own invalidations already avoid; waiting is event-driven on the server.
