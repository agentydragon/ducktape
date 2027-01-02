# Agentplane task DAG

Dispatch unfinished work here. See [maintenance rules](../docs/task_dag_maintenance.md) and
the [freezer](task_freezer.md) for conditional work. The operator asked to keep the nonblocking
intra-Environment hardening reminder here.

- **Sessions** · [Admission and notifications](#2-service-owned-command-admission-and-later-notification-presentation) ·
  [Delegation](#3-multiagent-decisions-before-implementations) · [Delivery and identity](#13-delivery-boundaries-apis-and-harness-identity) ·
  [History](#11-history-reads-and-follows)
- **Execution** · [VMs](#4-vm-environment-phases) ·
  [Environment lifecycle](#7-our-own-environment-resource-sessions-that-outlive-their-pod) ·
  [Runner ingress](#10-runner-ingress-and-control-split)
- **Access** · [Caller and deployed checks](#6-existing-access-and-lifecycle-follow-ups) ·
  [Identity and accounts](#14-identity-and-kubernetes-accounts-cutover)
- **Other work** · [UI and services](#5-independent-ui-and-narrowly-scoped-service-work) ·
  [Ownership](#8-ownership-and-naming-cleanup) · [Cleanups](#15-cleanups) ·
  [Storage cutovers, Go and tests](#17-two-binaries-and-the-go-layout)

## Current state and scheduling

### Priorities, 2026-12-31

Rai, 2026-12-31 20:10 UTC: "I guess right now things I'd prioritize primarily would be closing out migrations,
getting the executor env wiring and rpc from agents into a consistent state. For practical use the auto approvals
or less likely the information labeling or perhaps some combo of them is probably on of the bigger things I feel
would be important to design for agentplane to be actually usable." The first two groups come first, neither
ranked above the other. Order within a group is sequencing, not rank. Work these words don't place stays unranked.

**Close out migrations.**

- [Actions run as the named Identity](#named_identity_actions--actions-run-as-the-identity-the-request-names):
  step 3's canary, then step 4 retires the Action Service profile and the receivers' by-name admissions. In flight.
- [Code Mode pool activation](#code_mode_pool_activation--run-code-mode-cells-in-the-owned-postgresql-pool),
  then removing the pinned upstream host. In flight.
- `CLEANUP` tombstones whose gates hold on live staging, such as Web Push JSON
  (the closeouts worker, reported by the dispatcher thread 2027-01-01 10:55 UTC).
- [One map of callers to RPCs](#service_caller_method_map--one-map-of-callers-to-rpcs) for Policy, History,
  Sampler and Dispatcher.
- [UIDs as canonical references](#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup).
- The [watch RPC shape](../docs/grpc_services.md#watch-and-follow-rpcs) where older RPCs differ.
- [Stored data cutovers](#stored-data-cutovers), checked against the [migration census](migration_census.md).
  The candidate [release gate](#release_sequencing_gate--hold-a-rollout-step-until-live-predicates-hold)
  would hold each step until its live predicates pass; it has no go.
- [Anthropic routes through LLM ingress](#anthropic_routes_via_llm_ingress--central-samplers-anthropic-api-routes-through-llm-ingress):
  the Haiku canary checks passed on 2027-01-01 except a bounded restart, whose next run needs Rai's separate
  approval. Catalog expansion and removing the disabled direct plumbing are separate, unscheduled decisions.

**Executor and Environment wiring and agent RPCs in one consistent state.**

- [Sampler Sessions without an Environment attachment](#environment-free-central-sessions): per-call targets, then
  readers, App views and provider subscriptions, writers and the contract. The Sampler already reaches Executors
  through the Identity route. Rai, 2027-01-02 08:08 UTC, to the whole chain: "1234 can proceed via worker
  orchestration".
- The [MCP Pod milestone](#mcp-pod-milestone), including the `claude-ai` workflow. Process tools work over
  MCP; who owns a process is [deferred](#process_ownership_design--who-owns-a-processservice-process). The milestone
  is still the next concrete goal (2026-12-28; reaffirmed 20:40 UTC): **an agent connected through MCP starts a
  Pod and runs commands in it under automatic approval.** The milestone section lists the gaps in order.
- [Agent-facing RPCs](#agent-facing-rpcs) with their [prioritized inventory](agent_rpc_actions.md), and
  [generic gRPC tools](#agent_generic_rpc_tools--consider-generic-grpc-tools-instead-of-one-tool-per-rpc).
- Wiring decisions: [address HarnessHost and Executor apart from their Environment](#runtime_service_addresses_design--address-harnesshost-and-executor-apart-from-their-environment)
  and [keep the Runtime incarnation fence at all](#runtime_incarnation_fence_design--keep-the-runtime-incarnation-fence-at-all).

**Design for usability:** [`AUTO_APPROVAL_DESIGN`](#auto_approval_design--approve-more-actions-without-the-operator),
an opt-in reviewer Session, piloted in shadow once Sampler Sessions run without an Environment.

### MCP Pod milestone

Rai, 2026-12-31 20:40 UTC: "the things where you should be able to start an environment and use it as an
in-agentplane execution things via mcp without that alone needing many if any of my approvals that should still
be a thing we prioritize if there are still gaps in it, I assume at least execution will need to be exposed over
mcp". Follow the [staging workflow](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging).
The caller runs as itself. Neither a native Session nor a new Identity is required.

`claude-ai` launches from its operator-created Volume pair and runs processes over MCP as itself
(2027-01-01). Left, in order: the manual proof's capacity check; then a staging grant with budget and
lifetime limits that the caller uses over MCP as its own Identity.

```mermaid
flowchart TD
    MCP_POD_MANUAL[Candidate: verify capacity returns after deletion]
    MCP_POD_MANUAL --> MCP_POD_AUTO[Grant self-service launch and execution in staging]
    MCP_POD_ADMISSION[Enforce ownership, budgets and expiry] --> MCP_POD_AUTO
    COMPUTE_POOLS[Unscheduled: pool CPU and memory capacity]
    MCP_POD_MANUAL -. agent experience .-> PROCESS_OUTPUT_BYTES[Unscheduled: return process output as bytes]
    MCP_POD_MANUAL -. agent experience .-> PROCESS_LIMITS_ADVERTISED[Unscheduled: advertise process limits to callers]
    MCP_POD_AUTO --> MCP_POD_MIGRATION[claude-ai works on its own Environments]
    ACTION_BUILD_BOX_LIFECYCLE[Recovery and cleanup] --> MCP_POD_MIGRATION
    ACTION_BUILD_BOX_STORAGE[Build storage limits] --> MCP_POD_MIGRATION
    MCP_SANDBOX_RETIRE[In flight: remove sandbox templates, permissions and images]
    CLAUDE_AI_VOLUME_POOL[In flight: claude-ai creates Volumes in its own pool] --> MCP_POD_MIGRATION
```

- **`MCP_POD_MANUAL` · candidate.**
  On 2027-01-01 `claude-ai` launched from MCP, told stdout from stderr, saw exit 7, drove a long command,
  interrupted it and deleted the Pod, with no approval needed. Left: verify capacity returns after
  deletion, even after a timeout.
- **`MCP_POD_ADMISSION` · operator decisions.** Create and delete grants are enforced
  ([#29728](https://github.com/agentydragon/ducktape/pull/29728), [#29733](https://github.com/agentydragon/ducktape/pull/29733),
  [#29734](https://github.com/agentydragon/ducktape/pull/29734)).
  The create grant matches the caller and the Environment's bound Identity by UID. A peer with
  the same role must not launch as the owner, read the owner's Pod readiness, execute there or delete it.
  PolicyService accepts both operations since #29733; no staging PolicySet grants them yet.
  Staging grants and a lifetime limit await operator decisions; the operator thinks lifetimes
  "might need design" (2026-12-31). CPU and memory capacity is `COMPUTE_POOLS`.
- **`COMPUTE_POOLS` · unscheduled.** Running Environments would draw CPU and memory from a
  pool with finite capacity. A grant would name the pools an Identity may launch into.
  Decide what happens when a suspended Environment tries to resume into a full pool.
  Disk remains governed by storage pools.
- **`PROCESS_OUTPUT_BYTES` · unscheduled.** Reconsider whether callers need a way to retrieve exact bytes.
  One malformed sequence turned a whole 8 KB page into base64 during the MCP run. ProcessService now
  replaces malformed UTF-8 with U+FFFD and keeps byte offsets. Rai, 2027-01-01 10:58 UTC: "I'd say let's
  do a thing same/similar as codex does like a replacement character and leave to-do if we might want to
  reconsider it later".
- **`PROCESS_LIMITS_ADVERTISED` · unscheduled.** Operator, 2027-01-01 04:28 UTC: "leave a todo to figure
  out how to get the limits advertised". Only `GetExecutor` reports the page size, longest wait and
  longest idle timeout, which come from each Environment's execution limits. The shared tool schemas
  don't state them. An over-limit `max_bytes` or `wait` fails with `INVALID_ARGUMENT` "output request
  outside configured limits", naming neither the field nor the limit, and an over-limit
  `idle_timeout` error doesn't give the cap either.
- **`MCP_POD_AUTO` · blocked on manual proof and admission, including budgets and expiry.**
  The MCP Edge calls Environments directly as the Connection Identity, with no Action
  ([service tools](../mcp_edge/README.md#service-tools)), so the caller's own create and delete grants
  (#29733) already apply on that route. Named reflected Actions still don't run as the requesting agent
  until [`NAMED_IDENTITY_ACTIONS`](#named_identity_actions--actions-run-as-the-identity-the-request-names)
  lands, so the canary uses the direct route. With operator approval for the staging grant, repeat the
  workflow over MCP and verify peer denial.
- **`CLAUDE_AI_VOLUME_POOL` · in flight, with the new Volume grant kind.** Operator, 2027-01-01 14:12 UTC: "For volumes: I'd like to just create a
  separate volume pool for Claude-ai or two and allow you to create and delete your volumes inside that pool".
  Today `claude-ai` launches only from one operator-created Volume pair, so it runs one Environment at a time,
  while several threads each keep their own box. Volume writes need the Environments admin, and PolicyService has
  no Volume grant. Add one or two storage pools for `claude-ai` and a grant to create and delete Volumes in named
  pools, bound to its Identity. The pool's capacity bounds its storage.
- **`MCP_POD_MIGRATION` · blocked on automatic approval, recovery and storage.** Observe
  `claude-ai` create, execute, inspect, list and dispose on the new path.
- **`MCP_SANDBOX_RETIRE` · in flight; the Observer worker, reported by the dispatcher thread 2027-01-02 01:57 UTC.**
  The `sandbox` group and its executor are gone from staging
  ([#30227](https://github.com/agentydragon/ducktape/pull/30227), [#30228](https://github.com/agentydragon/ducktape/pull/30228);
  live 2027-01-02 06:57 UTC), and the last three boxes were deleted at 06:59 UTC. The operator chose removal
  before the migration, so Haku and `public-coder` lost their self-made command boxes. Left: the templates, the
  Action Service's Pod and `pods/exec` permissions and the image builds, in
  [#30229](https://github.com/agentydragon/ducktape/pull/30229) with [#30238](https://github.com/agentydragon/ducktape/pull/30238)
  merged together; then reserve the unused `EXECUTION_ERROR_KIND_SANDBOX_*` values (14 to 18) in
  [`action_service.proto`](../action_service/api/action_service.proto).

### Operator interests, 2026-11-22

Unranked. Aim for reliable long-running agents with independently addressable child Sessions.

- [Recover wedged Sessions and Environments](#environment_quiescence_design--redesign-environment-stopping-and-session-settlement).
  Review allowed states and recovery during the Environment split. See
  [staging failures](../debug/2026_12_12_staging_wedges.md#one-off-cleanup).
  [Archive semantics](#session_archive_contract--what-archiving-a-session-means) can wait.
- [Central Sessions with zero to many Environments](#environment-free-central-sessions).
  Since 2026-12-31 they carry no attachment; each call names an Environment of the Session's Identity.
- [Kubernetes decoupling](#kubernetes_decoupling_design--how-far-to-decouple-from-kubernetes).
  Start from [PolicyService registration](service_and_storage_boundaries.md#where-does-workload-registration-end-and-provisioning-begin)
  and the [Environment schema](../controlplane/session_dispatcher/README.md#schema-changes).
- [Organization work on GitHub Pages](#17-two-binaries-and-the-go-layout).
  Try the test-selection experiment. No Go file moves are selected.
- [Authored Thread and diagnostic History](#agent_authored_conversations_design--conversations-agents-act-on-through-tools).
  Evaluate [the hosted trial](thread_spike.md) per harness. Keep explicit posts separate from
  diagnostics and support background Sessions without Threads.

Repair ordinary Session failures. Harness recovery can proceed independently of
[Session routing](service_and_storage_boundaries.md#which-deployment-routes-a-session).
The operator waived broad disruption exercises and assigned low priority to VM startup latency.
Scheduled wake, the daily CI agent and local Bazel in a VM have no dispatch priority.

### Dispatch and acceptance

**In flight** needs a dated report and owner. **In review** means an open PR. **Paused** has no worker.
A **decision** needs review. **Blocked** names prerequisites. A **candidate** can start if selected.
**Unscheduled**, **deferred** and **parked** have no owner or priority. The latter two name a trigger.
A **capstone** verifies the combined contract. Solid arrows mark prerequisites. Dashed arrows label
holds or conditional choices. Check [release decisions](#release-decisions) first.

Apply the [Agentplane principles](../docs/principles.md) to each slice. Review ownership, lifetimes
and maintainability before implementation. Separate Session identity, native state, processes,
Environment instances and authority. Require multi-replica operation unless a temporary restriction
passes review. Justify required services and constraints by execution, security or an explicit
tradeoff. Apply the relevant runtime model without waiting for the whole redesign.

Require [real agent workflows](session_delegation_workflows.md#workflow-acceptance) for delegation,
provisioning, attachment, messaging and History reads. Audit consumers before dropping UI metadata
(`sandbox`, `harness`, `model`, `cwd`, summary and activity).

### Unexplained cleanup timeouts

Investigate on recurrence. Later passes and Runtime COSI changes establish no cause.

- For native cleanup and the separate [Runtime.Close deadline](../env/runtime/debug/2026-11-01_runtime_close_wait_timeout.md),
  capture shutdown stages and joins. The [path reconstruction workaround](https://github.com/agentydragon/ducktape/pull/13442)
  remains unselected.
- For Dispatcher waiting on Environment stop, inspect the `dispatcher-cleanup-*/diagnostics.json` that
  [`capture_cleanup_diagnostics`](../system_tests/driver/environment_diagnostics.py) writes to undeclared outputs
  before changing lifecycle behavior.

### Release decisions

Hold `CommandSettled` ([native harness interfaces](native_harness_interfaces.md) option b)
and automatic access to a worker beyond explicit grants.
The stable provider prefix design [awaits operator review](#awaiting-operator-review).

### Environment-free central Sessions

**Direction; Rai, 2026-12-31 20:04 UTC:** "I think the plan is we make env executors reachable by workers from
sampler via their identity and then sessions from sampler can just no longer have their attachment to envs in
spec and just talk to whatever env has the right identity". Sampler Sessions carry no Environment and no
attach or detach; each command names an Environment bound to the Session's Identity. Hosted harness Sessions
keep their Environment. Earlier attachment proposals ([#15436](https://github.com/agentydragon/ducktape/pull/15436))
are superseded. The chain lives in [section 13](#13-delivery-boundaries-apis-and-harness-identity).

```mermaid
flowchart LR
    SAMPLER_MULTI_ENVIRONMENT_EXECUTION[Held: per-call command tools, pending the rerun]
    SAMPLER_PROCESS_RPC_TOOLS[In flight: process tools run commands without an Environment] -. keeps or deletes the per-call tools .-> SAMPLER_MULTI_ENVIRONMENT_EXECUTION
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT[In flight: readers accept no Environment]
    SESSION_ENVIRONMENT_SETUP_DESIGN[Decision: setup for hosted harness Sessions; checkouts by instruction] -. Sampler Sessions drop setup .-> CENTRAL_SESSION_WITHOUT_ENVIRONMENT
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> CENTRAL_SESSION_ENVIRONMENT_WRITERS[Blocked: writers stop sending it]
    CENTRAL_SESSION_ENVIRONMENT_WRITERS --> CENTRAL_SESSION_ENVIRONMENT_CONTRACT[Blocked: retire the fixed executor]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> CENTRAL_SESSION_NOTIFICATIONS[In flight: subscriptions and inbox through RPCs]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> SESSION_HISTORY_PRESENTATION[In flight: App views show these Sessions]
    SESSION_HISTORY_PRESENTATION --> CENTRAL_SESSION_ENVIRONMENT_WRITERS
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> AUTO_APPROVAL_REVIEWER_PILOT[Proposed: reviewer shadow pilot]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT -. central lifecycle .-> SESSION_LIFETIME_IMPLEMENTATION[Blocked: reviewed lifetimes]
```

### Identity and Sessions follow-up, 2026-11-13

Session execution and inbox ownership use recorded Identity, MCP Connections delegate their exact
live Identity, and components authenticate with role service SVIDs. The remaining lanes:

| Remaining lane                    | Current outcome                                              | Remaining boundary                                                                                                                                                                                      |
| --------------------------------- | ------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Session inbox cross-Identity send | Inbox owner and History workload reads use recorded Identity | A send needs a `send_inbox_message` grant pinning the recipient's Identity. Grouping many Identities under one grant and launcher-grant lifetime are unresolved under `SESSION_ACCESS_GROUPING_DESIGN`. |
| Sub-Session entry                 | Identity placement needs `create` and `bind_session`         | `SESSION_SUBAGENT_DELEGATION` covers parent authority. Admission leaves the workload cutover closed.                                                                                                    |

The environment-free central Session has its own track:
[Environment-free central Sessions](#environment-free-central-sessions).

```mermaid
flowchart LR
    subgraph IDENTITY_TRACK[Identity and Sessions follow-up]
        SESSION_ACCESS_GROUPING_DESIGN[Review Session access grouping]
        SESSION_SUBAGENT_DELEGATION[Review parent-specific delegation]
    end
    THREAD_CREATE_AUTHORIZATION[Operator follow-up: delegation usability]
    SCHEDULED_AGENT_WAKE_DESIGN[Unscheduled proposal: persistent agents and scheduled wake] --> SCHEDULED_AGENT_WAKE
    SCHEDULED_AGENT_WAKE[Unscheduled: durable scheduled wake] --> DAILY_CI_AGENT
    DAILY_CI_AGENT[Unscheduled daily CI capstone]
    SESSION_LAUNCH_FRICTION[Alongside: simpler reused-environment launch]
    VM_STARTUP_LATENCY[Later: measure production VM startup]
    LOCAL_BAZEL[Unscheduled: Bazel client inside a VM]
```

## 2. Service-owned command admission and later notification presentation

```mermaid
flowchart LR
    SCHEDULED_AGENT_WAKE_DESIGN[Unscheduled proposal: persistent agents and scheduled wake]
    SCHEDULED_AGENT_WAKE[Unscheduled: blocked on design and operator selection]
    SCHEDULED_AGENT_WAKE_DESIGN --> SCHEDULED_AGENT_WAKE
    MANAGED_SUBSCRIPTION_PROTECTION[Unscheduled hardening: managed subscriptions the agent cannot cancel]
    SCHEDULED_AGENT_WAKE --> MANAGED_SUBSCRIPTION_PROTECTION
    GITHUB_OBSERVATION_SERVICE[Unscheduled: decide whether to share GitHub observations]
    THREAD_DIRECT_INBOX_DELIVERY[Review: deliver Thread changes directly to Session inboxes]
    DISPATCHER_INBOX_APPEND_CONVERGENCE[Deferred: unify Dispatcher mailbox writes]
    DISPATCHER_MAILBOX_LIMITS[Unscheduled: mailbox entry limits and retention]
    SESSION_ADMISSION_CLOSE_REOPEN[Unscheduled: stop the host when a Session closes]
    SESSION_CLOSE_SUBSCRIPTIONS[Unscheduled: concurrency tests for cancel-on-close]
    COMMAND_WATCH_SUBSCRIPTION_DESIGN[Unscheduled: a subscription kind that runs an agent's command on a schedule]
    COMMAND_WATCH_SUBSCRIPTION_DESIGN -. shared schedule design .-> SCHEDULED_AGENT_WAKE_DESIGN
    NOTIFICATION_WAKE_FILTER_DESIGN[Unscheduled inputs: reliable wake, watch lifetime, notice filtering]
    NOTIFICATION_WAKE_FILTER_DESIGN -. agent-run filters .-> COMMAND_WATCH_SUBSCRIPTION_DESIGN
    SESSION_SUBSCRIPTION_FIELD_FILTER[Unscheduled: filter Session subscriptions by status fields]
    SESSION_GOAL_LOOP[Unscheduled nice-to-have: keep a Session working toward a goal]
    ACTION_WAKE_AS_IDENTITY[Unscheduled: authorize Action-originated wake as caller Identity]
    WAKE_ON_DELIVERY_DESIGN -. wake rule .-> ACTION_WAKE_AS_IDENTITY
    SESSION_INPUT_METADATA[Typed input annotations and provenance]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT[Central Session without Environment, section 13]
    CENTRAL_SESSION_INPUT_METADATA[Blocked: central sampler metadata passthrough]
    SESSION_INPUT_METADATA --> CENTRAL_SESSION_INPUT_METADATA
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> CENTRAL_SESSION_INPUT_METADATA
    SESSION_INPUT_METADATA_READ[Blocked: metadata reads and message correlation]
    NOTIFICATION_NOTICE_METADATA[Blocked: attach notice metadata to submissions]
    NOTIFICATION_PRESENTATION[Blocked: compact frontend presentation]
    SESSION_INPUT_METADATA --> SESSION_INPUT_METADATA_READ
    SESSION_INPUT_METADATA --> NOTIFICATION_NOTICE_METADATA
    SESSION_INPUT_METADATA_READ --> NOTIFICATION_PRESENTATION
    NOTIFICATION_NOTICE_METADATA --> NOTIFICATION_PRESENTATION
```

Details: [command admission](../controlplane/session_dispatcher/dispatcher/README.md#contract); later
[notification presentation and input metadata](notification_presentation.md).

### `ACTION_WAKE_AS_IDENTITY` — authorize Action-originated automatic wake as caller Identity

**Unscheduled.** After [wake policy review](#wake_on_delivery_design--whether-delivering-session-work-wakes-its-environment),
check the effective Identity on Action sends. Preserve separate actor attribution. Test allowed and
denied wake before retiring the [broker mapping](../controlplane/environments/lifecycle/SPEC.md#authority)
and Actions entry in `wake_service_callers`.
[Per-source switches](task_freezer.md#environment_event_wake_policy--event-specific-automatic-wake) stay deferred.

### `SCHEDULED_AGENT_WAKE_DESIGN` — choose the durable scheduled-wake contract

**Unscheduled.** Review [persistent agents](persistent_agents.md) with the operator.
For daily CI plus GitHub watches, consider ten-minute pacing after confirmation, coalescing
missed ticks and restoring required watches. Decide overlap, restart, lifetime, authority and
API ownership. Leave command execution, general Session lifetime, subscriptions and wake policy
at their own gates. Add no further implementation nodes until review.

### `SCHEDULED_AGENT_WAKE` — wake a standing agent on a durable schedule

**Unscheduled. Requires design review and operator selection.** Use Dispatcher delivery and
the reviewed wake policy. Prove missed, duplicate and overlapping runs reconcile on restart.
Keep run identities and receipts. `DAILY_CI_AGENT` separately verifies useful work.

### `MANAGED_SUBSCRIPTION_PROTECTION` — managed subscriptions the owning Session cannot cancel

**Optional after `SCHEDULED_AGENT_WAKE`** (operator, 2026-11-17). The
[initial design](persistent_agents.md#user-facing-configuration-and-ownership) allows cancellation
until reconciliation. For stricter protection record the manager. Verify `CancelSubscription`
and `RenewSubscription` accept that manager and return a defined refusal to the owning Identity.

### `GITHUB_OBSERVATION_SERVICE` — shared GitHub observations

**Unscheduled decision.** Should egress use [GitHub Observer](../github_observer/README.md)
for webhooks, reads, refresh, backoff and invalidation, share only client or normalization code,
or stay independent? Specify owners, consumers, freshness, failures and revocation before planning rollout.

Keep source progress and matching in Observer, subscriptions and delivery eligibility in Dispatcher,
and policy decisions in Actions and egress. Actions publishes its own request events. Record when
each fact was observed and under which credential (anonymous, App, operator or scoped egress).
Webhooks and other credentials cannot authorize writes. Keep fresh credentialed checks for stack
membership and auto-merge until an equivalent guarantee passes review.

### `THREAD_DIRECT_INBOX_DELIVERY` — deliver Thread changes directly to Session inboxes

**Operator review; no prerequisites.** Should Thread posts and edits go straight to subscribed
Session inboxes or pass through a secondary queue? Prefer direct delivery to remove the extra
hop. Before implementation, record the decision and how delivery would respect subscription
access and avoid lost or duplicate notices if a write fails or is retried.

### `DISPATCHER_INBOX_APPEND_CONVERGENCE` — unify event and direct-message append

**Deferred.** Reassess unifying the RPCs versus retiring unused `AppendMailboxEvent`.
[GitHub Observer](../github_observer/internal/mailbox/mailbox.go) now routes provider events through
`DeliverProviderObservation`. The CLI uses `AppendMailboxMessage`.

If reviving [the unified append](https://github.com/agentydragon/ducktape/pull/23826), roll out
Dispatcher first, then clients. Check rollback images and CLIs in running Environments before removing
either RPC. Preserve sender authority, provenance and cursor continuity. Test concurrent appends,
event deduplication and subscription matching separately from sender key conflicts, quotas and restart.

### `DISPATCHER_MAILBOX_LIMITS` — consider mailbox entry limits and retention

**Unscheduled; operator, 2026-11-30.** The mailbox starts without an entry cap or retention. A
Session that never acknowledges accumulates entries without bound, only the per-sender
unacknowledged-message limit applies. Consider an entry cap, retention of acknowledged entries and
what a sender sees when a mailbox is full. Decide from observed mailbox growth.

### `SESSION_ADMISSION_CLOSE_REOPEN` — host stop on close

**Decision.** Should [close](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state)
stop the host's Session? Today an interrupt can miss an unobserved or newly starting turn.
Define wake behavior for an unready Environment. Reconsider sending the interrupt around the held
queue (operator, 2026-11-30). Draining first delays close. Bypassing the queue breaks ordering.

### `SESSION_CLOSE_SUBSCRIPTIONS` — cancel subscriptions on close

**Unscheduled tests.** Race subscription creation and renewal against
[close and archive](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-admission-state).
Restart the service during close. Check one cancellation summary and prove
a new subscription created just after reopen survives. [#24743](https://github.com/agentydragon/ducktape/pull/24743).

### `COMMAND_WATCH_SUBSCRIPTION_DESIGN` — a subscription kind that runs an agent's command on a schedule

**Unscheduled; operator, 2026-10-17 PDT.** Its scheduling/inbox seam is folded into
[persistent agents](persistent_agents.md#cron-source-recovery-and-overlapping-work) as a provider
writing through the Dispatcher provider API. Cron ticks alone run no commands. Before a command-watching source
can be selected, decide execution location and Identity/authority, output-change baseline and
nonzero/run-failure triggers, hung-command limits, minimum interval/quotas, stop condition and
payload shape. `SUBSCRIPTION_AUTHORIZATION_DESIGN` remains deferred; the scheduled-wake proposal
does not authorize command execution or release this source's implementation.

### `NOTIFICATION_WAKE_FILTER_DESIGN` — reliable wake, watch lifetime and notice filtering

**Unscheduled; direction set, mechanism open (operator, 2027-01-02).** Replace the current notification model,
whose main pain is spam, with one the agent controls, such as a Persistent-style turn or Claude Code's
agent-run watches; try out how. Three tensions (2027-01-01): waking Sessions reliably for things like CI
failing on their PR; agents ending a pass without leaving watches armed; and over-delivery such as a snapshot for
every Session status change. The [plan](notification_wake_and_filtering.md) records the operator's words, the
January 1 inbox flood and prior art. It also lists the operator's candidate directions: filter options in the notification
machinery, agent-written filters, a Code Mode handler run per notification, a callback run every N seconds, and a
long Persistent-style turn with a "get PRs green" instruction and no notification mechanism, for the operator to trial.
Notice timing stays with `SAMPLER_NOTICE_DELIVERY_DESIGN`, and running an agent's command with
`COMMAND_WATCH_SUBSCRIPTION_DESIGN`. Add no implementation nodes until a trial shows how it would work.

### `SESSION_SUBSCRIPTION_FIELD_FILTER` — filter Session subscriptions by status fields

**Unscheduled; operator, 2027-01-02 06:47 UTC,** on the named Session events (`SessionSource.events` in
[`notifications.proto`](../subscriptions/api/notifications.proto), [#30206](https://github.com/agentydragon/ducktape/pull/30206)):
"leave a to-do that this is a bit unprincipled. I think I might rather just replace this with a proto field filter on
what parts of the status you care about." The subscriber would name the `SessionStatus` fields it follows. A design
also decides how the current events' guarantees carry over: a turn end survives an observation gap, and a watch on an
already closed or failed Session wakes at once. The enforcement and backfill layers (#30207, #30209, #30210) assume
`events` stays.

### `SESSION_GOAL_LOOP` — keep a Session working toward a goal

**Unscheduled, operator 2026-12-23.** Consider a per-Session goal, hard budget and optional judge.
Have Dispatcher enqueue ordinary input on [idle](#session_activity_stream--schedule-inbox-notices-by-session-idleness)
until completion or exhaustion. Review [harness behavior](persistent_agents.md#session-goal-loops),
who sets or clears goals, idle detection and cross-harness accounting. Define how
[close](#session_admission_close_reopen--host-stop-on-close), interrupt and suspend stop the loop.
Plan implementation only after choosing the contract.

### `SESSION_INPUT_METADATA` — later typed annotations on input commands

**Unscheduled operator preference, 2026-10-12.** Review [typed metadata](notification_presentation.md)
and restricted producer authority. Carry annotations durably through Dispatcher and the native
journal. Keep them out of controls and model input. Native work can proceed independently.

### `CENTRAL_SESSION_INPUT_METADATA` — pass central Session input metadata to History

**Blocked on `SESSION_INPUT_METADATA` and `CENTRAL_SESSION_WITHOUT_ENVIRONMENT`.**
Pass the same provenance and command IDs through the sampler without an executor.
Verify denial, recovery, duplicate and conflicting inputs and retention after inbox expiry.

### `SESSION_INPUT_METADATA_READ` — authorized annotation reads

**Blocked on typed metadata.** [Join by originating command](notification_presentation.md#history-and-read-path)
on authorized reads, including pending and failed inputs and replay without the live inbox.

### `NOTIFICATION_NOTICE_METADATA` — producer integration

**Blocked on typed metadata.** Attach notice identity and range to existing command IDs.
Verify receipt reconciliation and explicit acknowledgement without the app.

### `NOTIFICATION_PRESENTATION` — compact notification rendering

**Blocked on producer and read integration.** Compact only verified notices. Preserve mixed inputs
and ordinary text fallback. Use the typed Dispatcher marker, never inbox text matching. Fold
notices into adjacent reasoning and tool runs (e.g. “4 tool calls, 2 reasoning steps, 3 Agentplane
inbox notices”). Expand to the original entries in order. Test identical human-authored text,
historical entries without metadata and replay after inbox expiry. Run [visual and real-notice checks](notification_presentation.md#implementation-sequence-and-acceptance).

### `CI_WAKE_BASELINE` — measure missed updates before changing delivery

**Ready, independent of the activity survey.** [Replay a busy PR](notice_delivery.md#test-whether-workers-act-on-updates)
with an idle worker and one waiting on a tool. Place an operator correction among green checks
on either side of the inbox read. Verify the worker changes course and acknowledges only handled
entries. Record wakes, notices per model request, time to first opportunity and time to action.
Count missed work separately from duplicate delivery.

### `CI_WAKE_PACING` — reduce routine CI wakeups

**Blocked on the baseline and `SAMPLER_NOTICE_DELIVERY_DESIGN`.** Compare coalescing with
today's delivery on the same replay. Start where the agent provably had no chance to act on
the previous notice. Check cancellation, restart and missing activity signals. Measure idle
latency and attention to failures, reviews and merges. Use the comparison before tuning quiet
windows or grouping by PR. Independent of Inspect presentation.

### Subscription authorization before broader sources

```mermaid
flowchart LR
    SUBSCRIPTION_AUTHORIZATION_DESIGN[Deferred: subscription authorization]
    SUBSCRIPTION_AUTHORIZATION[Blocked: enforce reviewed creation and continuing source grants]
    SUBSCRIPTION_AUTHORIZATION_DESIGN --> SUBSCRIPTION_AUTHORIZATION
    GITHUB_SUBSCRIBE_COMMENT_REMINDER[Unscheduled: remind agents to read existing PR feedback]
```

### `SUBSCRIPTION_AUTHORIZATION_DESIGN` — auto-allow and operator-approved subscriptions

**Deferred by the operator.** Compare an Action with auto-allow and operator approval against
Dispatcher policy. Review [source and renewal cases](persistent_agents.md#subscription-authority)
including bounded Kubernetes observation. [Session subscriptions](../controlplane/session_dispatcher/README.md#session-status-subscriptions)
already recheck read access before each append. Separate initial approval,
continuing access and destination ownership. Existing GitHub gap recovery can proceed.

### `SUBSCRIPTION_AUTHORIZATION` — creation gate and continuing enforcement

**Blocked on design.** Implement the selected Action and bindings or direct policy path.
Dispatcher owns subscriptions and delivery. Enforce verified scope on every entry point,
renewal and update. Test automatic and pending approval, denial, destination restrictions,
escalation, expiry and revocation. Include a bounded deployed check. Keep Kubernetes sources
frozen until enforcement works. Ordinary authorized reads and cancellation can proceed.

### `GITHUB_SUBSCRIBE_COMMENT_REMINDER` — remind agents to read existing PR feedback

**Unscheduled, 2026-12-10.** After subscribing, prompt CLI users to read existing conversation
comments, inline comments and reviews on the named PR. [Earlier comments are not replayed](../subscriptions/docs/agents/github.md).
Leave the machine-readable receipt and matching unchanged.

## 3. Multiagent decisions before implementations

For [caller-privilege delegation](../action_service/session_delegation/README.md), see
[remaining usability work](#thread_create_authorization--caller-privilege-delegation-capstone).
Broader delegation requires review. Keep creation, reads, sends and acknowledgement separate.
Revisit tags and membership across attachment changes and deletion before extending access.
Preserve existing grants until a replacement works.

```mermaid
flowchart TD
    MULTIAGENT_MODEL[Decision: identities, relationships and native-child boundary]
    THREAD_READ_POLICY_DESIGN[Held decision: ServiceAccount history reads]
    SESSION_ACCESS_GROUPING_DESIGN[Decision: Session access grouping, section 13]
    HISTORY_ENVIRONMENT_RECORD[Conditional: Environment history record and tags]
    THREAD_READ_POLICY[Blocked: ServiceAccount archive reads]
    PLATFORM_GUIDANCE_OWNERSHIP_DESIGN[Later decision: platform-guidance ownership and composition]
    PLATFORM_GUIDANCE_SINGLE_OWNER[Later refactor: one platform-guidance owner]
    PLATFORM_GUIDANCE_OWNERSHIP_DESIGN --> PLATFORM_GUIDANCE_SINGLE_OWNER
    SESSION_TOOL_SURFACE_CONVERGENCE_DESIGN[Decision recorded; remaining interface review open]
    ENVIRONMENT_SHARED_IDENTITY[Blocked: environments sharing an Identity]
    ENVIRONMENT_TEMPLATE_CATALOGUE_DESIGN[Later decision: can agents read named launch configurations?]
    ENVIRONMENT_MANAGEMENT[Deferred: environment catalogue and creation]
    THREAD_CREATE_AUTHORIZATION[Operator follow-up: usable caller-privilege delegation]
    PUBLIC_CODER_WORKER_CREATE[Check self-service worker creation in public-coder]
    PUBLIC_CODER_WORKER_CREATE -->|public-coder case only| THREAD_CREATE_AUTHORIZATION
    AGENT_LAUNCH_POLICY_DESIGN[Decision: constrained Environment launch and delegation]
    AGENT_ENVIRONMENT_LAUNCH[Blocked: enforce agent Environment-launch policy]
    MULTIAGENT_MODEL --> AGENT_LAUNCH_POLICY_DESIGN
    THREAD_READ_POLICY_DESIGN --> THREAD_READ_POLICY
    SESSION_READ_SCOPES[Unscheduled: read grants on one Session, one Thread or all Sessions]
    THREAD_READ_POLICY_DESIGN -. shared grant scope .-> SESSION_READ_SCOPES
    SESSION_OPEN_LIMITS[Unscheduled: open-Session limit per Identity]
    AGENT_MESSAGES_VIA_MAILBOXES[Unscheduled direction: agents message other Sessions through mailboxes, not SubmitInput]
    SESSION_ACCESS_GROUPING_DESIGN --> HISTORY_ENVIRONMENT_RECORD
    SESSION_ACCESS_GROUPING_DESIGN --> THREAD_READ_POLICY
    ENVIRONMENT_SHARED_IDENTITY --> ENVIRONMENT_MANAGEMENT
    SCHEDULED_AGENT_WAKE[Unscheduled: durable scheduled wake]
    DAILY_CI_AGENT[Unscheduled capstone: daily CI-maintenance agent]
    SCHEDULED_AGENT_WAKE --> DAILY_CI_AGENT
    AGENT_LAUNCH_POLICY_DESIGN --> AGENT_ENVIRONMENT_LAUNCH
    AGENT_IDENTITY_PROVISIONING[Later: let agents request new Identities and permissions]
    RUNNER_HARNESS_OBJECTS_DESIGN[Decision: process diagnostics and placement]
    HARNESS_IDENTITY_DESIGN[Decision: private store and native Session mapping]
    HARNESS_IDENTITY_DESIGN --> RUNNER_HARNESS_OBJECTS_DESIGN
```

### `MULTIAGENT_MODEL` — shared identity and authority vocabulary

**Decision.** Show concrete APIs for independent agents, Environments and Sessions.
Review [topology, attribution and delegation](multiagent_communication.md#topology-neutral-authorization)
with the operator. Distinguish creator, manager and parent. Compare linked native children sharing
an Environment with separately provisioned children for addressing, observation and unavailable controls.
Native integration stays frozen and outside v1 messaging.

This gates different-privilege delegation and `AGENT_LAUNCH_POLICY_DESIGN`.
[Inbox access](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
and reads can proceed under their own rules. [A2A](multiagent_communication.md#prior-art-and-protocol-scope)
remains open for communication. Transport, app auth replacement and content classification can wait.

### `THREAD_READ_POLICY_DESIGN` — scoped history read policy

**Held since 2026-10-17 UTC. Wait for the operator to reopen it.**
Revisit the [ServiceAccount proposal](scoped_session_reads.md) with `SESSION_ACCESS_GROUPING_DESIGN`.
Decide caller replacement, listing-only access, grant scope and membership after deletion.
Should `allEnvironments` reach histories with a namespace but no recorded Environment UID?
Preserve [Identity reads](../policy/client/sessionaccess/README.md) independently of Environment and send access.

### `THREAD_READ_POLICY` — authorized retained-history access

**Blocked on both reviews.** Enforce the selected rules in History for list, reads, linked evidence
and feeds. Require `HISTORY_ENVIRONMENT_RECORD` only if selected. Keep app folds separate.
Run the [service cases](scoped_session_reads.md#implementation-readiness-and-acceptance),
including reconnect, revocation and stale-policy cutoff, plus a bounded deployed authorization check.

### `SESSION_READ_SCOPES` — Identity read grants on one Session, one Thread or all Sessions

**Unscheduled.** Operator, 2026-12-29: wanted for debugging, "not needed anytime very soon".
`session_access` read targets one execution Identity ([Session access](../policy/client/sessionaccess/README.md)).
Add read targets for one Session by UID, one Thread, and every Session of any Identity. Read only:
no control, create or send. Enforce where Identity reads are enforced (Dispatcher records, History
lists, reads and streams), apply scope before filtering or paging, recheck on streams. Grant scope
overlaps `THREAD_READ_POLICY_DESIGN`'s ServiceAccount proposal; settle one scope model for both.
**Exit:** a one-Session grant reads that Session and nothing else of its Identity; revocation ends
open streams; an all-Sessions grant lists Sessions of every Identity.

### `SESSION_OPEN_LIMITS` — open-Session limit per Identity

**Unscheduled.** Operator, 2026-12-29: "let not do session limits at this point, just leave it as a
to-do for possibly later". A limit record per Identity, or an all-Identities default that a
per-Identity record replaces, caps its Sessions that are not closed, whoever created them. The
Dispatcher counts; `CreateSession` and reopen past the cap fail `RESOURCE_EXHAUSTED` naming the
record. Raising it patches only the cap. Sessions record only their execution Identity, so this
counts per Identity, not per creating grant.
**Exit:** create and reopen past the cap fail; closing a Session frees a slot.

### `AGENT_MESSAGES_VIA_MAILBOXES` — agents message other Sessions through mailboxes, not `SubmitInput`

**Unscheduled direction, not a build go.** Operator, 2027-01-01 21:44 UTC: "Anyway yes, I think SubmitInput as
a direct thing would probably go away, since it is a bit too direct a control for agent to agent communication".
2027-01-02 00:45 UTC: "Submit input should stay around as a RPC I think but should just not be the things to reach
for for agent to agent messaging", then "Not by default at least". So `SubmitInput` stays, and by default agents
reach another Session through its
[mailbox](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)
(`agentplane notifications send`). Settle first: what steers agents to the mailbox, how
[session delegation](../action_service/session_delegation/README.md) gives a worker its first task, and what a
send does for an idle or suspended target
([`WAKE_ON_DELIVERY_DESIGN`](#wake_on_delivery_design--whether-delivering-session-work-wakes-its-environment)).

### `HISTORY_ENVIRONMENT_RECORD` — History's Environment record and history tags

**Only if `SESSION_ACCESS_GROUPING_DESIGN` selects Environment scope.** Review the
[per-UID record and watch](environment_tags.md#historys-record-of-an-environment). Grant read access
through EnvironmentService first. Preserve last-seen tags across deletion and test replacement
and catch-up. Recording a UID alone leaves grouping open.

### `PLATFORM_GUIDANCE_OWNERSHIP_DESIGN` — decide platform-guidance ownership and composition

**Later decision.** Who configures, composes and distributes [instructions](../session_instructions/README.md)?
Compare [native and central placements](session_environment_model.md#one-model-different-constraints)
with zero, one and several Environments. Cover deployment URLs and settings, capabilities,
[per-Environment guidance](session_delegation_workflows.md#instruction-composition-still-open),
versions, updates and failures. Require no presets. Keep the
[existing rollout](../sampler/docs/rollout_acceptance.md#managed-platform-guidance-rollout-2026-11-02-utc)
and separate configuration during review. Reliability, delegation and
[agent documentation](task_freezer.md#agent_platform_information_design--consolidate-documentation-and-system-configuration-access)
can proceed independently.

### `PLATFORM_GUIDANCE_SINGLE_OWNER` — consolidate platform-guidance ownership

**Blocked on guidance review.** Migrate Runtime and sampler to one owner. Remove duplicate
configuration and selection rules. Local caches are fine. Preserve frozen Session instructions,
additive caller briefs and harness or provider base prompts. Verify both workflows.

### `SESSION_TOOL_SURFACE_CONVERGENCE_DESIGN` — review a common Agentplane tool surface

**Decision on remaining workflows.** The operator favors exposing suitable service APIs
through [thin adapters](service_and_storage_boundaries.md#how-should-actions-expose-agentplane-services).
Decide who may provision Environments. `AGENT_IDENTITY_PROVISIONING` covers child Identities.

#### Capability and authority review

Compare inputs, results, approvals, execution profiles and recovery in CLI, direct MCP and Actions.
Check launch, model changes, listing, History, observation and control across calls. Preserve
explicit caller versus service authority, including tools pinned to a single profile.

- [Caller delegation](session_delegation_workflows.md) reuses Environments. `environments/create`
  provisions with operator approval in staging. [Caller-authorized creation](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging)
  and a published, pinned catalogue remain.

### `PUBLIC_CODER_WORKER_CREATE` — check self-service worker creation

**Open; no prerequisites.** Staging now lets every Identity
[start Sessions as itself](../../cluster/cdk8s/agentplane/staging.py) in Environments bound to it
([#29015](https://github.com/agentydragon/ducktape/pull/29015)), and auto-approves
`caller_identity` Actions. The launch check below still has to run.

**Exit:** Exercise the normal preset with a fresh Identity and Environment. Create a worker,
retry the same request and submit its first task. Verify exactly one worker runs the task
without an approval prompt or fallback to `action_service`. Verify denial for an unrelated
Environment, another execution Identity and a new launch after grant revocation.

### `THREAD_CREATE_AUTHORIZATION` — caller-privilege delegation capstone

**Operator follow-up, no worker or release gate.** Exercise
[unaided delegation](session_delegation_workflows.md#remaining-usability-capstone)
from an existing Environment and external MCP. Check foreign-principal denial, revocation
and recovery without privileged fallback. Reuse feedback for `DAILY_CI_AGENT`.
Broader reads, different privileges and fresh provisioning can wait.

### `DAILY_CI_AGENT` — a daily CI-maintenance agent that can delegate fixes

**Unscheduled capstone** (operator, 2026-11-17). Choose schedule, model, credentials and
notification destination before activation. From a scheduled wake, inspect 24 hours of CI latency
with existing tools. Delegate part of the task to a caller-privilege Session from ordinary
instructions. Check existing work and PRs before opening focused fixes. Show the operator
the run and results, including the case for no fix. Sampler disruption drills stay deferred.

### `ENVIRONMENT_SHARED_IDENTITY` — environments acting as one existing Identity

**Fresh agent provisioning deferred.** `CreateEnvironment` already accepts an
[existing Identity UID](../controlplane/environments/internal/service/SPEC.md#caller-and-object-authorization)
that other Environments use. Decide who may name or delegate a shared
[Identity](identity_and_kubernetes_accounts.md#identity-lifetime). Review native and unbound
creation with `SESSION_IDENTITY_CONTRACT` and `ENVIRONMENT_IDENTITY_BINDING_DESIGN`.
Verify controller rendering, admission, History and public projections agree across Environments.
Preserve [paged discovery](../controlplane/environments/internal/service/service.go) and fence
same-name replacements by UID. Naming an Identity creates no grant. Existing grants follow
that Identity into every Environment acting as it.

### `ENVIRONMENT_TEMPLATE_CATALOGUE_DESIGN` — whether agents can read named launch configurations

**Undecided, deferred** (operator, 2026-12-28). Named launch configurations live in the app's presets.
Decide whether agents and the CLI also get a list they can read. If so, choose its owner and how it is
published. Callers would copy a configuration into a full spec; `CreateEnvironment` never takes its
name.

### `ENVIRONMENT_MANAGEMENT` — dedicated environment tools and creation

**Deferred. Requires `ENVIRONMENT_SHARED_IDENTITY`.** Environment and Volume
Actions exist, with creation and deletion behind operator approval in staging. The
[unified API plan](unified_environment_api.md) owns caller-authorized creation and builder use.
Here, implement the remaining [approved workflow and recovery cases](session_delegation_workflows.md#accepted-choices-2026-10-31)
over shared domain code. Include backend reads and CLI without the app. Track any remaining
Action-only interfaces. Preserve exact caller UID, configuration and separate creation and Action keys.
Recover unknown outcomes without replay. Never infer a legacy caller's incarnation.

### `AGENT_LAUNCH_POLICY_DESIGN` — Environment launch and delegation policy

**Later decision for different privileges.** Review [assignment, reply and revocation](service_and_storage_boundaries.md#who-may-delegate-work-to-another-agent)
and [effective launch limits](multiagent_communication.md#environment-session-discovery-and-provisioning).
Choose policy owners and audit records before adding tables. Separate Environment isolation from
co-resident Sessions. Opening a Session as part of launch adds `THREAD_CREATE_AUTHORIZATION`.

Review the operator's October 2026 questions.

- Should requested messaging become the default? Compare an explicit `send_inbox_message` grant on the
  new worker's Identity with no default. Preserve the current opt-in until review.
- Which launch configurations, PolicySets and tags may a launcher assign, to how many workers?
  Compare per-launch approval with explicit `bind`-like rights. Could an orchestrator without
  GitHub access assign `common-github-read`? Keep [spend limits](session_delegation_workflows.md#budget-and-broader-policy-boundaries)
  separate.

### `AGENT_ENVIRONMENT_LAUNCH` — constrained agent-requested launch

**Blocked on launch policy, except launching as the caller's own Identity, which the
[next goal](unified_environment_api.md#first-milestone-run-a-command-from-mcp-in-agentplane-staging) covers.** Enforce the reviewed
effective spec and delegation server-side. Test allowed and forbidden launch parameters and
concurrent retries. Reuse the EnvironmentService create path and shared inventory. Launch alone
does not grant history read, messaging, credentials or execution of another principal's Actions.

### `AGENT_IDENTITY_PROVISIONING` — let agents request new Identities and permissions

**Later; operator, 2026-12-28.** Deleting `launch_sandbox` leaves agents no way to give a worker its
own Identity. Until this lands, a worker runs as an existing Identity and holds all its permissions.

- **Create an Identity.** PolicyService `CreateIdentity` and `DeleteIdentity` are Actions
  ([#29292](https://github.com/agentydragon/ducktape/pull/29292)). An agent's own Identity can't make the write,
  so the agent asks Rai to approve it; it then runs as the operator's Identity, which holds `admin {policy}`
  ([`NAMED_IDENTITY_ACTIONS`](#named_identity_actions--actions-run-as-the-identity-the-request-names)).
- **TODO: bind permissions.** Use the existing
  [grant Action](../policy/SPEC.md#granting-and-revoking-permissions).
- **TODO: give the requester access to the worker.** Use ordinary [Session access](../policy/client/sessionaccess/README.md)
  and Environment grants, requested explicitly. Do not rebuild launcher grants. Decide when they end.
- **TODO: clean up.** Decide who removes an Identity whose launch failed or whose worker is gone.

Prefer separate generated Actions over one that does every step, so each approval and retry covers
one change. Decide if one approval can cover a group of them.

**Exit:** through MCP, an agent creates an Identity, binds an approved PolicySet, launches a worker as
it and drives its Session. Unapproved PolicySets are refused, and access ends on revocation.

### `RUNNER_HARNESS_OBJECTS_DESIGN` — decide process diagnostics and placement policy

**Placement decision remains open; lifecycle ownership approved (operator, 2026-10-17).** The runner
owns harness processes. The Environment page shows [provisional process and Session diagnostics](../docs/runner_delivery_and_harness_design.md#runtime-lifecycle);
their exact shape may change. No public process
kill/restart API is introduced. Decide placement/store policy separately; expose a store API only if
its public need is selected.
Use the merged Codex multi-thread test and Claude's separate-store single-root characterization
alongside `HARNESS_IDENTITY_DESIGN` and the [pinned child evidence](../env/native/docs/child_sessions.md); do
not assume one Agentplane Session is one process, one persisted store, or one native conversation, or
that every discovered child is independently controllable. Native delegation with root-only output is
merged; child Session projection remains
[deferred](task_freezer.md#native_subagent_threads--as-linked-agentplane-threads).

Refine process diagnostics and per-Session projections as needed for introspection. Process placement
and allocation remain internal, without a public create-Session-on-process API or refusal. Specify
which options and status belong to the process incarnation, persisted store and public Session;
include concurrency, cancellation and failure/restart behavior.
Compare two coherent alternatives: one fixed harness type and persisted store per Runner, with the
process lifecycle coupled to that Runner; or multiple processes and stores per Runner, each
potentially serving multiple Sessions without an arbitrary same-type restriction. Do not retain the
hybrid of one process at a time switching among per-Session stores: it retains store routing while
also forbidding mixed harnesses. A fixed store resolves Session-to-store ambiguity but raises shared
store isolation and concurrency questions and sacrifices mixed Codex/Claude Sessions in one
Environment/Runner. Once support for N>1 processes/stores exists, a same-type-only rule adds little
architectural simplification; resource limits and proven harness capabilities still constrain actual
use. Restricting to one later is easier than adding multi-harness identities and routing later; treat
that as a modest migration-flexibility advantage, not a decision.
Use measured interactive-multiplexing and native-child evidence; read-only/discoverable children do
not prove independent interactive control. Reclaiming or replacing a process must account for every
hosted Session; interrupting one turn must not affect another Session.
Codex already runs one app-server and store per Runner, and Claude one process per Session
([harness process design](../docs/runner_delivery_and_harness_design.md#harness-process-store-and-session-identity));
the recommendation covers what remains open around them.

Central sampling through Environment executors is the opt-in
[central sampler](../sampler/README.md), which coexists with local modes. It does not gate
the current placement decision or separate tool memory containment.

Deliver a recommendation and proposed API shape for review; implementation and migration/retirement
nodes follow only if selected. This does not unfreeze the broader runner durability redesign or
authorize native-subagent implementation.

## 4. VM environment phases

[Fresh VM trials](../controlplane/environments/docs/vm_environments.md#fresh-vm-trial-readiness) may proceed independently of
the [remaining KubeVirt gates](kubevirt_environments.md) and this unranked work. Local Bazel in
current agent containers remains unauthorized. Keep [runner control](../docs/runner_control.md)
separate from command durability and the runner journal, whichever end initiates the connection.

```mermaid
flowchart LR
    ENVIRONMENT_SUSPEND_MODES_DESIGN[Decision: distinct suspend and resume modes]
    VM_RAM_SUSPEND[Unscheduled: suspend a VM to disk with its RAM]
    ENVIRONMENT_SUSPEND_MODES_DESIGN --> VM_RAM_SUSPEND
    VM_CONSOLE_DEFERRED_ATTACH[Unscheduled: attach the console when a starting VM becomes attachable]
    VM_INTRA_ENVIRONMENT_HARDENING[Deferred: optional intra-Environment process/state hardening]
    RUNNER_LAYERING_VM[Paused: slim VM runtime, section 7]
    STATE_VOLUME_BLOCK -. related .-> VM_RAM_SUSPEND
    LOCAL_BAZEL[Unscheduled: bounded local Bazel client in VM]
```

### `VM_INTRA_ENVIRONMENT_HARDENING` — optional process and state hardening inside one Environment

**Deferred, nonblocking.** Sessions share the Environment's files, credentials and process
trust. [Guest UIDs](../controlplane/environments/docs/vm_environments.md#guest-resource-controls) and harness cgroups for
limits and teardown provide no per-Session isolation. Revisit Runner-private state,
sibling stores and tool-child access separately on a product requirement, incident
or decision under `RUNTIME_STATE_EXPOSURE_DESIGN`.

### `ENVIRONMENT_SUSPEND_MODES_DESIGN` — distinguish Environment suspend operations

**Decision; operator direction, 2026-11-04.** Design distinct suspend/resume operations for a
cold stop such as removing the Pod or VM and a memory-preserving VM suspend. Decide their API and
status, capabilities and unsupported-mode behavior, selection and authorization, idle/wake policy,
quiesce and journal boundaries, fencing, recovery and failure behavior. Specify what can be proved
about processes, terminals, memory, workspace, control connections and credentials after each mode;
never claim a resource survived or was lost without evidence. Coordinate with `VM_RAM_SUSPEND`,
`AGENT_RESUME_NOTICE` and the [control ADR](../controlplane/docs/adr_environment_session_control.md#d3-quiescing-is-one-operation-names-say-which-stage-an-environment-is-in).
Existing cold-stop behavior and bounded notices about it can proceed independently. A
memory-preserving mode must not reuse the current final seal contract without resolving how the
running harness and journal resume safely.

**Exit:** reviewed cold-stop and memory-preserving examples, observable outcomes and ownership,
including failed/interrupted suspend and reconnect. This decision alone selects no VM mechanism.

### `VM_RAM_SUSPEND` — suspend a VM to disk with its RAM

**Optional, blocked on `ENVIRONMENT_SUSPEND_MODES_DESIGN` (operator, 2026-10-13).** Resolve
how a live harness and its journal resume before sealing. Compare KubeVirt dumps and snapshots
for actual RAM restore. Test compatibility with [both virtiofs mounts](../controlplane/environments/docs/vm_environments.md#guest-and-storage)
and any future `STATE_VOLUME_BLOCK` attachment. Check process and memory continuity, clock repair,
runner control reconnect and credential refresh. Keep cold stop/start where unsupported.

### `VM_CONSOLE_DEFERRED_ATTACH` — attach after VM startup makes the console available

**Unscheduled; lower priority, operator report 2026-10-15 PDT.** During VM startup the console tab
can show `Kubernetes answered 400` and remain disconnected. Treat a not-yet-attachable VM as waiting
and attach when its lifecycle signals readiness, without reopening the tab. Distinguish startup
from authorization failure, deleted VM, and another attached client; clean up on tab exit and never
open competing connections. Keep the existing read-only/no-replay contract. Test the unavailable
→ attachable transition and cancellation; do not add a periodic polling loop or bigger timeout.

Control design: [ADR](../controlplane/docs/adr_environment_session_control.md).

### `LOCAL_BAZEL` — bounded local client in a VM

**Unscheduled.** The staging VM preset already provides 8 GiB, one vCPU and explicit byte
budgets. Wire Bazelisk, storage and authenticated RBE/cache/BES; bound the client's CPU/memory/disk
usage and cleanup. Inspect actual launcher requests/limits, namespace usage and eligible-node
capacity, including KubeVirt overhead. Run a representative build/test with the client inside the
VM and actions remote, without guest OOM; check cancellation/cleanup while the harness stays
responsive. Record useful sizing evidence in VM documentation. Installed tools and working hosted
builds do not authorize local Bazel in agent containers. Further guest slimming is independent of
this acceptance.

### Environment filesystem layout

On 2026-12-17 the operator reported three Pod evictions on `optiplex` in 30 hours.
Scratch checkouts filled the 20 GiB `/tmp` on the kubelet partition.
Use one layout across Pod and KubeVirt. Keep harness state on its own
claim, agent files in visible workspace directories, and ordinary temporary files in
`/tmp`. No nested mounts or mounts at `/home`. Share only what each container needs.
See [current paths](../controlplane/environments/docs/environment_storage.md#agent-paths).

```mermaid
flowchart LR
    ENVIRONMENT_LAYOUT_DESIGN[Decision: one filesystem layout for Pod and VM]
    WORKSPACE_MOUNT_UNNEST[Mount the workspace claim outside the state claim]
    HOME_AND_SCRATCH_LAYOUT[HOME and scratch on the workspace claim; small /tmp]
    RUNTIME_STATE_EXPOSURE_DESIGN[Decision: which processes see which Runtime and harness state]
    ENVIRONMENT_LAYOUT_DESIGN --> WORKSPACE_MOUNT_UNNEST
    ENVIRONMENT_LAYOUT_DESIGN --> HOME_AND_SCRATCH_LAYOUT
    WORKSPACE_MOUNT_UNNEST -. sequencing hold: final workspace path .-> HOME_AND_SCRATCH_LAYOUT
    RUNTIME_STATE_EXPOSURE_DESIGN -. related .-> VM_INTRA_ENVIRONMENT_HARDENING
    STATE_VOLUME_BLOCK -. related attachment change .-> WORKSPACE_MOUNT_UNNEST
```

### `ENVIRONMENT_LAYOUT_DESIGN` — one filesystem layout for Pod and VM

**Operator decision.** Approve a path table per backend and a policy for retained Sessions.

- Prefer `/workspaces` for both backends. [Runtime](../env/runtime/session/manager.go) rejects
  retained working directories under the old `/state/workspaces` prefix after a move.
  Accept that loss of access for disposable staging Sessions (recommended) or map the
  prefix for one release. Preserve the [legacy VM hold](vm_block_storage.md#retained-legacy-vm).
- Choose a visible workspace `HOME` per Environment or per Session. Locate harness directories,
  caches and credentials explicitly when moving guest homes off the state claim.
- Size the Pod `emptyDir` (1–5 GiB suggested) and VM tmpfs. Decide whether to set `TMPDIR` to larger workspace scratch and how to clean it.

### `WORKSPACE_MOUNT_UNNEST` — mount the workspace claim outside the state claim

**Blocked on `ENVIRONMENT_LAYOUT_DESIGN`.** Mount the workspace claim at the chosen path in Pod
containers and the KubeVirt guest, with no claim mounted inside
another. Move `WORKSPACE_ROOT`, Runtime `workspace_root`, launch presets, the app catalog and system
tests together. Apply the retained-Session choice.
**Exit:** generated manifests and guest configuration show no nested claim mounts. Pod and VM
system tests start Sessions under the new root.

### `HOME_AND_SCRATCH_LAYOUT` — agent home and scratch on the workspace claim

**Blocked on `ENVIRONMENT_LAYOUT_DESIGN`; lands after `WORKSPACE_MOUNT_UNNEST` so paths move
once.** Remove the `/home/runner` `emptyDir`. Set `HOME` (and `TMPDIR` if the decision keeps it) in
both workload containers and the harness environment, to visible directories on the workspace
claim. Shrink the Pod `/tmp` `emptyDir` to the chosen size; give VMs the chosen
`/tmp`. Supersedes #25649.
**Exit:** large agent scratch (checkouts, Bazel output bases) lands on the workspace claim in both
backends. A Pod's node ephemeral-storage use stays within the `/tmp` limit under an ordinary
coding Session.

### `RUNTIME_STATE_EXPOSURE_DESIGN` — which processes see which Runtime and harness state

**Unscheduled decision (operator, 2026-12-17).** The isolated Pod executor mounts the
workspace and cannot access the state claim. Claude tools in `environment-runtime` can read
and write `/state`, including journals, the COSI store, `CODEX_HOME` and every Session's Claude config. Claude
Sessions and the shared Codex app-server see sibling state. Guest homes also sit on `/state`.

Choose whether to route Claude tools through the executor, give harnesses private mount
namespaces or retain Environment-wide trust. Decide which processes see which state on each
backend, confirm or reopen `VM_INTRA_ENVIRONMENT_HARDENING` and name any implementation work.

## 5. Independent UI and narrowly scoped service work

These candidates need no multiagent or VM decision. Any implementation that turns out to require
App and History database changes requires its own migration safety review.

```mermaid
flowchart LR
    CLAUDE_CODE_WEB_BRIDGE[Unscheduled: a frontend for Claude Code web sessions]
    SESSION_LAUNCH_FRICTION[Alongside: fewer clicks on reused environments]
    ENVIRONMENT_BULK_DELETE[Unscheduled: delete selected Environments]
    ENVIRONMENT_KUBERNETES_PLACEMENT[In flight: a node selector in an Environment spec]
    SERVICE_CALLER_METHOD_MAP[In flight: one map of callers to RPCs]
    SERVICE_OPERATORS_REMOVAL_DESIGN[Unscheduled: design removal of service operators]
    WAKE_ON_MESSAGE_REVIEW[Decision, unscheduled: reconsider automatic wake on send]
    DATABASE_READER_DESIGN[Design: whether to restore read-only database access]
    ACTION_PRESENTATION_ANNOTATIONS[Unscheduled: proto annotations for common Action presentations]
    NAMED_IDENTITY_ACTIONS[In flight: Actions run as the named Identity, then retire the Action Service profile]
    AGENT_THREAD_LIFECYCLE[Unscheduled: agents create, close and leave Threads]
    VM_STARTUP_LATENCY[Later: measure production VM startup]
    ACTION_SURFACES_DESIGN[Decision: where and in what states Actions render]
    EGRESS_RELAY_RENAME[Deferred: rename egress sidecar to relay]
    EGRESS_CREDENTIAL_TRANSPORT_DESIGN[Decision: credential upstream schemes and ports]
    RUNNER_HARNESS_DELIVERY_DESIGN[Decision: decoupled harness delivery]
    K3S_BUNDLED_SERVICES_SPIKE[Unscheduled: measure bundled control-plane services]
    KUBERNETES_DECOUPLING_DESIGN[Decision, unscheduled: how far to decouple from Kubernetes]
    KUBERNETES_DECOUPLING_DESIGN -. related test-weight options .-> K3S_BUNDLED_SERVICES_SPIKE
    HELD_PAGE_TITLES[Unscheduled: revisit Session, Thread, Environment and Identity headers]
    DOCKABLE_PANES[Unscheduled: dockable panes in the web app]
    ACTION_SURFACES_DESIGN -. related .-> DOCKABLE_PANES
    NOTIFICATION_PRESENTATION[Blocked: compact notification rendering, section 2]
    ACTION_SURFACES_DESIGN -. related .-> NOTIFICATION_PRESENTATION
    BUILD_BOX_BAZEL[Unscheduled: build Environments can run Bazel]
    BUILDBUDDY_KEY_FROM_SECRET[To do: give agents the BuildBuddy key through Kubernetes]
    PLATFORM_SERVICE_NAMES_DESIGN[Decision, unscheduled: reserved sidecar names for platform services]
    PLATFORM_SERVICE_ROUTING_DESIGN[Decision, unscheduled: direct platform access vs central egress]
    PLATFORM_SERVICE_NAMES_DESIGN -. related naming and transport choices .-> PLATFORM_SERVICE_ROUTING_DESIGN
    SERVICE_ENDPOINT_REGISTRY_DESIGN[Unscheduled: consider one place holding service endpoints]
    SERVICE_ENDPOINT_REGISTRY_DESIGN -. related lookup and transport choices .-> PLATFORM_SERVICE_ROUTING_DESIGN
    SESSION_RUNTIME_MODEL_DESIGN[Decision, unscheduled: Sessions, harness placement and execution attachments]
    AGENT_AUTHORED_CONVERSATIONS_DESIGN[Decision, unscheduled: conversations agents act on through tools]
    AUTHORED_THREAD_SEARCH[Low priority: search all accessible Threads]
    THREAD_MESSAGE_WIDGETS[Unscheduled: interactive widgets in Thread messages]
    AUTHORED_THREAD_WINDOWED_STREAM[Unscheduled: stream an authored Thread's window like History]
    WORKER_TO_WORKER_THREADS[Unscheduled: consider Threads for worker-to-worker messages]
    WORKER_TO_WORKER_THREADS -. related .-> AGENT_AUTHORED_CONVERSATIONS_DESIGN
    STRUCTURED_TOOL_OUTPUT[Unscheduled: tool results as ordered text and image parts]
    STRUCTURED_TOOL_OUTPUT -. multi-block output .-> CODEX_CODE_MODE_CELLS[Unscheduled: Codex code-mode cells as runner items]
    SAMPLER_READ_LOCKS[Conditional: shorten transcript loads under lock]
    CENTRAL_SAMPLER_STREAM_LAG[Remeasure provider streaming through the UI]
    SAMPLER_OPENAI_INCREMENTAL_INPUT[Blocked: stored HTTP rate limit and subscription proxy evidence]
    SAMPLER_RESPONSES_WS_LANES[Unscheduled: evaluate WebSocket lanes and forks]
    SAMPLER_RESPONSES_WS_LANES -. a forked lane could carry it .-> CENTRAL_SAMPLER_BACKGROUND_COMPACTION
    SESSION_FORK[Unscheduled nice-to-have: branch a Session into a new Session]
    SAMPLER_ANTHROPIC_MIDTURN_EFFORT[Unscheduled: Anthropic effort changes at the next tool-result step]
    SAMPLER_LANGFUSE_COVERAGE_DESIGN[Decision, unscheduled: Langfuse for calls LiteLLM does not trace]
    LITELLM_WS_FRAME_METADATA[Unscheduled: upstream per-frame metadata for LiteLLM WebSocket turns]
    LITELLM_WS_FRAME_METADATA -. one answer for WebSocket steps .-> SAMPLER_LANGFUSE_COVERAGE_DESIGN
    AGENTPLANE_OFF_LITELLM[Unscheduled: consider moving Agentplane off LiteLLM]
    AGENTPLANE_OFF_LITELLM -. own Langfuse traces .-> SAMPLER_LANGFUSE_COVERAGE_DESIGN
    CENTRAL_SAMPLER_PROMPT_COMPACTION[Unscheduled: client-side compaction prompt for routes without server compaction]
    CENTRAL_SAMPLER_COMPACTION_HEADROOM[Unscheduled: compact long tool loops before output starvation]
    CENTRAL_SAMPLER_BACKGROUND_COMPACTION[Unscheduled: compact a prefix while sampling continues]
    CENTRAL_SAMPLER_BACKGROUND_REPLAY[Unscheduled: verify retained turns on each provider route]
    CENTRAL_SAMPLER_BACKGROUND_COMPACTION --> CENTRAL_SAMPLER_BACKGROUND_ROLLOUT[Unscheduled: enable a verified route]
    CENTRAL_SAMPLER_BACKGROUND_REPLAY -->|per route| CENTRAL_SAMPLER_BACKGROUND_ROLLOUT
    CENTRAL_SAMPLER_DRAIN_BUDGET[Unscheduled: consider longer sampling drain]
    AGENT_JSON_PERSISTENCE[Unscheduled: preserve remaining opaque JSON inputs]
    CENTRAL_SAMPLER_DYNAMIC_TOOLS[Deferred: dynamic tool definitions when needed]
    CODE_MODE_POOL_ACTIVATION[In flight: run Code Mode cells in the owned pool]
    CODE_MODE_ASYNC_HELPER_NAMES[Unscheduled: rename storage helpers if models keep omitting await]
    SAMPLER_PARALLEL_TOOL_CALLS[Unscheduled: one parallel tool call policy across API styles]
    AGENT_GENERIC_RPC_TOOLS[Unscheduled: consider generic gRPC tools for agents]
    AGENTPLANE_RPC_TO_GRPCURL[Unscheduled: consider switching agentplane rpc to grpcurl]
    CLAUDE_REMOTE_EXECUTION_SPIKE[Stale PR: gated native Claude remote tools]
```

### CI cost and Session resilience

The following TODOs are independently ready unless a prerequisite is named. The CI reports
can feed `DAILY_CI_AGENT` without waiting for scheduled wake. Use the
[test tiers](../docs/test_tiers.md) when choosing a fixture.

- **`CI_CRITICAL_PATH` — profile PR latency.** Sample a documented range of BuildBuddy PR
  invocations. Rank targets separately by wall time on the critical path and total executor
  time. Separate queueing, image builds, fixture startup, test bodies, teardown and retries
  where measured; flag unknowns. Publish reproducible queries and a before/after measurement
  for the largest actionable contributor.
- **`CI_FLAKE_REPORT` — expose retries hidden by green builds.** Produce a rolling report
  by target, shard and failure signature, with attempt counts, affected invocations, failure
  fractions and retry cost. Check against a known fail-then-pass run and a permanent failure;
  distinguish cancellations and intentional repeated runs.
- **`BROWSER_FIXTURE_COST` — account for thread browser timeouts.** Measure database, app
  and browser startup, per-case time and teardown separately. Reproduce the case where all
  pass markers precede the target timeout. Compare repeated runs before and after reducing
  the dominant cost, preserving isolated logins, storage and databases across cases.

### Session navigation and operator recovery

- **`HISTORY_LARGE_SESSION_READS` — verify compact turn navigation.** Use
  [`ListSessionTurns` and bounded event reads](../history_service/api/history_service.proto)
  on a long synthetic Session with tool output, removed ranges and settlements. Find operator
  requests and replies without scanning every delta or mistaking inbox notices for instructions.
  Verify access checks on both reads.
- **`SESSION_ATTACH_GUIDANCE` — verify destination selection.** Exercise the
  [Thread picker](../frontend/sessions/page.tsx) with two ready hosts of
  the same Identity and different stores. Check that only the matching
  HarnessStore is offered. With no match, check the mount guidance and absence
  of native conversation IDs. Keep [restore checks](../controlplane/session_dispatcher/dispatcher/attach.go)
  authoritative if the destination changes after selection.
- **`SESSION_HANDOFF_RECOVERY` — verify legacy History transfer.** Lose the destination before
  and after transfer and retry against the pinned target. Check one History writer, unchanged
  retained events and no duplicate delivery. Preserve the
  [close and archive fence](../controlplane/session_dispatcher/internal/store/admission.go).
- **`SESSION_HANDOFF_TARGET_LOSS` — decision before retargeting.** If the reserved destination
  is permanently lost, keep the reservation or allow an explicit recovery to another host?
  Keep retargeting disabled until the old writer can be fenced and the transferred state verified.
- **`CENTRAL_SETUP_BEFORE_READY` — don't block a Session whose setup never started.** Staging,
  2026-12-31: a central Session created ~1 min after its Environment, before the Pod was Ready.
  The Dispatcher reported `REQUIRED_ENVIRONMENT_AVAILABLE` and `WAKE_STATE_NOT_NEEDED`. Setup's
  first executor call, `EnsureSession` in
  [`prepareWorkspace`](../sampler/internal/executor/executor.go), got `Unavailable` "Environment
  Runtime control route is unavailable" before any process started.
  [`settleSetup`](../sampler/internal/sessionstore/execution.go) then recorded
  `SETUP_STATE_INTERRUPTED` and blocked the queue for good: the first input failed "session is
  blocked", and the same spec succeeded in a new Session once the Environment was Ready. Keep
  never replaying a setup that may have started its script. A definite refusal before the setup
  process starts has no effect to replay: wait for readiness or retry it. Exit: a test where the
  executor refuses until the Environment is Ready; setup runs once and the first input is
  delivered; a failure after the process starts still blocks.
- **`ACTION_PROFILE_ADMISSION_REFUSALS` — decision: write Actions whose receiver refuses
  `action_service`.** Staging, 2026-12-31, each approved by the operator: `sessions/CloseSession`
  twice (the Session stayed `ADMISSION_OPEN`) and `environments/SuspendEnvironment` twice on a
  settled Pod (09:22 and 09:30 UTC). All four ended `EXECUTION_OUTCOME_UNKNOWN` within ~25-50 ms.
  Read from code, not logs. The Dispatcher's `controlRule`
  ([`server.go`](../controlplane/session_dispatcher/component/server.go)) admits Identity SVIDs
  and only the App among services. Environments grants `SetEnvironmentWakeOnSend` and
  `SetEnvironmentIdleSuspend` only to managers
  ([`environment_service_grants.py`](../../cluster/cdk8s/agentplane/environment_service_grants.py)),
  which staging sets to the App alone
  ([`environment_controller.py`](../../cluster/cdk8s/agentplane/environment_controller.py)).
  (`SuspendEnvironment` now also admits `service_operators`, which hold the Action Service.)
  Both rules refuse the Action Service's own principal in the admission interceptor, while
  create, delete, Volume, Identity-binding, pool, suspend and resume writes admit it through
  their own caller lists.
  - **Grants.** Should these receivers admit the Action Service principal, or should the
    catalog stop offering `action_service` there? Recommend admitting it for
    Close/ReopenSession and the two Environment settings writes. `SubmitInput`, `SuspendEnvironment`,
    `ResumeEnvironment` and `DeleteEnvironment` already admit it, and these writes do less.
  - Finding the other offered-but-refused writes belongs with
    [`SERVICE_CALLER_METHOD_MAP`](#service_caller_method_map--one-map-of-callers-to-rpcs).

### `SERVICE_CALLER_METHOD_MAP` — one map of callers to RPCs

**In flight; the Environments worker, reported by the dispatcher thread 2027-01-01 10:55 UTC.** Requested by the operator on 2026-12-28.
Review the smaller direct service caller lists in Policy, History,
Sampler and Dispatcher. Where a list still grants several RPCs together, use a map from caller to
allowed gRPC methods. Use the deployed [EnvironmentService caller map](../controlplane/environments/SPEC.md#environmentservice-listener)
as the reference. Wake and explicit resume authority remain separate.

Keep direct service authority separate from delegation: each receiver's `service_delegation` covers
its Action methods and still checks the effective Identity's grants. Refuse unknown method names at
startup. For each remaining service, add the reader, switch its settings writers, then remove the
lists after the rollout gate. Step 4 of [`NAMED_IDENTITY_ACTIONS`](#named_identity_actions--actions-run-as-the-identity-the-request-names)
removes the Action Service's rows from these lists; a map written before then carries those rows over.

**Exit:** granting a service caller an existing RPC changes one settings entry. Denied callers,
unknown methods and direct use of a delegated-only method are tested.

### `SERVICE_OPERATORS_REMOVAL_DESIGN` — how to remove service operators

**Unscheduled.** Rai, 2026-12-31 12:12 UTC: “I think the "service operators" one might be due to
figure out how to get rid of”.

The [lifecycle policy](../controlplane/environments/lifecycle/SPEC.md) lets directly authenticated
services in `service_operators` resume a requested stop and omit the resume token. The
[App Resume button](../frontend/environments/client.ts) sends the Environment UID without a
token, and [staging settings](../../cluster/cdk8s/agentplane/environment_controller.py) list both
the App and Action Service. Trace which approved Actions and other callers actually depend on
each privilege. Compare requiring the normal target-bound token and a separate explicit grant
to resume a requested stop with retaining the existing operator path. Prefer separating the two
privileges if the operator workflow can still express a fresh intent. Related:
[`SERVICE_CALLER_METHOD_MAP`](#service_caller_method_map--one-map-of-callers-to-rpcs).

**Exit:** Rai records a replacement or decides to keep the setting, with the affected callers
and how the design preserves requested-stop and stale-token checks.

### `WAKE_ON_MESSAGE_REVIEW` — whether automatic wake on send is worth keeping

**Unscheduled decision.** Rai, 2026-12-31 12:12 UTC: "the wake on message behavior might be not
worth the complexity and sweat it's been taking for us to implement".

Inventory which workflows rely on automatic wake when queued work arrives. Compare their benefit
with the cost of maintaining `wake_on_send`, `wake_service_callers`, per-requester budgets, and the
distinction between idle suspension and a requested stop. Compare keeping the behavior, keeping a
narrower form for demonstrated uses, and leaving work queued until explicit resume. Prefer the
least complex option that preserves the workflows Rai wants. The existing
[`WAKE_ON_DELIVERY_DESIGN`](#wake_on_delivery_design--whether-delivering-session-work-wakes-its-environment)
owns the replacement policy if automatic wake stays; this review decides whether it is worth
keeping in the first place. Related:
[`SERVICE_CALLER_METHOD_MAP`](#service_caller_method_map--one-map-of-callers-to-rpcs).

**Exit:** Rai decides whether to keep, narrow, or retire automatic wake, with the affected workflows
and the consequence for queued work recorded.

### `ACTION_PRESENTATION_ANNOTATIONS` — proto annotations for common Action presentations

**Unscheduled; operator, 2026-12-29.** Native Action renderers are keyed by their generated method
descriptor and decode with `fromJson` ([`rpc.ts`](../frontend/actions/rpc.ts)). Common cases could
later move to method options, such as a low-risk read approvable from its compact card. TypeScript
keeps the rendering, and a renderer may still supply its own decision predicate. No field-by-field
rendering language.

**Exit:** an annotated read gets card decision buttons without a hand-written decision entry.

### `DATABASE_READER_DESIGN` — whether to restore read-only SQL access to the service databases

**Unscheduled; operator, 2026-12-28.** The `agentplane_reader` login let a chosen agent query reviewed
tables in every service database. It was switched off because Jobs outside the owning services granted
its access, and one deadlocked a `sessions` deploy
([#28787](https://github.com/agentydragon/ducktape/pull/28787)). First settle who owns database roles
and how their permissions are managed. Then decide whether to restore it.

- **Need:** which diagnostics lack a service API. The
  [approval friction skill](../skills/approval_friction/SKILL.md) now needs direct `kubectl`.
- **Ownership:** recommended, CNPG creates the role and each service's migrations grant its tables.
  [#28825](https://github.com/agentydragon/ducktape/pull/28825) did this, closed unmerged; its
  migration numbers are stale. A missing role would then stop a service from starting on a fresh database.
- **Exclusions:** keep browser sessions, OAuth tokens, state and verifiers, and Web Push keys and
  endpoints unreadable, with a test on the migrated schema.

Until then [CNPG](../../cluster/cdk8s/agentplane/database.py) keeps the role without login, because the
databases still hold its grants.

**Exit:** the reader is restored under the chosen ownership, or its grants are revoked in every
database and the role is dropped.

### Agent-facing RPCs

**Operator request, 2026-12-28.** Let agents complete routine work via Actions without a shell.
Start with the [prioritized RPC inventory](agent_rpc_actions.md). Existing delegated groups can
proceed independently of the bridge refactor.

#### `NAMED_IDENTITY_ACTIONS` — Actions run as the Identity the request names

**In flight; the Identity worker, reported by the dispatcher thread 2027-01-01 10:55 UTC.** Rai, 2026-12-31 14:08 UTC:
"The whole "run as service" thing will go away. Actions service will stop offering sending rpcs as its own
identity and will only allow acting as admin identity." The operator's card at 14:12 UTC: the request names the Identity
it runs as, the caller's own by default, and only a person signed in with that Identity's login approves it
([execution profiles](../action_service/README.md#execution-profiles)).

1. **Step 3, finishing.** Each receiver honors `admin {S}` on delegated Actions, and staging offers named
   approval ([#29742](https://github.com/agentydragon/ducktape/pull/29742)). Left: one canary named write
   that Rai approves on its card.
2. **Step 4: retire the Action Service profile.** Update the guides, stop offering the `action_service`
   profile, then remove each receiver's by-name `ACTIONS_URI` admissions in one settings PR per service,
   each after the previous one is live. Then delete the code paths and `EXECUTION_PROFILE_MODE_ACTION_SERVICE`.
   Every receiver keeps its `service_delegation` actor, through which approved Actions run.

Step 4 ends the Action Service's own service authority on these receivers, so per-RPC limits on it are moot.
Agents asking Rai for what they can't do themselves name the operator's Identity. The one hand-written Action,
`history_wait/wait_for_turn`, keeps both profiles. Operator, 2026-12-31: "I don't like history wait
as a thing hence why I don't want to fossilize it into a rpc at least yet".

Without `admin`, receivers still refuse delegated PolicyService writes and `SetEnvironmentIdentity`. Operator,
2026-12-31: "For now hold off on adding the grants that don't yet exist." Volume writes for `claude-ai` are
[`CLAUDE_AI_VOLUME_POOL`](#mcp-pod-milestone).

**Exit:** no Action calls a receiver with the Action Service's own authority. A staging settings test shows
`ACTIONS_URI` is a direct caller of no method an Action group exposes, and a named Action succeeds on each
service after its removal.

#### `AGENT_THREAD_LIFECYCLE` — agents create, close and leave Threads

**Unscheduled; operator, 2026-12-30.** `CreateThread`, `SetThreadClosed` and `RevokeParticipant`
stay operator-only for now. The operator wants to "consider experimenting with giving those
permissions to agents at some point later". Agents already post in Threads they belong to.

- **Own Threads:** create a Thread naming the caller as its agent, close or reopen Threads it
  belongs to, revoke only its own membership.
- **Create only:** closing, reopening and revoking stay operator-only.
- **Own plus Session create grant:** also create Threads for, and revoke, an Identity the caller
  holds `session_access.create` on.

Revocation can't be undone, so every option limits it to the caller's own membership. Each method
needs its `action` annotation and a membership check in its handler; the Thread Service's
`caller()` already tells the operator from an Identity.

### `ENVIRONMENT_BULK_DELETE` — delete selected Environments

**Unscheduled. No prerequisites.** Add row checkboxes and a **Delete selected** action to the
Environments page. Confirm the selected Environments together and show which deletions failed.
Test a mixed result: a denied deletion stays visible, and unselected Environments and replacements
with the same name are untouched.

### `ENVIRONMENT_KUBERNETES_PLACEMENT` — Kubernetes scheduling details in an Environment spec

**In flight: build go, operator 2027-01-02 09:47 UTC: "Send a PR adding node selector support"; a worker from
the dispatcher thread builds it.** 09:46 UTC: "Leave a task node to allow those k8s specifics to be given"; 09:39 UTC: "I expect it should be possible to make the rpc accept in Kubernetes specific
spec details things like node selector". `CreateEnvironment` carries no placement today:
[`KubernetesPod`](../controlplane/environments/api/environment_service.proto) has only resources, and the
deployment's [Pod setup](../../cluster/cdk8s/agentplane/environment_pod.py) sets no node selector, affinity or
tolerations. Add scheduling fields, starting with a node selector, to `KubernetesPod` and then `KubernetesVm`.
The controller applies them and refuses a key the setup already sets. The Environments settings list the labels
and values a caller may select, since agents call `CreateEnvironment` too. A node-local workspace Volume already
pins the Pod to its node, so a conflicting selector is refused. Changing it takes a suspend and resume.

Test an allowed selector on the Pod, a label outside the list, a key the setup sets, and a node-local Volume on
another node.

**Exit:** on staging, an Environment created with an allowed node selector runs on a matching node.

### `SESSION_LAUNCH_FRICTION` — fewer clicks to start useful work

**Selected alongside P0/P1; operator, 2026-10-30 PDT.** Make creating a Session on an existing
environment with its own working directory a short path with useful defaults. Preserve explicit
harness/model/access choices without requiring users to reconstruct ordinary settings each time.
Separate this flow from provisioning a fresh environment. Review the actual click path and
candidate UX first; do not require new agent/conversation entities to improve it.

Exit: the agreed common path needs fewer decisions/clicks and creates a useful Session in the chosen
directory, with intended defaults and override behavior visible. Include the normal visual review.

### `VM_STARTUP_LATENCY` — measure production time to a useful fresh VM Session

**Later; low priority, not wanted soon (operator, 2026-11-15 UTC); selected next on 2026-10-30
PDT.** First measure one ordinary staging `environment-vm` start using
the production NixOS guest on a KVM-schedulable node. The [prior-work audit](../debug/vm_startup_latency/2026_11_01_vm_startup_latency.md)
records the boot, image, and runner-disk improvements already shipped, and why the recent Debian/QEMU
system-test timings do not measure this product path. The staging [fresh VM acceptance](../controlplane/environments/docs/vm_environments.md#fresh-vm-trial-readiness)
currently records functional readiness but no durations.

Record the exact guest image digest, node, storage class, and naturally observed image/cache state.
Capture a warm follow-up on the same node/image if available; do not evict caches or discard state to
manufacture a cold start. Correlate retained Kubernetes object timestamps/events and launcher, guest,
Runner, and Session evidence across Environment request, PVC binding, VM/VMI scheduling and start, guest
boot, Runner readiness, and first safe useful Session action. If an essential phase is missing,
add only its smallest timestamp at the owning boundary. Keep test-fixture spans separate.

**Exit:** retain a phase timeline that identifies the critical path and states whether a product
bottleneck is demonstrated. If it is, propose one bounded change at the owning boundary, naming the
mechanism and preserving KVM scheduling, storage/state ownership, and Runner readiness
behavior; include matched same-image validation of the affected phase and first useful work. If no
phase dominates, or a naturally cold image state was unavailable, record that limit and stop without
choosing an image/layout redesign. Keep reusable environments supported. `RUNNER_LAYERING_VM` remains
paused and is not a prerequisite; `LOCAL_BAZEL` independently proves the VM-based coding workflow.

### `SESSION_RUNTIME_MODEL_DESIGN` — Sessions, harness placement and execution attachments

**Unscheduled decision** (operator, 2026-10-28 PDT). Review the
[Session model](session_environment_model.md) across colocated native
harnesses and the central sampler. Preserve [routing responsibilities](session_environment_model.md#role-boundaries-and-routing)
and public UUIDs. Review independently of execution and delegation work.

- Decide how callers observe logical reservation, setup, owner admission,
  harness readiness and uncertain creation. Can an authorized operator
  resolve [held commands](../controlplane/session_dispatcher/dispatcher/SPEC.md#opening-outcomes-and-dependent-commands)
  from durable evidence? Preserve cancellation and never replay uncertain effects.
- Review [shared-store recovery](session_environment_model.md#moving-a-shared-harnessstore)
  across host loss, partial handoff and concurrent wakes. Separate native
  continuation from optional central execution targets.
- Compare [actual backend capabilities](session_environment_model.md#one-model-different-constraints)
  before preferring external execution. Include context and skill delivery,
  partial output and recovery after JS host loss.

**Exit** — reviewed vocabulary, lifecycle and API examples for native CLI use,
shared hosts, restarts and zero, one or multiple central targets. Specify a
data-preserving transition. Implementation and live migration need separate review.

### `AUTHORED_THREAD_SEARCH` — search beyond loaded Threads

**Low priority, unscheduled.** Find a message in an older Thread without paging through
the list. Start with text search; consider embeddings only if matching by meaning adds
value. Verify that a result opens the matching message and that snippets and titles
respect Thread access, revocation and operator-private titles.

### `THREAD_MESSAGE_WIDGETS` — interactive widgets in Thread messages

**Unscheduled; Rai, 2026-12-31 19:55 UTC:** “it would be nice to have ability for threads to embed
widgets for little things like buttons, stuff like Claude code ask user message tool or like embed
for an action that needs approval the agent suggests”. An agent could embed a button, a question
with choices, or a suggested Action request that a person can approve in place in an authored
Thread message. Related: [agent-authored conversations](#agent_authored_conversations_design--conversations-agents-act-on-through-tools)
and [Action surfaces](#action_surfaces_design--where-and-in-what-states-actions-render).

### `AUTHORED_THREAD_WINDOWED_STREAM` — stream an authored Thread's window like History

**Unscheduled.** Replace [paged `ReadThread` then `WatchThread`](../frontend/threads/message_sync.ts)
with one stream for the requested window and its changes. Follow the [stream conventions](../docs/grpc_services.md#watch-and-follow-rpcs)
and compare [History sync](../docs/session_view_sync.md). Verify opening a large Thread reads only
that window, out-of-window edits stay off the stream and reconnect resumes without rereading it.

### `WORKER_TO_WORKER_THREADS` — consider Threads for worker-to-worker messages

**Unscheduled; operator, 2026-12-31 11:18 UTC:** "consider maybe having worker-to-worker
communication be Threads". Today one Session messages another through the recipient's
[Dispatcher mailbox](../controlplane/session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes),
and nothing of it is a [Thread](../thread_service/README.md). Compare posting to a Thread the
workers subscribe to, with delivery per `THREAD_DIRECT_INBOX_DELIVERY`. Review alongside
`AGENT_AUTHORED_CONVERSATIONS_DESIGN`.

### `AGENT_AUTHORED_CONVERSATIONS_DESIGN` — conversations agents act on through tools

**Operator review, unscheduled.** Should authored messages become the primary interface for
participating Sessions? Decide per harness from the [trial](thread_spike.md). Measure missed
replies and edits, recovery after delivery gaps and dependence on History for ordinary work.

- Review participants, authorization, attribution, edit history, notification retries and
  [navigation](../x/feedback/thread_feedback.md). Decide whether the [standalone service](../thread_service/README.md)
  should stay independent. Keep membership and messages independent of Session lifetime.
- Preserve standalone and background Sessions. Closing preserves continuation and execution
  evidence. [Explicit Session deletion](service_and_storage_boundaries.md#delete-one-session-by-id)
  must leave the Thread intact.

Return an incremental UX and migration proposal. Changing defaults, tool access and
[Journal storage](#journal_representation_design--history-as-stored-journals) require separate decisions.

### `STRUCTURED_TOOL_OUTPUT` — tool results as ordered text and image parts

**Unscheduled.** Extend ordered text and image results across harnesses. Use Claude's
[mixed PNG and text output](https://github.com/agentydragon/ducktape/pull/29296) as the
compatibility case. Verify part order through streaming, recovery, the History fold and Inspect
for both adapters. Preserve plain-text rows and sealed archives. Deploy compatible readers
before enabling writers for any new encoding.

### `CODEX_CODE_MODE_CELLS` — Codex code-mode cells as runner items

**Unscheduled; operator, 2026-10-21 07:11 UTC: "It would be nice if we could get the code mode also out of codex
app server for fidelity but I'm guessing that might not be trivial".** Surface Codex code-mode `exec` cells (the
script and what it emitted) as runner items. Codex app-server has no `SessionViewItem` for them, in 0.157.0 or on
`openai/codex` main at `c7234c11` (2026-10-21), and core emits the call output only to hooks, so the runner sees
only the nested `commandExecution`. Needs upstream support, or reading the rollout or the native frames. Multi-block
cell output likely needs `STRUCTURED_TOOL_OUTPUT`.

### `SAMPLER_READ_LOCKS` — shorten locked reads

**Recheck after bounded restores.** The [December 17 investigation](../sampler/debug/code_mode_host_loss/README.md)
found `sampler.next_command` blocking lease renewal for up to 16 seconds. The later
[rollout measurements](../debug/storage/2026_12_18_sampler.md#restore-and-recovery-rollout)
show faster fetches with a different workload mix. Match current slow fetches to waiting
transactions on the same conversation. Check `NextCommand` on input and reasoning-effort
changes as well as `Store.Read`. If contention persists, start with the observed holder.
Capture the fenced snapshot, release the transaction, then fetch and decode content.
Revalidate owner, lease, generation, heads and control state before returning. Retry or
reject stale reads. Test concurrent appends, compaction and ownership changes, including
the loss of referenced content. Compare lock duration and retries before extending this
pattern to other operations. Close without a rewrite if contention is no longer material.

### `CENTRAL_SAMPLER_STREAM_LAG` — let the journal keep up with buffered provider events

**Remeasure before further optimization.** Repeat the [buffered replay](../debug/2026_11_23_sampler_stream_latency.md#buffered-replay-on-buildbuddy)
on the [current SSE reader](../sampler/internal/providerio/sse.go). Vary context length.
Compare Responses alone and alongside Qwen reasoning with export and interrupts active.
Record first delta, transaction count, pool and write times and wire-to-projection p50/p95.

In a bounded staging sample, time first delta, wire to journal commit, commit to History
visibility, History to UI render and provider completion to next tool dispatch.
Compare [terminal lag](../debug/2026_11_23_sampler_stream_latency.md#provider-completion-versus-journal)
and wire-to-projection on matched attempts. DONE-to-result alone misses earlier waits.

**Exit.** Close if the backlog is gone. Otherwise locate the wait before changing batching
or locking. Preserve raw evidence, ordered replay and reconnect behavior. Check idle lease
expiry after a final delta, change ownership mid-stream and verify stale-writer rejection
and what the successor and History readers observe.

### `AGENT_JSON_PERSISTENCE` — preserve agent-controlled JSON

**Unscheduled.** Check [caller-controlled text](json_persistence.md#check-the-text-boundaries) and [GitHub fanout after body expiry](json_persistence.md#github-deliveries). Cover exact readback or typed rejection before persistence with deterministic tests. Include NUL and, for opaque JSON, lone surrogate escapes. Defer replacing the legacy no-fact marker separately.

### `CENTRAL_SAMPLER_DRAIN_BUDGET` — consider a longer sampling drain

**Unscheduled; operator requested tracking, 2026-11-21 PDT.** Consider increasing the sampler's
40-second shutdown drain to let more in-flight model responses finish during rolls, weighing
sampling durations against rollout latency. A staging roll interrupted a streaming response in
[this Session](https://agentplane-staging.allegedly.works/#/sessions/de396206-d814-4443-8978-34bfbdd242ae)
when the drain deadline expired. Any increase also needs compatible shutdown cleanup budget and Pod
termination grace; it cannot guarantee every response completes.

### `SAMPLER_OPENAI_INCREMENTAL_INPUT` — verify the remaining Responses route behavior

**Blocked (2027-01-01).** The [staging ingress check](../sampler/docs/provider_continuation.md#staging-ingress-checks--2027-01-01)
used the existing direct API route grant. The first stored request returned HTTP 429
before the chain started. Subscription continuation and Session attribution already have
[staging evidence](../sampler/docs/provider_continuation.md#subscription-continuation-on-staging).
Backend metadata and interrupt acknowledgement remain unobserved through the live proxies.

### `SAMPLER_RESPONSES_WS_LANES` — evaluate WebSocket lanes and forks

**Unscheduled (operator interest 2026-12-18).** Evaluate [forks within one Session](../sampler/plans/incremental_input.md#lanes-and-forks).
Sharing across Sessions would require independent attribution and delegation per lane.
Exit with a fake-upstream test of the chosen use or a reason to drop it.

### `SESSION_FORK` — branch a Session into a new Session

**Unscheduled nice-to-have; no design chosen.** Operator, 2026-12-23 14:54 UTC: "It would be also
nice to be able to model session forks, at least in our sampler, maybe in hosted harnesses too".
A fork is a new Session that starts from a point in another Session's history and then runs on its
own. The sampler's [Codex parity plan](../sampler/plans/codex_parity.md#selected-workflow-work)
lists it as needing a design across the sampler, History and the executor binding.

Hosted harnesses already have the primitive, and Agentplane uses neither
([protocol roster](../env/native/docs/protocol_roster.md)): Claude Code's `--fork-session`, and Codex's
`thread/fork` (`lastTurnId`, `beforeTurnId`). A Codex fork keeps the original thread's dynamic
tools ([driver tools](../env/native/docs/driver_tools.md)). The Session view contract leaves forks out
([Session view sync](../docs/session_view_sync.md)). `SAMPLER_RESPONSES_WS_LANES` forks a provider
lane inside one Session; it is related but not a Session fork.

**Open questions:** where a fork may start (a completed turn only, or mid-turn); what happens to the
workspace and Environment (shared, copied, or none for a central Session); which Identity, grants,
subscriptions and mailbox the fork gets; how its History records and shows its parent; whether
hosted harnesses fork natively or by replay. **Exit:** a chosen contract for the sampler, a decision
on hosted harnesses, and implementation nodes for both.

### `SAMPLER_ANTHROPIC_MIDTURN_EFFORT` — apply Anthropic effort changes at the next tool-result step

**Unscheduled (operator, 2026-12-22: keep current behavior, look for better).** A mid-turn
`ChangeReasoningEffort` joins the turn's next step ([SPEC](../sampler/SPEC.md)). On Anthropic
`per_message_effort` routes the appended `role: system` control takes effect only at the next user input:
"The new level starts at a `user` turn with new input [...] A turn that holds only `tool_result` blocks
doesn't count as new input" ([per-message effort](https://platform.claude.com/docs/en/build-with-claude/effort-per-message)).
OpenAI routes already use the new effort on the next request. Options:

1. **Note on the tool-result step:** add a short text block (e.g. "Reasoning effort is now high.") so the
   message is no longer tool-result-only. Inferred from the quoted wording, untested. Append-only, so the
   prompt cache and message threads survive; the model sees the note. Small: Anthropic context plus a test.
2. **Top-level switch:** set `output_config.effort` on the next request, which the
   [effort page](https://platform.claude.com/docs/en/build-with-claude/effort) documents ("set the new value
   on the next request"; silent on tool loops). Costs: invalidates message cache blocks, and tool/system
   cache on some models ([prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching));
   restarts the message thread (`output_config` is in the continuation digest); steers Fable 5.1 less reliably;
   needs a rule for returning to the launch effort that the sampler pins today.

**Exit.** A live check settles option 1; the API reports no effective level. On a staging Anthropic route, run
the same tool loop with a mid-turn change from `low` to `max` (adaptive thinking), with and without the note,
a few runs each, and compare thinking output on the step after the tool result. Ship option 1 if the note
moves it, else record the result here and choose between option 2 and closing.

### `SAMPLER_LANGFUSE_COVERAGE_DESIGN` — trace the Sampler calls LiteLLM does not

**Decision, unscheduled (operator, 2026-12-19).** Which [coverage gaps](../sampler/docs/provider_continuation.md#websocket-path)
must close? Staging Haiku uses LiteLLM through LLM ingress. The
[stored generation](../sampler/docs/anthropic_haiku_canary.md#staging-langfuse-attribution--2027-01-01)
verified Identity, Session, step and attempt. Direct Anthropic
calls, where enabled, lack generations. WebSocket turns lack step and attempt IDs.
Consider wider ingress coverage, [Sampler export](../sampler/plans/anthropic.md#optional-langfuse-export)
(possibly per route), or both.

**Exit.** A chosen approach and what each route's generations carry, or a recorded reason to leave
the gaps.

### `LITELLM_WS_FRAME_METADATA` — upstream per-frame metadata for LiteLLM WebSocket turns

**Unscheduled (operator, 2026-12-19).** With operator approval, propose merging each
`response.create` frame's `metadata` into [turn logging](../sampler/docs/provider_continuation.md#websocket-path)
via a LiteLLM issue or PR. Once supported, send step and attempt IDs per frame.

**Exit.** A LiteLLM release we run merges frame metadata into turn logging and a WebSocket generation in
Langfuse names its step and attempt, or upstream declined and the reason is recorded under
`SAMPLER_LANGFUSE_COVERAGE_DESIGN`.

### `AGENTPLANE_OFF_LITELLM` — consider moving Agentplane off LiteLLM

**Unscheduled; operator, 2027-01-02 07:49 UTC,** after the
[steer probe](../sampler/docs/provider_continuation.md#direct-api-and-subscription-websocket-steer): "Sounds like
we might consider migrating off litellm then and sending otel traces on our own to langfuse, leave as to-do to
consider later". On the direct API route, LiteLLM wraps response IDs in its WebSocket events but restores them
only in `response.create`, so OpenAI refused a steer that named the wrapped ID. A design lists what LiteLLM does
for Agentplane traffic behind LLM ingress, where each part would move, and how those calls would reach Langfuse
as OpenTelemetry traces without it. LiteLLM also serves clients outside Agentplane
([key roster](../../cluster/cdk8s/litellm/crossplane_keys.py)).

**Exit.** A chosen design, or a recorded reason to stay on LiteLLM.

### `CENTRAL_SAMPLER_PROMPT_COMPACTION` — extend sampler-managed compaction

**Unscheduled; operator requested tracking, 2026-10-31 PDT.** The sampler now supports
[configurable prompt compaction for Chat Completions](../sampler/SPEC.md#model-changes).
Responses Lite and Anthropic Messages can use provider-native compaction when configured.
Standard Responses and Messages routes without native compaction still need a sampler-managed
option. Extend the Chat Completions design by route, retaining complete recent turns and their
tool exchanges, and reuse the existing compaction intent, journaling and context-replacement path.
Compare cache reuse, latency and summary quality if offering it alongside provider-native
compaction. **Exit:** deterministic request, context-replacement and failed-summary coverage, plus
a bounded continuation with a tool call on a route without native compaction.

### `CENTRAL_SAMPLER_COMPACTION_HEADROOM` — keep room for reasoning and tool calls

**Unscheduled measurement.** Measure whether the [current policy](../sampler/SPEC.md) leaves room for both
the summary and the next ordinary completion. Repeating a nearly full prompt can exhaust even a bounded retry budget. Compare the
current replacement with a last-N-item tail that keeps a parallel tool-call batch and its results
together. For that alternative, evaluate omitting historical reasoning from the copied tail and
preserve the current task across a cut inside a user turn. Compare with
[Aider's token-budgeted tail](https://github.com/Aider-AI/aider/blob/main/aider/history.py)
and another open-source tool-using harness on the same workload.

**Exit:** stress one user turn with hundreds of tool exchanges, oversized reasoning and results,
multiple compactions, a live cell and a failed summary. Measure actual rendered input tokens,
available output tokens and whether the agent resumes the original task without losing a result
or repeating an effect. Verify historical reasoning at the tokenizer on the deployed model route
with a paired prompt-token measurement; include both a tool follow-up and a new user turn.

### `CENTRAL_SAMPLER_BACKGROUND_COMPACTION` — summarize while sampling continues

**Unscheduled.** Implement [background compaction](../sampler/plans/background_compaction.md)
behind a per-route opt-in. Start early and replace only the captured prefix at the first safe
request boundary after readiness. Keep ordinary compaction available at the existing threshold.
Exit when delayed-response and PostgreSQL tests cover both dispatch paths, exact suffix replay,
owner changes, restart and failure isolation. Ordinary [Anthropic compaction](../sampler/docs/anthropic_acceptance.md)
is already deployed and independent of this work.

### `CENTRAL_SAMPLER_BACKGROUND_REPLAY` — verify kept turns on a route

**Unscheduled, independent of implementation.** Run the [bounded continuation probe](../sampler/plans/background_compaction.md#proof-and-rollout)
on Responses Lite and direct Anthropic Messages. Record separate evidence for Chat Completions
before enabling it. A route passes when both synthetic codes survive, tool pairing is intact
and the provider accepts the retained reasoning. Record unsupported routes individually.

### `CENTRAL_SAMPLER_BACKGROUND_ROLLOUT` — enable a verified route

**Unscheduled.** Requires the implementation and successful replay on the selected route.
Enable one route at a time. Verify a concurrent turn and continuation on the deployed sampler,
compare blocking time and cost, and check the [fallback](../sampler/plans/background_compaction.md#when-to-start-and-when-to-wait).
Other routes can stay synchronous.

### `CENTRAL_SAMPLER_DYNAMIC_TOOLS` — change tool definitions during a Session

**Deferred; operator requested DAG tracking, 2026-10-30 PDT.** Revisit when a concrete Actions/MCP
workflow needs tools or schemas to change mid-Session. The
[fixed-tool Anthropic adapter](../sampler/docs/anthropic_acceptance.md) is implemented and deployed.
[Component design](../sampler/plans/anthropic.md#dynamic-tool-definitions) distinguishes
provider-visible inline tools from nested code-mode tools and the existing Actions-as-tools work.
Exit when selected: tool additions/removals reach model input and runtime consistently, retain the
cached prefix where supported, survive restart, and preserve execution authorization plus
thinking/compaction validity. No worker or priority is assigned.

### `CODE_MODE_POOL_ACTIVATION` — run Code Mode cells in the owned PostgreSQL pool

**In flight; the Actions worker removes the pinned host, reported by the dispatcher thread 2027-01-02 01:41 UTC.** Rai chose to own
the host rather than patch Codex's, a shared pool first, a process per cell, Rust with prebuilt `rusty_v8`,
each `store` committing at once, and kept results under a time limit and a per-Session byte cap
(2026-12-31; [plan](../sampler/plans/code_mode_isolates.md)). Per-Session placement stays an unscheduled
option. The storage protocol, supervisor, sandboxed worker, durable tool calls and output landed on
2026-12-31. Staging has run new cells in the pool since [#29951](https://github.com/agentydragon/ducktape/pull/29951)
(2027-01-01). Left: remove the pinned host once no cell it issued is live, and see a Sampler rollout pass without
a lost cell or saved value. To-do: a matching policy for saved values, and deleting Code Mode
state when a Session closes, with a note to the Session if it reopens.

**Exit:** staging runs new cells in the pool, survives a Sampler rollout without losing a cell or saved value,
and no longer ships the upstream host.

### `CODE_MODE_ASYNC_HELPER_NAMES` — rename storage helpers if models keep omitting await

**Unscheduled; Rai, 2027-01-01 18:24 UTC.**

> Or we could make it also name something like "loadAsync" if that alone doesn't work

If models keep calling `load()` or `store()` without `await` despite the exec description, rename the
helpers to make their async behavior explicit (for example, `loadAsync` and `storeAsync`). Update the
tool description and callers together, and check whether models then await both calls.

**Kept as instructions only; Rai, 2027-01-02 09:00 UTC:** "For now keep load and instructions only, we
leave a to-do to consider changing that if it keeps happening". Record each further miss here.

Misses so far, both with the exec description already telling models to await `load()`:

- 2027-01-01 13:17 UTC: a staging smoke cell called bare `store()` and `load()`. The unawaited
  Promise looked like a lost saved value.
- 2027-01-02: in the process tool comparison, the Research worker (Sol) passed an unawaited
  `load()` result as a tool argument, causing 4 validation failures across two cells.

### `SAMPLER_PARALLEL_TOOL_CALLS` — one parallel tool call policy across API styles

**Unscheduled to-do; Rai, 2027-01-02 12:16 UTC** (comment on the Code Mode and Sampler review): "i
think we can just leave this as a todo for future in task dag or somewhere - we use code mode anyway
which does parallelism internally".

The Responses adapter sends `parallel_tool_calls: false`
([`provider.go`](../sampler/providers/responses/provider.go)). Chat Completions and Anthropic Messages
send no such setting, so models there can declare several calls in one message. The driver runs
pending model calls one at a time on every route. Code Mode cells already run tool calls
concurrently. If this is revisited, pick one policy for all three adapters.

### `AGENT_GENERIC_RPC_TOOLS` — consider generic gRPC tools instead of one tool per RPC

**Unscheduled to-do; operator, 2026-12-31 06:19 UTC:** "I wonder if we could avoid building all those
tool objects and such manually in the js and instead give agents some relatively generic grpc calling
tools", "And maybe whether grpcurl alone might work instead of or together with agentplane grpc". Today
the Sampler gives Code Mode one tool per ready Action, each with its own description and JSON Schema
([`codemode_actions.go`](../sampler/internal/residentruntime/session/codemode_actions.go)), and the MCP
Edge lists the same Actions as MCP tools. `agentplane rpc` ([CLI SPEC](../cli/SPEC.md)) already reads
descriptors by reflection and calls any unary method with a ProtoJSON request. Consider a few generic
tools on that model. Not designed. Discovery cost is not a check (Rai, 2026-12-31 12:45 UTC): "I expect that we
will actually at some point start reducing the number of tools we actually directly give to agents, rather give
them progressive discovery."

`grpcurl` sits beside `agentplane rpc` in Environment images; trimming the CLI is
[`AGENTPLANE_RPC_TO_GRPCURL`](#agentplane_rpc_to_grpcurl--consider-switching-agentplane-rpc-to-grpcurl).

### `AGENTPLANE_RPC_TO_GRPCURL` — consider switching `agentplane rpc` to grpcurl

**Unscheduled to-do; operator, 2026-12-31 06:42 UTC:** "We might later try to trim down agentplane grpc and switch
to grpcurl, for later". Environment images carry grpcurl beside `agentplane rpc`
([CLI SPEC](../cli/SPEC.md) has the recipe and its gaps). For plain grpcurl to do the whole job, the sidecar
would answer reflection without the `agentplane-reflection-service` header (today it refuses with
`InvalidArgument`), and every service would share one address: Sessions and Actions are HTTP-authority
workload routes behind `HTTPS_PROXY`, the rest platform routes on the sidecar's local listener. Agents would
lose the CLI's exit codes and error envelope, and guide recipes and tests that call `agentplane rpc` would
change. Not designed.

### `CLAUDE_REMOTE_EXECUTION_SPIKE` — gated native Claude remote tools

**Stale PR: [#12210](https://github.com/agentydragon/ducktape/pull/12210) is open and conflicting,
untouched since 2026-10-27; reviving or closing it is the operator's call.** The question
is the specifically gated native remote-tools feature, its locally settable versus account gates,
transport and instruction/read-state behavior. Generic filesystem MCP feasibility is already known
and is not the acceptance outcome. Preserve exact binary versions and captures proving whether a
remote read makes root/nested `CLAUDE.md` appear in the next model request; file access alone does
not establish that. Exit: reproducible native-feature evidence or blocker and recommendation.
Independent of the Codex v1 implementation; no live account changes or runtime cutover authorized.

### `PLATFORM_SERVICE_NAMES_DESIGN` — stable sidecar names for platform services

**Unscheduled decision (operator, 2026-10-16 PDT).** Choose [proxy authorities or resolvable names](../egress/plans/gateway.md#how-do-clients-find-services)
for Pod and VM clients. Review examples for runner control, History, Notifications and
Actions. Include API discovery, effective access, denials and failure without DNS fallback.
Draft independently. Implementation waits for `PLATFORM_SERVICE_ROUTING_DESIGN`.

### `EGRESS_CREDENTIAL_TRANSPORT_DESIGN` — credential upstream schemes and ports

**Operator decision (2026-10-19).** Review [origin pairs on grants versus a deployment allowlist](../egress/plans/credential_transport.md).
Approve public HTTPS restrictions, exact internal HTTP/h2c exceptions and rollout checks.
Private-address permission stays separate. Independent of first-party routing.

### `PLATFORM_SERVICE_ROUTING_DESIGN` — direct platform access versus central egress

**Unscheduled decision (operator, 2026-10-16 PDT).** Compare [central tunnels, termination and direct access](../egress/plans/gateway.md#where-should-first-party-routes-terminate).
Decide whether deployments may omit central egress. Review caller proof, authorization,
logging, configuration updates and outage behavior alongside `PLATFORM_SERVICE_NAMES_DESIGN`.
Require a test plan for runner control, History push and reconnect, agent calls and denials.
Design only. Keep current enforcement until a rollout is approved.

### `SERVICE_ENDPOINT_REGISTRY_DESIGN` — consider one place holding service endpoints

**Unscheduled; operator, 2026-12-31.** The operator asked to consider "if we might wanna make one
place holding this, maybe some kinda small service mesh or something". "This" is the map from an
exposed service to its endpoint. Settings hold copies of it: Action Service `grpc_endpoints` and
`action_groups`, MCP Edge and Central Sampler `tool_peers`, sidecar `platform_routes`, central
egress `tls_passthrough_targets`, the CLI's `AGENTPLANE_RPC_SERVICES` and receivers'
`tool_hosts` grants. They come from [`actions.py`](../../cluster/cdk8s/agentplane/actions.py),
[`platform_routes.py`](../../cluster/cdk8s/agentplane/platform_routes.py),
[`platform_instructions.py`](../../cluster/cdk8s/agentplane/platform_instructions.py) and the
[`agentplane rpc` config](../cli/config.proto). Approved work (2026-12-31) renders them all from one
cdk8s list of exposed services. This node asks whether services should instead look the map up at
run time, so a new service changes no settings. Weigh a lookup service or mesh against static
settings: reviewable diffs, no extra dependency on the call path, behavior while the registry is
down, caller proof, and the
[install with no Kubernetes cluster](../docs/principles.md#composable-services-not-a-platform-you-sign-up-for-whole).
Consider only; no design or build is approved.

**Operator, 2026-12-31 06:45 UTC, on the sidecar's shared listener:** "The sidecar serves a bunch of grpcs that
are backed by different deployments on one endpoint? Oof. No matter what, this feels ugly. In the very worst case
the sidecar should be able to just route by hostname or something." That listener (`127.0.0.1:3130`,
[`platform_routes.py`](../../cluster/cdk8s/agentplane/platform_routes.py)) carries telemetry, model configuration,
EnvironmentService, History, Policy and Egress rules/admin, selected by gRPC method path; reflection, one method for
every service, by the `agentplane-reflection-service` header. The sidecar already routes by hostname elsewhere: its
workload routes ([`workload_routes.py`](../../cluster/cdk8s/agentplane/workload_routes.py)) pick Actions, Sessions,
LLM ingress and docs by the `HTTPS_PROXY` CONNECT authority. Hostname routing for the rest would mean either a
workload route per service authority (`EnvironmentReach.PROXY_CONNECT` in
[`exposed_services.py`](../../cluster/cdk8s/agentplane/exposed_services.py)), CLI URLs and the Runtime's telemetry and
model-configuration endpoints moved to those authorities, and the reflection header removed; or the local listener
selecting by `:authority`, with names that resolve to it
([`PLATFORM_SERVICE_NAMES_DESIGN`](#platform_service_names_design--stable-sidecar-names-for-platform-services)).

### `ACTION_CONTRACT_COVERAGE` — check native Actions across service and UI boundaries

**Deferred, low priority (2026-12-11).** The generic rendering works well enough for the
operator. A custom renderer for every Action is unnecessary. Defer the broader automated
checks too.

If revisited, exercise the reviewed native Action
catalog against the [frontend registry](../frontend/actions/rendering/index.tsx). Require a renderer
or an explicit fallback for each Action. For each compact approval, cover supported and unsupported
execution profiles and reject unknown arguments. Check that cards and desktop notifications agree on
eligibility where both offer a decision. Compare Python and Go executor groups and required peers
for each profile. **Exit** — automated tests flag missing coverage and identify the Action, profile
and surface or peer requirement that diverged.

### `ACTION_SURFACES_DESIGN` — where and in what states Actions render

**Decision; operator, 2026-10-13 PDT: rethink it, since it is a patchwork and possibly redundant.**
Decide every place an Action is shown and in which states, then reduce the code to that. Surfaces
found in `frontend/actions/` and the service worker: the sidebar rows (collapsed and expanded,
with card decision buttons only where the Action type's `offersCardDecisionButtons` says so), the top "Actions waiting" strip (the first two compact cards, the rest behind "Show N more"),
the Actions page queue and the detail view (`PendingActionCard`, the full `ActionCall`, with a raw
and a pretty toggle), history, the policy view, and the Web Push notification (formatters in a
registry separate from the React one). Several of them choose independently what to render, whether
to offer a decision, and how tall to let the card grow. Settle which surfaces exist, what each is
for (a glance, a quick decision, full review, a record), and which states each has, so that one
rule decides inline approval and height and each Action type is described once.
Whether a card offers its decision buttons is decided by the Action type's own
`offersCardDecisionButtons(args, profile)` for each invocation, from its content (for example a read-only call
against a listed resource), not by a per-kind allowlist. The names **compact card** (the glance form in
the sidebar and the strip), **card decision buttons** (Approve/Deny on a compact card) and **attention
strip** (the top "Actions waiting" strip) are already used in code and tests. Still to settle with the
design: **full card** (the detail view with the whole `ActionCall`) and **notification buttons**
(Approve/Deny on a Web Push notification), then use every name everywhere (UI copy, docs), since "quick
approve" could mean the buttons on a card or on a desktop notification. `NOTIFICATION_PRESENTATION` (section 2) renders notices on the same surfaces and uses the same card
names.
Known inconsistency, left as is (operator, 2026-10-24: acceptable for now, handling still to be
thought through): notification buttons ignore `offersCardDecisionButtons`. The service worker offers
Approve/Deny when exactly one Action waits, withholding it only for [reads or execution profiles it
cannot verify](../frontend/actions/notifications/decision.ts), so a notification can approve
a call (a long shell script, a large file push) that the app offers only on the full card.

### `HELD_PAGE_TITLES` — revisit Session, Thread, Environment, and Identity headers

**Unscheduled; operator, 2027-01-02.** Keep the Session, Thread, Environment, and Identity
header choices from [the title audit (#29836)](https://github.com/agentydragon/ducktape/pull/29836)
for a later decision. If revisited, compare desktop and phone headers and keep each entity's
icon beside its name without a section prefix between them.

### `DOCKABLE_PANES` — dockable panes in the web app

**Unscheduled; operator, 2026-10-13 PDT.** Let the operator arrange the app's panes (Session browser,
Actions queue, several Sessions at once, Action detail) by dragging them into a layout of their own,
with split resizing, a layout that persists, and one selected pane at a time on a phone.
[#10322](https://github.com/agentydragon/ducktape/pull/10322) (open) adds a dockable workspace at
`/dock`; the earlier `/#/mosaic` spike [#9721](https://github.com/agentydragon/ducktape/pull/9721)
was closed unmerged on 2026-11-10. Settle whether docking replaces the classic routes or stays
an alternative, and fold the Action tiles into the surfaces `ACTION_SURFACES_DESIGN` settles.

### `CLAUDE_CODE_WEB_BRIDGE` — Claude Code web sessions in Agentplane

**Unscheduled; operator, 2026-10-12 PDT: low priority, not to build now.** Make Agentplane's
frontend a custom frontend for Claude Code web sessions: show their conversations and send them
messages, by shimming the web interface's control protocol. Builds on the viewer and syncer under
`devinfra/` and the reverse-engineering in `agentydragon/gaffer-private`. Claude Code's Remote Control
(`claude remote-control`) carries the same `stream-json` frames as stdio, but only to Anthropic's bridge: the
WebSocket hosts are hardcoded and allowlisted, so it cannot be pointed at an Agentplane endpoint (read from the
2.1.245 bundle).

### K3s startup experiment constraints

The independent candidates below were requested by the operator on 2026-10-16 PDT; none waits
for the others. Use equivalent source/scenarios and report transfer, import/unpack, process
readiness and total test time separately in
[the k3s stack timings](../system_tests/k3s/debug/stack_timings.md).
Preserve assertions and timeouts. Language rewrites require Rai's decision;
rank them by unique image bytes removed and startup time on the dependency chain. Remaining
Python services still need the shared interpreter.

Keep the fixture declarative: supply images and manifests, let Kubernetes reconcile, wait
for readiness, then test. Startup dependency ordering belongs to Kubernetes; do not add
PostgreSQL-first sequencing or a custom parallel import/unpack scheduler to the test harness.

### `EGRESS_RELAY_RENAME` — rename the egress sidecar to relay

**Deferred pending operator approval.** The [relay migration plan](egress_relay_rename.md) owns
the image, settings and template rollout gates. R0 starts with a fresh inventory of live and
retained relay consumers.

### `RUNNER_HARNESS_DELIVERY_DESIGN` — choose how runners obtain harness binaries

**Scope (2026-12-14).** Leave OS composition, package installation and dependency
resolution to existing tools. Agentplane needs to make the selected harness available
to its runner. For example, a build Environment should be able to skip the Claude Code download
without Agentplane having to manage a catalog of installable software.

**Decision; operator, 2026-10-16 PDT: investigate for k3s test latency.** Decide how a runner obtains
a needed harness independently of its image: digest-pinned downloads from an independent
Agentplane service or directly from OpenAI/Anthropic distribution endpoints, or separately pinned
harness OCI images made available through mounts or an init container copying into a shared volume.
Operator preference: eventual delivery should decouple harnesses from the runner image; the
narrower test images are an interim optimization. Decide delivery and service/cache ownership. Any serving service must
respect the backend dependency rule; the integration app cannot own this path.
Whatever delivers Codex must keep the version the model-catalog generator pins at least as new as the runner's
([ingress README](../llm_ingress/README.md#codex-model-catalog)).

The [image-split comparison](https://github.com/agentydragon/ducktape/blob/7fd9f16f7d/agentplane/x/k3s_env/README.md#harness-specific-runner-comparison-2026-10-16)
measures removal of unused harness payload; it does not measure runtime delivery of a needed harness.

Exit: a measured recommendation and explicit operator choice. Compare equivalent scenarios and
pins, separating image build/upload, action-input transfer, containerd import/unpack, harness
fetch/cache hits and first usable Session. Include cold runs: moving bytes from an image to a
service may only move the same transfer later, and fetching upstream still costs network and
extraction time. Specify version/digest verification, atomic installation, concurrent requests,
cache scope, unavailable-artifact behavior and allowed egress for any runtime-delivery proposal.
No new artifact service or runtime-download implementation is selected by this node.

### `K3S_BUNDLED_SERVICES_SPIKE` — measure a less isolated control plane in real k3s

**Unscheduled spike; operator, 2026-10-15 PDT.** Evaluate running Agentplane control-plane
services together in one Pod to reduce integration-test startup time. Keep real k3s, RBAC
objects, service APIs, databases, controllers and separately managed Environment workloads;
exercise the existing end-to-end lifecycle scenarios. Preserve each service's intended
Kubernetes identity and permissions using separate credentials rather than the Pod's union
of service permissions. Explicitly assess how to provide those credentials: a Pod has one
ServiceAccount, so bundling must not silently bypass authorization coverage.

Compare the normal deployment layout with the bundled layout on equivalent inputs and
scenarios. Measure image import/unpack, startup/readiness and total test time separately;
bundling alone does not remove image bytes or process initialization. Record implementation
complexity and coverage lost through shared networking, scheduling, restart and failure
boundaries, including NetworkPolicy isolation. Deliver a measured recommendation to adopt
or discard the reduced mode, with normal-layout coverage retained for those boundaries.
Keep the expensive workflow manual-only; this spike does not authorize a production topology
change, removal of existing coverage or a language rewrite. Keep one documented invocation path
per supported test tier.

### `KUBERNETES_DECOUPLING_DESIGN` — how far to decouple from Kubernetes

**Open decision.** Which useful workflow should run first with no Kubernetes cluster? Candidates
include Actions over an external MCP Connection and standalone egress for an external workload.
For the selected workflow, identify what must start, authenticate callers and enforce grants when
there is no API server. A lighter test fixture can proceed independently.
[Deployment options](kubernetes_decoupling.md#options)

### `BUILD_BOX_BAZEL` — build Environments can run Bazel

**Unscheduled; held by the [BuildBuddy auth policy](../egress/docs/buildbuddy_remote_auth.md): no local Bazel client in an agent container until agents have VM-backed environments, which is `LOCAL_BAZEL`'s outcome.** Not the same outcome as `LOCAL_BAZEL`: build Environments are Pods today, so a candidate route is letting Action-service Environments be VM-backed (operator, 2026-10-18), after which `LOCAL_BAZEL`'s client would serve them. A build Environment cannot run Bazel here: the repo's configuration uses `remote.buildbuddy.io`,
whose gRPC dial ignores the box's HTTP proxy and times out, and it needs credentials. `agentplane/` has no
`go.mod`, so a plain `go build` is not available either. Options: a local-only Bazel configuration for boxes,
or a BuildBuddy route through the box's egress (the Go egress for boxes exists). The key can stay in the
egress proxy as a header substitution, as the staging `claude-ai` Environments' `BUILDBUDDY_POLICY` already does for
`bazel --config=rbe`; whether boxes get that binding is the operator's call.

### `BUILDBUDDY_KEY_FROM_SECRET` — give agents the BuildBuddy key through Kubernetes

**To do (operator, 2026-12-28).** Environments no longer mount the key, so `bbr` can't
authenticate in them. Likely route: agents read it from a Kubernetes Secret
with a placeholder token that the egress proxy swaps for a
[Kubernetes account](../../cluster/cdk8s/agentplane/kubernetes_accounts.py).

- Grant an account `get` on the one Secret that holds the key, and bind it to the Identities that run
  builds.
- Tell those agents how to fetch it and set `BUILDBUDDY_API_KEY` for `bbr`. The
  [public-coder instructions](../../cluster/cdk8s/agentplane/public_coder_instructions.md) now say never
  to read the real key; change that too.
- The agent still sees the real key. Hosted runs need it, because `bb remote` puts it in the
  [remote command](../egress/docs/buildbuddy_remote_auth.md#two-products-called-remote). Consider a key
  limited to builds.

**Exit.** An agent in a new Environment completes a `bbr` build. An Identity without the grant can't read
the Secret.

### `ACTION_BUILD_BOX_LIFECYCLE` — recover interrupted builds in Environments

**Part of the [MCP Pod milestone](#mcp-pod-milestone); operator, 2026-12-28.** Verify recovery
for an unschedulable or evicted Environment and an interrupted caller. The caller must be able
to discover the outstanding process and stop it or resume work without replaying a command of
unknown outcome. Exercise explicit deletion with an old UID: it must neither affect a replacement
nor revoke its credentials. Verify that deletion of the intended Environment revokes its
credential and preserves retained Volumes. Leave existing Action Pods to their owners.

### `ACTION_BUILD_BOX_STORAGE` — size build Environment storage

**Part of the [MCP Pod milestone](#mcp-pod-milestone); operator, 2026-12-28.** Measure checkout,
build output and cache usage for the [builder workflow](unified_environment_api.md#enable-the-builder-workflow).
Distinguish writable Volume capacity from node ephemeral storage. Verify callers can identify
which limit they hit and recover without losing the checkout. The former command Pod's 20 GiB
`emptyDir` limit does not size an Environment Volume.

## 6. Existing access and lifecycle follow-ups

### Egress implementation follow-ups

**Unscheduled.** Handle idle tunnel timeouts and metrics separately. Verify the relevant source
and deployment before dispatch. These checks can proceed independently of the multiagent model.

```mermaid
flowchart LR
    CLAUDE_AI_SA[Decision: review caller authority] --> MANAGED_SA_RBAC[Blocked: account-owned grants]
    AGENT_PERMISSION_REQUESTS[Decided: permission grant and revoke Actions]
    ACTION_SURFACES_DESIGN[Decision: where and in what states Actions render, section 5]
    SESSION_GRANT_REQUESTS[Unscheduled: an agent asks for read and control of named Sessions]
    ENVIRONMENT_RBAC[Deferred: bounded deployed grant checks]
    NOTIFICATION_INGRESS_BOUNDARY[Deferred: public-route security check]
    LLM_ROUTE_GRANT_REVIEW[Unscheduled: revisit the accounts' LLM route sets]
    OPERATOR_APPROVAL_SIGNING[Unscheduled: fewer things can approve an Action as the operator]
    ACTION_REQUEST_CHAINS[Unscheduled: approve a chain or group of Actions together]
    ACTION_SURFACES_DESIGN -. where group cards render .-> ACTION_REQUEST_CHAINS
    ANTHROPIC_ROUTES_VIA_LLM_INGRESS[Haiku canary in staging: finish verification before deciding expansion]
    AUTO_APPROVAL_DESIGN[Decision: approve more Actions without the operator]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT[In flight: Sampler Sessions without an Environment] --> AUTO_APPROVAL_REVIEWER_PILOT[Proposed: reviewer shadow pilot]
    CENTRAL_SESSION_NOTIFICATIONS[In flight: subscriptions for Sampler Sessions] -. only if the reviewer needs provider subscriptions .-> AUTO_APPROVAL_REVIEWER_PILOT
    AUTO_APPROVAL_REVIEWER_PILOT -- shadow numbers --> AUTO_APPROVAL_DESIGN
```

### `AUTO_APPROVAL_DESIGN` — approve more Actions without the operator

**Decision; Rai's main design topic for usability ([priorities](#priorities-2026-12-31)).** Today an Action is
approved automatically only when the caller's typed `auto_approve` grant matches at admission
([Action policy](../action_service/docs/action_policies.md)); everything else waits for Rai.

**Decided** (Rai, 2027-01-01 to 01-02; [plan](auto_approval_judge.md#agentplane-an-opt-in-reviewer)): an opt-in reviewer Session per reviewed Session, switched by a Session option. It has its own Identity per reviewed Identity with `session_access` read, and its rules come from a new PolicySets reviewer kind (selectors plus rule text). Only inputs Rai sent count as consent, inherited within one Identity. It decides through `DecideActionRequest`, and a deny returns the rationale. Shadow first, on the Action class Rai approves most.

**Open:** who starts the reviewer Session in the [pilot](auto_approval_judge.md#pilot) (card pending), when an option change takes effect, and the week's decision count that picks the class.

**Exit:** Rai decides when to go live, from the shadow numbers and test cases; no built-in threshold.

Information labels ([plan](information_labels.md)) stay a later option. Rai, 2026-12-31 20:10 UTC: "less likely".

### `AUTO_APPROVAL_REVIEWER_PILOT` — run the reviewer in shadow

**Proposed; no build go. After `CENTRAL_SESSION_WITHOUT_ENVIRONMENT`.** Operator, 2027-01-02 08:05 UTC: "Okay
so let's sequence this to happen after we make running without an environment possible". The reviewer runs on
the Central Sampler with no Environment. The Action Service wakes it with mailbox entries and notices, so it
needs no provider subscriptions. Scope and changes are in the [pilot plan](auto_approval_judge.md#pilot).

**Exit:** shadow verdicts for one Action class, which Rai reads for `AUTO_APPROVAL_DESIGN`'s exit.

### `CLAUDE_AI_SA` — review the external caller's actual authority

**Decision.** Review the claude.ai account's Connection and arbitrary-shell Environment privileges,
Kubernetes scope and egress/Action grants. Record intended authority in generated configuration,
not ad hoc grants. Test an allowed and denied operation; do not add privileges as part of this review.

### `LLM_ROUTE_GRANT_REVIEW` — revisit the accounts' LLM route sets

**Unscheduled; operator, 2026-12-30:** "Let's give them all routes with Todo to consider revisiting".
The `claude-ai` binding holds all four `llm-routes-*` sets
([`llm_route_sets.py`](../../cluster/cdk8s/agentplane/llm_route_sets.py)). Consider narrowing it to
the routes it actually calls. The `haku` binding keeps only the local and Anthropic routes (operator, 2026-12-31).

### `ANTHROPIC_ROUTES_VIA_LLM_INGRESS` — central sampler's Anthropic API routes through LLM ingress

**Haiku canary in staging (2026-12-31).** The central Sampler offers
`anthropic-api/ant-messages/claude-haiku-5-5` through the native Messages adapter and the
`llm-ingress` connection. The staging LiteLLM key admits Haiku only among the organization API
routes, and the canary grant is scoped to `public-coder`. The direct staging flag in
[`model_selections.py`](../../cluster/cdk8s/agentplane/model_selections.py) remains off.

**Verified (2027-01-01).** The [acceptance record](../sampler/docs/anthropic_haiku_canary.md)
contains the ungranted Identity's ingress refusal, signed compaction/replay, and four
Langfuse observations with verified attribution. The test Environment and both claims are gone.

**Bounded restart incomplete (2027-01-01).** The [isolated fixture](../sampler/docs/anthropic_haiku_canary.md#isolated-restart-result--2027-01-01)
passed replacement and replay with a fake provider. In the single live run, the
Sampler rejected a valid signed summary that was larger than the retained context.
It stopped before restarting or requesting a replay. A future run needs a longer
synthetic seed and separate approval.
Catalog expansion and removal of direct staging plumbing remain separate operator decisions.

### `OPERATOR_APPROVAL_SIGNING` — fewer things can approve an Action as the operator

**Unscheduled, low priority; operator, 2026-12-31:** "might be nice if we might make it so that fewer
things can approve action as admin, maybe via some cryptographic signature on the client or something".
Today the Action Service accepts an operator Decision from a service on its `operator_services` list (the
App) carrying any token its [configured issuer](../identity/operator/config.proto) signs for its audience;
it pins no subject. The App keeps the operator's access and refresh tokens
([operator federation](../docs/operator_federation.md)). So Authentik, the App and the Action Service
can each produce an operator Decision. One shape: the operator's client signs the exact request, for
example with a passkey, and the executing side verifies the signature before acting.

### `ACTION_REQUEST_CHAINS` — approve a chain or group of Actions together

**Unscheduled, to consider; operator, 2026-12-31:** "consider adding something like ability for agents to submit a
chain of sequential actions or a group that can be easily approved together". Today each request is approved and
runs on its own, so a step that needs an earlier one costs one approval each and can run too early. Two cases from
2026-12-31: `CreatePolicySet` then `GrantIdentityPolicyBinding` for it, where the binding was approved first, ran
before the set existed and failed `INVALID_ARGUMENT`; and `SuspendEnvironment` then `ResumeEnvironment`, where resume
must wait until the Environment is suspended. Shapes: a chain, whose steps run in order, each only after the one
before succeeded, with the rest cancelled on a failure; and a group of independent requests decided with one tap.
Settle whether one approval covers every step's exact arguments, whether a later step may name an earlier one's
result (such as a created UID), and how a chain waits for an asynchronous state like Suspended.

### `SESSION_GRANT_REQUESTS` — an agent asks for read and control of named Sessions

**Unscheduled; operator, 2026-12-31:** "at least we could do something like a action you can call that would
let me approve granting to you a permanent or temporary permission to read+control sessions by id". The case:
the `claude-ai` connector Identity supervises `public-coder` worker Sessions but can neither read nor message
them, so every look and every message costs the operator one approval. Instead the agent calls one Action
naming Session UIDs and an optional expiry. Approving it grants the caller's own Identity read and control of
exactly those Sessions until the expiry, or until revoked. It needs per-Session targets in `session_access`
with control as well as read ([`SESSION_READ_SCOPES`](#session_read_scopes--identity-read-grants-on-one-session-one-thread-or-all-sessions)
adds read only), and uses the [permission Actions’ approval and absolute expiry](../policy/SPEC.md#granting-and-revoking-permissions).
**Exit:** after approval the agent reads and messages exactly the named Sessions, and none of them after the
expiry or a revocation.

### `AGENT_PERMISSION_REQUESTS` — request and manage permissions on an Identity

The [Policy SPEC](../policy/SPEC.md#granting-and-revoking-permissions) covers the grant and revoke
Actions and their approval cards (Rai, 2026-12-31 at 12:44 and 12:46 UTC). Two questions remain
from the closed draft [#26995](https://github.com/agentydragon/ducktape/pull/26995):

- **Access with no existing PolicySet.** A one-off permission needs `CreatePolicySet` and then a grant.
  The grant expires, but the set stays. Decide who deletes it. Approving both steps together is
  [`ACTION_REQUEST_CHAINS`](#action_request_chains--approve-a-chain-or-group-of-actions-together).
- **An auto-approval candidate** for
  [`AUTO_APPROVAL_DESIGN`](#auto_approval_design--approve-more-actions-without-the-operator): a short
  self-grant of one named PolicySet, up to a maximum lifetime. A rule that matches only the Action name
  would also cover any set, including sets with `admin` or `auto_approve` grants. The draft kept
  shared set edits and changes to approval authority operator-approved.

### `MANAGED_SA_RBAC` — grants for accounts without an Environment

**Blocked on `CLAUDE_AI_SA`.** Narrow the [GitOps account profile](../../cluster/cdk8s/agentplane/staging.py)
to the reviewed scope. Check `coinbase`, `plaid-diagnostics` and `claude-ai-static` separately from
the [direct grants](../../cluster/cdk8s/agent_access_profiles.py) on the older
`agentplane-staging/claude-ai` ServiceAccount. Decide which direct grants can go. Keep static Group
bindings in GitOps and [Identity grants](../../cluster/cdk8s/agentplane/actions_staging_policies.py)
independent of Environment lifetime. Test allowed and denied access.

### `ENVIRONMENT_RBAC` — bounded deployed grant checks

**Deferred until the operator selects it.** Compare [agent RBAC](../../cluster/docs/agent_rbac.md#kubernetes-accounts)
and [account use](../policy/SPEC.md#kubernetes-access) with existing tests. Check only unverified
deployment wiring with nonproduction callers. Never record credentials.

- Verify intended and unrelated scope across two holders of a shared account and a third with a
  separate grant. Revoke each independently. Check expiry, Environment deletion and credential use.
- Check namespace and Role changes, partial rollout and restart against effective access.
  A binding can expire while native RBAC persists. Reusing an account name can restore permissions.

### `NOTIFICATION_INGRESS_BOUNDARY` — bounded public-route security check

**Deferred by the operator; not dispatchable until selected.** Existing tests
cover invalid signatures. Close the remaining route-wiring uncertainty with an unsigned webhook
request and a private-API request through the public hostname: both must be refused, without
creating subscriptions or inbox entries. Record the result once; no exhaustive provider matrix.

## 7. Our own Environment resource: Sessions that outlive their Pod

Keep state across Pod and VM incarnations (operator, 2026-10-12 PDT).
[Fleet image upgrades](task_freezer.md#runner_image_rollout--upgrade-runner-images-on-existing-environments)
remain deferred. Separate [retained volumes](../controlplane/environments/docs/environment_storage.md)
from [Session lifetime after Environment loss](session_lifecycle.md).
A seal closes one incarnation. History survives Environment deletion.

```mermaid
flowchart TD
    STATE_VOLUME_BLOCK[Deferred: block storage for Pod and VM state and workspace]
    NODE_LOCAL_BLOCK_STORAGE[Unscheduled: node-local block volumes on every node]
    VOLUME_LAYOUT_CONVERSION[Unscheduled: explicit offline volume conversion, much later]
    ENVIRONMENT_SPEC_OVERRIDES[Low priority: edit per-Environment Pod settings in the app]
    ENVIRONMENT_SPEC_EDIT[Unscheduled: edit a suspended Environment's spec or kind]
    WORKSPACE_NODE_PORTABILITY[Unscheduled: move a workspace between nodes]
    ENVIRONMENT_AUTODISKFUL[Decision, unscheduled: auto-diskful storage for Environments]
    ENVIRONMENT_ARCHIVE[Unscheduled: a suspended Environment archived to object storage]
    AGENT_RESUME_NOTICE[Unscheduled: tell agents when their Environment was suspended and resumed]
    ENVIRONMENT_READINESS_WAIT[Unscheduled: bounded CLI and Action/MCP readiness waits]
    AGENT_EXECUTOR_LOSS_NOTICE[Unscheduled: tell agents when executor restarts or kills lose their processes]
    CENTRAL_EXECUTOR_LIFECYCLE_DESIGN[Decision: central Session execution and Environment lifecycle]
    ENVIRONMENT_QUIESCENCE_DESIGN[Decision: Environment stop, Session settlement and unused-Environment deletion]
    SESSION_ARCHIVE_CONTRACT[Deferred decision: what archiving a Session means]
    CENTRAL_EXECUTOR_LIFECYCLE_DESIGN -. related execution lifetime .-> ENVIRONMENT_QUIESCENCE_DESIGN
    VM_RAM_SUSPEND -. related suspend semantics .-> ENVIRONMENT_QUIESCENCE_DESIGN
    RUNNER_BUSY_TRACKING -. related .-> CENTRAL_EXECUTOR_LIFECYCLE_DESIGN
    AGENT_RESUME_NOTICE -. related .-> CENTRAL_EXECUTOR_LIFECYCLE_DESIGN
    RUNNER_BUSY_TRACKING -. related .-> AGENT_RESUME_NOTICE
    ENVIRONMENT_SUSPEND_MODES_DESIGN[Decision: distinct suspend modes, section 4] -. multi-mode notice .-> AGENT_RESUME_NOTICE
    RUNNER_BUSY_TRACKING[Unscheduled: the runner counts terminals and background processes as busy]
    SESSION_ACTIVITY_STREAM[Design: ordinary input with optional activity hints]
    SAMPLER_NOTICE_DELIVERY_DESIGN[Design: identify an opportunity to process a notice]
    SESSION_ACTIVITY_STREAM --> SAMPLER_NOTICE_DELIVERY_DESIGN
    SAMPLER_NOTICE_DELIVERY_DESIGN --> CI_WAKE_PACING[Compare batching on busy PRs]
    CI_WAKE_BASELINE[Replay missed corrections on current delivery] --> CI_WAKE_PACING
    RESUME_CREDENTIALS_VALID[Decision: optional grants versus resume prerequisites]
    VOLUME_LAYOUT_CONVERSION -. future incompatible edits only .-> ENVIRONMENT_SPEC_EDIT
    WORKSPACE_NODE_PORTABILITY -. related .-> ENVIRONMENT_ARCHIVE
    VM_RAM_SUSPEND[Unscheduled: suspend a VM to disk with its RAM, section 4]
    DISPATCHER_SEND_AUTHORIZATION_GENERALIZE[Deferred: scoped sender grants beyond v0 service trust]
    STATE_VOLUME_BLOCK --> STATE_VOLUME_VIRTIOFS_RETIRE[Deferred: retire the superseded state attachment]
    IDLE_SUSPEND_UI_DRIVE[Operator: remaining VM idle-suspend/send-to-wake UI drive]
    VM_RAM_SUSPEND -. the same experience, resuming with memory kept .-> IDLE_SUSPEND_UI_DRIVE
```

### `STATE_VOLUME_BLOCK` — block storage for Pod and VM state and workspace

**Deferred, operator 2026-10-25 PDT.** Decide [PVC modes, mount and format ownership](vm_block_storage.md#deferred-endpoint)
for Pod and VM state and workspace. Verify persistence and compatibility before retiring VM state
virtiofs. Independent of all-node provisioning and fresh VM trials.

### `NODE_LOCAL_BLOCK_STORAGE` — node-local block volumes on every node

**Unscheduled, operator 2026-10-13 PDT.** Verify capacity enforcement, node affinity and both
required volume modes on every node under [#4717](https://github.com/agentydragon/ducktape/issues/4717).
[Strict-local classes](../../cluster/cdk8s/piraeus_storage.py) alone cannot establish coverage.
This gates neither Environment ownership nor the workspace layout contract. Moving data is separate.

### `STATE_VOLUME_VIRTIOFS_RETIRE` — delete the superseded state attachment

**Deferred until `STATE_VOLUME_BLOCK` is active and old workloads are gone.** Verify Pod and VM
persistence first. Remove only obsolete state mounts, UID workarounds, configuration paths, tests and
docs. Preserve other virtiofs users, including the credential mounts. Any data drops need a separate cutoff PR.

### `VOLUME_LAYOUT_CONVERSION` — explicit offline volume conversion

**Unscheduled, much later (operator 2026-10-13 PDT).** Keep rejecting
[incompatible layouts](../controlplane/environments/docs/environment_storage.md#formatting-and-conversion).
A future converter needs a stopped Environment, explicit destination, verified data and metadata,
a crash-safe binding switch and separate authorization for source cleanup.
Neither compatible edits nor fresh VM trials need it.

### `ENVIRONMENT_SPEC_OVERRIDES` — edit settings for one Environment in the app

**Low priority, operator 2026-12-11.** Choose editable Pod fields and when suspension or
replacement is required. Start with setting and clearing node placement for one Environment.
Show when it takes effect, requested and actual nodes and scheduling conflicts including volume
affinity. [Moving data](#workspace_node_portability--move-a-workspace-between-nodes) is separate.

### `ENVIRONMENT_SPEC_EDIT` — edit a suspended Environment's spec or kind

**Unscheduled, operator 2026-10-13 PDT.** Allow an explicit spec or Pod/VM kind change in
the app only while suspended. Before replacing the workload, reject incompatible retained
[state and workspace layouts](../controlplane/environments/docs/environment_storage.md). Preserve compatible volumes and
keep the preset label accurate. No dependency on `VOLUME_LAYOUT_CONVERSION`.

### `WORKSPACE_NODE_PORTABILITY` — move a workspace between nodes

**Unscheduled, later (operator 2026-10-13 PDT).** Compare VolSync, object storage and direct
copy for moving a node-local workspace while suspended. Verify data and layout on the new node.
Independent of replicated storage.

### `ENVIRONMENT_AUTODISKFUL` — consider auto-diskful storage for Environments

**Decision, unscheduled (operator 2026-10-26 PDT).** For Pod state and workspace,
[compare strict-local placement and OVH auto-diskful replication](vm_block_storage.md#pod-placement).
Bring the operator a costed recommendation. Schedule migration and activation separately if
selected. No cutover authorized. Copy-based moves can proceed independently.

### `ENVIRONMENT_ARCHIVE` — a suspended Environment archived to object storage

**Unscheduled idea, operator 2026-10-13 PDT.** Consider moving suspended Environment volumes to
restic or S3 to free node space. Show archive status and location. Require rehydration before
start and preserve layout and retained identity. Share copy work with `WORKSPACE_NODE_PORTABILITY`.

```mermaid
flowchart TD
    ENVIRONMENT_GENERIC_SPLIT[Unscheduled: split the generic Environment from the runner's sealing]
    RUNNER_IMAGE_LAYERING_DESIGN[Decision: what carries the runner, harnesses and per-Environment tools]
    ENVIRONMENT_GENERIC_SPLIT -. related .-> RUNNER_IMAGE_LAYERING_DESIGN
    RUNNER_IMAGE_LAYERING_DESIGN --> RUNNER_LAYERING_VM[Paused: a guest takes runner and tools from separate images]
```

### `ENVIRONMENT_GENERIC_SPLIT` — separate the generic Environment from the runner's sealing

**Unscheduled, operator 2026-10-13 PDT.** Choose a resource, controller or package boundary
for reusable Pod/VM lifecycle and retained state. Keep sealing, connectivity and idle suspension
in the runner-aware layer and Dispatcher outside both. [Control ADR](../controlplane/docs/adr_environment_session_control.md)

### `RUNNER_IMAGE_LAYERING_DESIGN` — what carries the runner, the harnesses and the tools

**Decision, operator 2026-10-13 and 15 PDT.** Compare [separate disks or a two-stage guest](kubevirt_environments.md#independent-tools-and-harness-updates)
and the equivalent Pod layout. Require independent updates and additive trials. Decide whether
RAM headroom stays VM-only, whether harnesses need their own layer and whether to abstract
runtime classes. The generic controller split is independent.

### `RUNNER_LAYERING_VM` — a guest takes the runner, harnesses and tools from separate images

**Paused since 2026-10-20 PDT.** After `RUNNER_IMAGE_LAYERING_DESIGN`, start with KubeVirt
(operator choice). Boot a lean guest with [separate tools](kubevirt_environments.md#independent-tools-and-harness-updates).
Show that updating tools or the runner leaves the guest build unchanged. Preserve state, ownership
and resource budgets. Resource acceptance on the existing guest can proceed.

### `IDLE_SUSPEND_UI_DRIVE` — finish the VM staging UI drive

**Operator, VM only.** Keep the [2026-10-17 Codex acceptance](../docs/runner_delivery_and_harness_design.md#rollout-and-rollback).
In the staging app, let a VM idle for five minutes and send a composer message. Verify suspension,
wake and delivery. Record the backend, context, workspace and process survival actually observed.
[Automated coverage](../system_tests/deployment/README.md#environment-lifecycle-coverage) leaves this UI check open.

### `AGENT_RESUME_NOTICE` — tell agents when their Environment was suspended and resumed

**Unscheduled, operator 2026-10-13 PDT.** Extend [incarnation reporting](../sampler/SPEC.md#runtime-and-effects)
to distinguish intentional suspension from a crash. Choose the delivery owner and wording.
Report mode, duration, incarnation and what survived for memory, processes, terminals and workspace.
Test retained, lost and unknown state. Coordinate with `RUNNER_BUSY_TRACKING`.
`ENVIRONMENT_SUSPEND_MODES_DESIGN` gates multi-mode notices only.

### `ENVIRONMENT_READINESS_WAIT` — wait for environment readiness in client adapters

**Unscheduled, clients only.** Consume `WatchEnvironment` in CLI and Action/MCP adapters with
a caller-selected timeout. Distinguish resume acceptance from readiness and return typed timeout,
source error or target change. Keep the watch RPC unchanged.

### `AGENT_EXECUTOR_LOSS_NOTICE` — tell agents when executor restarts or kills lose their processes

**Unscheduled, operator 2026-10-29 PDT.** Choose notice ownership and deduplication for
[executor loss](../debug/2026_12_12_staging_wedges.md#october-29--executor-loss-report).
Restart or kill an executor shared by several Sessions. Notify each affected Session of lost
handles, jobs and terminals, surviving state and observed cause or uncertainty. Avoid inferring
Pod restart or file loss. No automatic replay or dependency on suspend notices.

If the harness dies mid-turn, wait for readiness and send the same Session one continuation
identifying the interrupted work and any known cause. Let the agent check uncertain effects
before retrying. Test repeated recovery, idle Sessions and executor loss with a live harness.
Only the interrupted harness should start another turn.

### `RUNNER_BUSY_TRACKING` — the runner counts terminals and background processes as busy

**Unscheduled, operator 2026-10-14.** Beyond active Execution connections, decide which
terminals, VM console attachments and background work should [block suspension](../controlplane/environments/SPEC.md#incarnations)
and who reports them. Test detach, a process outliving a turn and Runtime restart.
Coordinate lost-state notices with `AGENT_RESUME_NOTICE`.

### `CENTRAL_EXECUTOR_LIFECYCLE_DESIGN` — central Session execution and Environment lifecycle

**Decision, unscheduled.** For [#18311](https://github.com/agentydragon/ducktape/issues/18311),
compare automatic wake and activity holds, explicit model controls and a combination.
Map wake, busy and authorization owners. Without a fixed Environment, the question is per call
(`SAMPLER_MULTI_ENVIRONMENT_EXECUTION`). Cover suspended requests, long jobs, disconnects,
recovery and eventual idleness. Preserve wake policy, Environment UID and incarnation fences
and unknown outcomes without replay.

### `SESSION_ARCHIVE_CONTRACT` — what archiving a Session means

**Deferred decision.** Review [the operator's proposal to release bindings](session_lifecycle.md#which-bindings-should-archive-release)
with [Identity ownership](#identity_ownership_design--who-owns-an-identity-and-what-binds-to-it)
and [Session lifetime](#session_and_inbox_lifetime--decide-session-and-inbox-lifetimes).
Specify safe settlement, protection of shared claims and restart after Identity loss.
Preserve existing archives, History, cancellation and explicit reopen.

### `ENVIRONMENT_QUIESCENCE_DESIGN` — redesign Environment stopping and Session settlement

**Decision, unscheduled.** Review [what must stop](service_and_storage_boundaries.md#what-must-stop-before-an-environment-can-go-away)
and [deletion cases](session_lifecycle.md#when-can-deletion-skip-the-runtime). Assign admission,
execution, sealing, History delivery and teardown across Controller, Dispatcher, Gateway,
Runtime, Execution and History. Coordinate with `CENTRAL_EXECUTOR_LIFECYCLE_DESIGN` and
`ENVIRONMENT_SUSPEND_MODES_DESIGN`.

Require a testable migration that preserves current guarantees. Cover provably unused Environments,
deletion without starting a never-scheduled Pod and supported recovery or deletion when a Runtime
cannot return. Identify durable proofs and race handling across Pod and KubeVirt.
Schedule implementation only after review.

### `SESSION_ACTIVITY_STREAM` — schedule inbox notices by Session idleness

**Design first.** Find the [minimum input API](inbox_delivery_interfaces.md#ordinary-input)
for an unmodified harness. Try ordinary messages alone, including a serial caller. Check a
third harness beyond Codex and Claude before requiring turn visibility. Review the
[API boundaries](inbox_delivery_interfaces.md) and identify which host, adapter
and Dispatcher interfaces need to change. Demonstrate delivery with no activity feed and
after losing an optional feed.
Compare [current inbox timing](../controlplane/session_dispatcher/dispatcher/README.md#contract)
with one minute of Session idleness capped at ten minutes from the first pending entry.
Decide whether Dispatcher can use [host observations](../controlplane/session_dispatcher/dispatcher/SPEC.md#harnesshost-activity-observation)
and how notices progress when activity is unknown. Keep Environment suspension on live Runtime facts.

### `SAMPLER_NOTICE_DELIVERY_DESIGN` — schedule inbox notices by agent progress in the sampler

**Design after the activity survey.** Compare timing ordinary input notices with delivering pending work
at a safe sampler turn boundary. Start with coalescing while a notice is queued or the agent
has had no chance to act. Define that opportunity using queued input, model turns and tool waits.
Keep request-level cooperation local to the sampler. Admission alone cannot establish progress.
Keep entries durable, acknowledgements explicit and wake authority unchanged.

Review deterministic burst, idle-agent and restart cases with a bounded fallback when signals
are late or lost. Keep [generic idleness](#session_activity_stream--schedule-inbox-notices-by-session-idleness)
independent of sampler-specific signals.

### `DISPATCHER_SEND_AUTHORIZATION_GENERALIZE` — replace v0 service trust with scoped sender grants

**Deferred, independent of delivery design.** Scope direct service trust by caller proof,
destination and operation. Test revocation while queued and separate wake checks.
Preserve [Identity rechecks](session_send_authority.md), [Action delegation](../controlplane/session_dispatcher/dispatcher/SPEC.md#delegated-callers)
and the [deletion fence](../controlplane/session_dispatcher/dispatcher/SPEC.md#deletion-admission-fence).
Keep [component grants](../../cluster/cdk8s/agentplane/control_plane_workload.py) separate from
delegation. Do not extend App or notification privileges to agents or other services.
The operator limited orchestration to Action Decisions until migration (2026-10-26).

### `RESUME_CREDENTIALS_VALID` — grants and tokens still valid after a long suspension

**Operator decision.** Should missing grants block resume? Prefer optional grants without
renewing expired or revoked bindings. Otherwise identify prerequisites durably and define
missing-grant reporting and operator re-grant. Check credential rotation on resume,
Secret writer responsibility, [policy expiry](../policy/SPEC.md#expiry) and
[RBAC reconciliation](../policy/SPEC.md#revocation-timing).

## 8. Ownership and naming cleanup

[Cleanups](#15-cleanups) tracks `HISTORY_DATABASE_RENAME`.
The [Agentplane TODO](../TODO.md) tracks the Sandbox-to-Environment rename separately.
[Preserve staging data](../docs/staging_data_preservation.md). Stop for the operator before
deleting rows or columns, including Session identities and History.

```mermaid
flowchart TD
    HISTORY_SERVICE_RENAME[Unscheduled: rename History to the Journal service]
    APP_SERVER_NAME[Low priority: a better name for the App server]
```

### `HISTORY_SERVICE_RENAME` — rename History to the Journal service

**Unscheduled, name decided 2026-11-14 UTC.** Apply [Journal](../docs/adr_journal_and_thread.md)
to protos, images, `agentplane/history_service`, docs and [tags](environment_tags.md#tags).
Coordinate the [database rename](#history_database_rename--name-the-database-for-its-owner).

### `APP_SERVER_NAME` — a better name for the App server

**Low priority; operator, 2026-12-26: keep `app` for now, rename if a better name comes up.**
`agentplane/app/` holds the browser's server: operator auth, the plain upstream proxies and frontend
config, plus features without an owning service yet (drafts, Session titles, notice acknowledgements,
system status, journal stats). `app` matches the Deployment; a rename covers the directory,
Deployment, image and SVID together. Considered and not taken: `bff`, `web_edge`, `web_gateway`,
`console` (already the VM console).

## 10. Runner ingress and control split

[Runner control and Event ingress](../docs/runner_control.md#event-ingress) use independent routes.

```mermaid
flowchart TD
    RUNNER_JOURNAL_TRIM[Unscheduled: runners stop keeping what the ingress committed]
    HISTORY_INGRESS_OUTCOME_DESIGN[Unscheduled decision: item completion and command outcome conflicts at History ingress]
```

### `RUNNER_JOURNAL_TRIM` — runners stop keeping what the ingress committed

**Unscheduled, operator 2026-10-12 PDT.** Consider dropping ingress-acknowledged entries
behind a flag with full persistence selectable. Determine what cursors, seal state and entries
a lost push, resumed harness or revived incarnation still needs. [Delta settlement](task_freezer.md#runner_journal_settlement--settle-deltas-in-the-runner-journal-too) remains deferred.

### `HISTORY_INGRESS_OUTCOME_DESIGN` — item completion and command outcome invariants at History ingress

**Decision, unscheduled (operator 2026-11-10).** Define item completion and command outcomes
separately. The [fold](../history_service/internal/sessionfold/fold.go) tolerates
`HarnessUserMessageConfirmed` then `CommandFailed` for the same `SubmitInput` only for
`session blocked by unresolved effects`. Other conflicts can stall projection after
[cursor-valid append](../history_service/internal/storage/store.go).

Compare rejection before commit, a visible anomaly with continued projection and explicit
recovery. Prefer raw evidence and per-Session availability. Rejection needs bounded runner
recovery so later cursors can reach History. Review replay and conflict examples within a batch,
across pages and under concurrent Push calls. Define atomicity and recovery for malformed
histories. Schedule implementation only if the operator chooses a protocol change.

## 11. History reads and follows

[History reads](../history_service/README.md#read-and-follow-one-session) · [Browser fold](../docs/session_view_sync.md) · [Session view budgets](session_view_budgets/README.md)

```mermaid
flowchart TD
    JOURNAL_STORAGE_BASELINE[Measure retained bytes and growth after packing]
    SAMPLER_JOURNAL_AUDIT[Ready: read-only exact journal coverage and exclusions]
    BACKUP_RESTORE_HOLD[Hold: backups deleted; no re-enable or journal deletion]
    SAMPLER_JOURNAL_AUDIT -->|verified coverage and exclusions| SAMPLER_JOURNAL_RETENTION_DESIGN[Decision: who keeps exported Sampler entries]
    SAMPLER_JOURNAL_RETENTION_DESIGN -->|only if History owns the prefix| SAMPLER_JOURNAL_PRUNE_TRIAL[Held: prune one protected Sampler prefix]
    BACKUP_RESTORE_HOLD -. no protection or deletion .-> SAMPLER_JOURNAL_PRUNE_TRIAL
    PROVIDER_DIAGNOSTICS_DESIGN[Decision: owners and lifetimes of parsed provider records]
    LANGFUSE_ATTEMPT_LINKS[Unscheduled design: link Session model calls to Langfuse] -->|trace coverage for final review| PROVIDER_DIAGNOSTICS_DESIGN
    CENTRAL_DELTA_SETTLEMENT[Unscheduled: drop central Sessions' completed streamed deltas]
    SAMPLER_CONTEXT_RETENTION[Measure the minimum state needed to continue hosted Sessions]
    HISTORY_BODY_SHARING[Measure repeated bodies in History events and projections]
    CODEX_EXCLUSIONS_CHECK[Verify response exclusions by route]
    SAMPLER_EXPORT_COALESCING_TRIAL[Deferred: trial bounded Sampler export coalescing]
    JOURNAL_STORAGE_DESIGN[Decision: efficient retained event storage]
    JOURNAL_STORAGE_BASELINE -->|measured baseline for final comparison| JOURNAL_STORAGE_DESIGN
    JOURNAL_REPRESENTATION_DESIGN[Decision, unscheduled: History as stored journals]
    NATIVE_HARNESS_INTERFACES_DESIGN[Decision, unscheduled: native harness interfaces past the Runtime]
    JOURNAL_REPRESENTATION_DESIGN -. if (a): journal view before the Runtime stops deriving Events .-> NATIVE_HARNESS_INTERFACES_DESIGN
    SESSION_ACTIVITY_STREAM[Design: ordinary input with optional activity hints, section 7]
    THREAD_READ_POLICY[Blocked: ServiceAccount archive reads, section 3]
```

Revisit replacing `ReadSessionEvents` with `FollowSession` and `follow = false` once callers can
preserve bounded reads and the browser's raw observation detail through the HTTP facade.
Automatic titles remain deferred under
[`THREAD_TITLE_GENERATION`](task_freezer.md#thread_title_generation--revisit-automatic-thread-titles).

### `BACKUP_RESTORE_HOLD` — respect the current backup disablement

**Operator hold, 2026-12-17.** Staging backups disabled and deleted. No re-enable,
journal protection, Sampler journal deletion or rollback retirement without new operator
direction. Neither [historical restores](../debug/storage/2026_12_15_archive.md) nor
`archive OK` proves current recovery. Require [fresh restore evidence](storage_representations.md#verify-archive-recoverability)
before protection, deletion or retirement of the rollback path.

### `LANGFUSE_ATTEMPT_LINKS` — link a Session's model calls to Langfuse

**Unscheduled, low priority. Design first (operator 2026-12-25 18:15 UTC).** Compare extending
[Session searches](../frontend/SPEC.md#langfuse-trace-links) with a Sampler CLI link.
Decide whether metadata suffices or a trace ID is needed. Match verified
[Sampler attribution](../llm_ingress/README.md#trusted-central-session-attribution)
in [LiteLLM metadata](../../cluster/cdk8s/litellm/docs/langfuse_tracing.md#agentplane-metadata)
by `session_id` and `attempt_id` (intent), checking `attempt_no`. Retries share `step_id`.
Decide whether to link Claude and Codex calls with no verified Session. Their
[own headers](../TODO.md) cannot establish Agentplane attribution.

Review the entry point, URL format and [coverage cases](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)
before implementation. Distinguish retries and shared Identities, explain missing or partial
traces, enforce Langfuse access and keep prompts and responses out of URLs. Bring coverage
gaps to diagnostics review without waiting for UI rollout.

### `PROVIDER_DIAGNOSTICS_DESIGN` — decide whether to retain provider exchanges and where

**Partly decided, 2026-12-17.** Keep raw HTTP capture retired. Use parsed evidence
and Langfuse where available. Distinguish reconstruction from exact bytes.
[A short-lived recorder](task_freezer.md#llm_http_recorder--short-lived-raw-http-debugging) needs a concrete debugging case.

Draft [per-harness policy](service_and_storage_boundaries.md#who-retains-raw-events-for-each-harness)
now. For review, combine the [reader inventory](../debug/storage/2026_12_18_sampler.md#readers-and-lifetimes),
[fragment measurements](storage_representations.md#verify-provider-evidence) and Langfuse coverage.
Name owners, readers, handoff, deletion, expiry and recovery needs for Claude, Codex and Sampler.
Decide completed intent lifetime separately from diagnostic payloads.

### `CENTRAL_DELTA_SETTLEMENT` — consider dropping central Sessions' streamed deltas

**Unscheduled, keep deltas for now (operator 2026-12-22).** [Native settlement](../history_service/README.md#delta-settlement)
leaves [central deltas](../debug/storage/README.md#december-22) in both journals.
Before dropping any, prove that stored `response.output_item.done` reproduces the item's
[provider and derived deltas](../sampler/internal/sessionstore/provider_evidence.go) exactly.
Include a background migration for existing entries.

### `SAMPLER_CONTEXT_RETENTION` — measure what Sampler still needs after compaction

**Ready, read-only.** For [minimal retention](service_and_storage_boundaries.md#minimal-sampler-retention),
compare equal [active contexts](../sampler/SPEC.md#implementation-and-database-ownership)
with different histories after compaction. Count unique bytes pinned by old items, frozen
requests and completed intents. Identify expiry limits for offline continuation, retries,
model changes, inspection and recovery. Separate diagnostics and the exported tail.

### `HISTORY_BODY_SHARING` — measure repeated bodies in History

**Ready, read-only.** Measure [one immutable body](storage_representations.md#share-bodies-across-events-and-projections)
across native frames, semantic events and projections, net of references and indexes.
Preserve distinct calls, source links and revision reads. Changing the fold waits for `JOURNAL_REPRESENTATION_DESIGN`.

### `CODEX_EXCLUSIONS_CHECK` — verify response exclusions by route

**Partially verified.** Extend the [matched probe](storage_representations.md#verify-codex-response-exclusions)
to remaining subscription and direct API routes. Report header support, aggregate usage and
wire and storage savings.

### `JOURNAL_STORAGE_BASELINE` — measure staging journal packing

**Read-only baseline.** Measure daily growth and bytes per retained event against
[November](../debug/storage/2026_11_13_growth.md#november-24-recurrence) and
[post-vacuum sizes](../debug/storage/README.md#december-25). Separate backfill from new traffic.
Report [append sizes and partial seals by kind](storage_representations.md#journal-operations) before tuning.

### `SAMPLER_JOURNAL_AUDIT` — verify exported prefixes

**Ready, read-only.** Repeat the [exact audit](../sampler/docs/journal_audit.md) with
a 4,096-entry tail after [HTTP cleanup](../debug/storage/2026_12_19_cleanup.md#http-body-cleanup).
Report matching whole prefixes, bytes, [exclusions and inspection limits](sampler_journal_retention.md#decision-and-preview).
Checkpoint agreement alone cannot establish equality. No protection or deletion.

### `SAMPLER_JOURNAL_RETENTION_DESIGN` — decide how much exported history Sampler keeps

**Operator decision after the audit.** Keep both journals, read old cursors from the
producer or let History protect originals? Prefer a [bounded local tail](sampler_journal_retention.md#decision-and-preview)
with History protection. Review independent restores, disabled export, deletion and rollback.
Decide whether to trial one idle Session and what a future zero tail would require.

### `SAMPLER_JOURNAL_PRUNE_TRIAL` — test one protected prefix

**Held by `BACKUP_RESTORE_HOLD`.** Require History ownership, explicit trial approval,
release of the hold and [restore, reader, rollback and proof checks](sampler_journal_retention.md#implementation-and-validation-gates).
Limit to one idle Session and one page with at least 4,096 entries retained locally.
Verify exact History replay, export and continuation. Measure WAL and space reuse before
considering expansion. No backup re-enable.

### `SAMPLER_EXPORT_COALESCING_TRIAL` — deferred staging experiment

**Deferred. Keep the window at zero.** Outside [maintenance windows](../debug/storage/2026_12_18_sampler.md#between-the-history-scan-and-its-retry), compare the
[50 ms, 64-entry trial](../sampler/README.md#apb-v1-journal-blocks-and-verification)
against a matched zero-window control. Keep the 512-entry cap, byte budgets, packing thresholds
and workload fixed. Measure backlog, visibility, write cost and catch-up. Check ordered replay,
digests and commit-before-ACK. Restore zero and record results and rollout decision before
changing defaults.

### `JOURNAL_STORAGE_DESIGN` — choose how to store retained event values

**Operator decision requested 2026-11-24.** Begin [storage comparisons](storage_representations.md#journal-storage-decision)
now. Use `JOURNAL_STORAGE_BASELINE` for final review. Prefer engine-managed compression if
it preserves simple writes, lookups, scans, Sampler recovery, History replay and Session
deletion. Include alternative backends and keeping today's format. Bring measured costs to
the operator before implementation.

[Duplicated packing](storage_representations.md#packing-on-both-sides-of-export) can follow
the block-size experiment without gating tuning. Coordinate retained content with
`JOURNAL_REPRESENTATION_DESIGN`.

### `JOURNAL_REPRESENTATION_DESIGN` — History as stored journals

**Decision, unscheduled. Implementation deferred 2026-12-23.** Compare stored projections with
verbatim [journals](../docs/adr_journal_and_thread.md) rendered by kind on read. Prefer the
latter. Define common inputs, turns, status and usage. Can [adapter normalization](native_harness_interfaces.md#output)
go too? Account for the [browser fold](../docs/session_view_sync.md). Decide input separately.

Before [sharing bodies](storage_representations.md#share-bodies-across-events-and-projections),
measure copies and settle representation, ownership, read authority, retention, replay and
continuation. Evaluate OTel/Langfuse fidelity and expiry separately from durable recovery.
Demote History only where the [Thread trial](thread_spike.md#history-while-threads-mature)
succeeds. Preserve standalone inspection and command reconciliation.

### `NATIVE_HARNESS_INTERFACES_DESIGN` — expose native harness interfaces past the Runtime

**Decision, unscheduled.** Revisit [translation ownership](native_harness_interfaces.md)
when features such as driver-hosted tools exceed the common commands. Compare (a) forwarding
the native protocol with translation in Dispatcher and (b) full Runtime translation.
Prefer (b), the operator's default, with typed extensions per kind and common commands in
Runtime and central sampler. Under (a), keep translation out of Environments and wait for
`JOURNAL_REPRESENTATION_DESIGN`'s journal view before dropping derived Events.

## 13. Delivery boundaries, APIs and harness identity

Decision nodes authorize no runtime changes.
[Delivery and harness design](../docs/runner_delivery_and_harness_design.md) ·
[Session and Environment model](session_environment_model.md) ·
[API boundaries](../docs/service_boundaries.md#http-and-grpc-boundaries)

```mermaid
flowchart LR
    DISPATCHER_PERSISTENCE_MODEL_DESIGN[Decision: immediate-or-fail send]
    SESSION_DATA_OWNERSHIP_DESIGN[Later decision: Session data and service boundaries]
    KUBERNETES_UID_CHECK_AUDIT[Unscheduled: audit Kubernetes name and UID checks]
    SESSION_IDENTITY_CONTRACT[Decision: Session identity and shared-Environment admission]
    ENVIRONMENT_IDENTITY_BINDING_DESIGN[Decision: Environment Identity binding and Session creation order]
    SESSION_IDENTITY_PROVISIONING_DESIGN[Deferred decision: Session-scoped identities]
    SESSION_MANAGED_IDENTITY[Deferred: provision Session-scoped identities]
    SESSION_NATIVE_IDENTITY_WORKFLOW[Blocked: native Sessions in a new Environment with an existing Identity]
    ENVIRONMENT_SHARED_IDENTITY[Environments sharing an Identity, section 3]
    SESSION_ACCESS_GROUPING_DESIGN[Decision: Session access grouping and tags]
    SAMPLER_MULTI_ENVIRONMENT_EXECUTION[In flight: Sampler Sessions use any Environment of their Identity]
    CENTRAL_SESSION_ENVIRONMENT_WRITERS[Blocked: writers stop sending the Environment]
    CENTRAL_SESSION_ENVIRONMENT_CONTRACT[Blocked: retire the fixed executor]
    CENTRAL_EXECUTOR_LIFECYCLE_DESIGN[Decision: central execution and Environment lifecycle, section 7]
    SESSION_ENVIRONMENT_SETUP_DESIGN[Decision: setup for hosted harness Sessions; checkouts by instruction]
    SESSION_IDENTITY_ENFORCEMENT[Blocked: enforce identity in shared Environments]
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT[In flight: services accept a Sampler Session without an Environment]
    SESSION_LIFETIME_IMPLEMENTATION[Blocked: implement reviewed Session and inbox lifetimes]
    CENTRAL_SESSION_NOTIFICATIONS[In flight: subscriptions and inbox for Sampler Sessions without an Environment]
    DELIVERY_DESTINATION_AUTHORITY_DESIGN[Decision: send authority and internal fencing]
    COMMAND_ADMISSION_REFUSAL_DESIGN[Decision: authoritative command admission refusals]
    SAMPLER_BLOCK_CAUSE_DESIGN[Decision: persist or derive evidence for remaining blocks]
    SAMPLER_ADMIN_API_DESIGN[Decision: authority for residual recovery and compaction]
    SESSION_AND_INBOX_LIFETIME[Decision: Session and inbox lifetimes after environment deletion]
    MAILBOX_NOTICE_DELETED_ENVIRONMENT[Blocked: resolve notices without a live placement]
    ENVIRONMENT_DELETE_OPEN_SESSIONS[Decision, not released: Environment deletion with open Sessions]
    SESSION_HISTORY_PRESENTATION[In flight: App views show Sessions without an Environment]
    TURN_STATE_PLACEMENT_DESIGN[Unscheduled: decide where turn states live]
    CENTRAL_EXECUTOR_LIFECYCLE_DESIGN -. if calls wake .-> SAMPLER_MULTI_ENVIRONMENT_EXECUTION
    SAMPLER_PROCESS_RPC_TOOLS[In flight: process tools run commands without an Environment] -. keeps or deletes the per-call tools .-> SAMPLER_MULTI_ENVIRONMENT_EXECUTION
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> CENTRAL_SESSION_ENVIRONMENT_WRITERS
    CENTRAL_SESSION_ENVIRONMENT_WRITERS --> CENTRAL_SESSION_ENVIRONMENT_CONTRACT
    SESSION_IDENTITY_CONTRACT --> SESSION_IDENTITY_ENFORCEMENT
    SESSION_IDENTITY_CONTRACT --> SESSION_MANAGED_IDENTITY
    SESSION_IDENTITY_PROVISIONING_DESIGN --> SESSION_MANAGED_IDENTITY
    SESSION_IDENTITY_CONTRACT --> SESSION_NATIVE_IDENTITY_WORKFLOW
    ENVIRONMENT_IDENTITY_BINDING_DESIGN -. if unbound creation is selected .-> SESSION_NATIVE_IDENTITY_WORKFLOW
    SESSION_MANAGED_IDENTITY -. optional Session-scoped Identity .-> SESSION_NATIVE_IDENTITY_WORKFLOW
    ENVIRONMENT_SHARED_IDENTITY --> SESSION_NATIVE_IDENTITY_WORKFLOW
    SESSION_IDENTITY_ENFORCEMENT --> SESSION_NATIVE_IDENTITY_WORKFLOW
    SESSION_ENVIRONMENT_SETUP_DESIGN -. Sampler Sessions drop setup .-> CENTRAL_SESSION_WITHOUT_ENVIRONMENT
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> SESSION_HISTORY_PRESENTATION
    SESSION_HISTORY_PRESENTATION --> CENTRAL_SESSION_ENVIRONMENT_WRITERS
    SESSION_AND_INBOX_LIFETIME --> SESSION_LIFETIME_IMPLEMENTATION
    SESSION_IDENTITY_CONTRACT -. independent identity .-> SESSION_LIFETIME_IMPLEMENTATION
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT -. central lifecycle .-> SESSION_LIFETIME_IMPLEMENTATION
    SESSION_AND_INBOX_LIFETIME -. stopped Sessions .-> MAILBOX_NOTICE_DELETED_ENVIRONMENT
    SESSION_AND_INBOX_LIFETIME -. stopped Sessions .-> ENVIRONMENT_DELETE_OPEN_SESSIONS
    RECORD_COLOCATION_DESIGN[Unscheduled: which records share a database or service] -. same block or cascade question .-> ENVIRONMENT_DELETE_OPEN_SESSIONS
    LINKED_DELETE_RULES[Decision: one deletion rule per kind of link] -. rule for live use .-> ENVIRONMENT_DELETE_OPEN_SESSIONS
    SESSION_IDENTITY_CONTRACT -. identity review .-> SESSION_ACCESS_GROUPING_DESIGN
    SESSION_AND_INBOX_LIFETIME -. lifetime review .-> SESSION_ACCESS_GROUPING_DESIGN
    SESSION_ACCESS_GROUPING_DESIGN -. cross-principal access .-> CENTRAL_SESSION_NOTIFICATIONS
    CENTRAL_SESSION_WITHOUT_ENVIRONMENT --> CENTRAL_SESSION_NOTIFICATIONS
    HARNESS_IDENTITY_DESIGN[Decision: private store and native Session mapping]
    RUNNER_STORE_SESSION_IDENTITY[Blocked: implement reviewed private mapping]
    RUNNER_IDENTITY_LEGACY_CLEANUP[Blocked: retire old identity assumptions]
    IDLE_SUSPEND_UI_DRIVE[Operator: remaining VM idle-suspend/send-to-wake UI drive, section 7]
    RUNNER_HARNESS_OBJECTS_DESIGN[Decision: process diagnostics and placement, section 3]
    RUNNER_STORE_SESSION_IDENTITY --> RUNNER_IDENTITY_LEGACY_CLEANUP
    HARNESS_IDENTITY_DESIGN --> RUNNER_STORE_SESSION_IDENTITY
    HARNESS_IDENTITY_DESIGN --> RUNNER_HARNESS_OBJECTS_DESIGN
    RUNTIME_SERVICE_ADDRESSES_DESIGN[Decision, unscheduled: address HarnessHost and Executor apart from their Environment]
    RUNTIME_INCARNATION_FENCE_DESIGN[Decision, unscheduled: keep the Runtime incarnation fence at all]
    PROCESS_OWNERSHIP_DESIGN[Decision, deferred: who owns a ProcessService process]
    PROCESS_OWNERSHIP_DESIGN --> EXECUTOR_SESSION_RETIREMENT[Blocked: Sampler moves to ProcessService; OpenSession goes]
```

### `DISPATCHER_PERSISTENCE_MODEL_DESIGN` — decide on an immediate-or-fail send

**Decision.** Offer [immediate-or-fail send](../docs/runner_delivery_and_harness_design.md#delivery-service-and-persistence-alternatives)
within mandatory Dispatcher PostgreSQL and queue admission (operator, 2026-11-02)?
Set the return point, ordering, cancellation and lost-reply behavior.
Keep unrelated Environment operations independent of the queue.

### `TURN_STATE_PLACEMENT_DESIGN` — decide where turn states live

**Unscheduled (operator, 2026-11-17 06:40 UTC).** With `SESSION_DATA_OWNERSHIP_DESIGN`,
map owners, readers and lifetimes for active turns, admitted commands, endings,
causes and initiators across [HarnessHost](../harness_host/README.md#session-status),
[Dispatcher activity](../controlplane/session_dispatcher/dispatcher/SPEC.md#harnesshost-activity-observation),
Journal and History. Do readers need `{turn_id, status, cursor}` or only status?

- Resolve the operator's failed Chat Completions turn with a lingering active
  badge. Trace output exhaustion and rejected streamed tool calls through host,
  watch and app. Clear activity without further input, live and after reload.
- Show interrupted sampler turns with uncertain effects distinctly from
  readiness or a remaining host block. Review the map and scope follow-ups.

### `SESSION_DATA_OWNERSHIP_DESIGN` — review Session data, services and databases

**Later review (operator, 2026-11-04).** Compare [Session data owners](session_environment_model.md#session-keyed-data-and-storage-boundaries)
across Dispatcher, mailboxes, History, sampler and Runtime. Map writers,
readers, retention, migrations and recovery for commands and ingress separately.
Compare existing stores, moving selected Runtime state, shared database and
service consolidation for isolation, availability, scale, authorization,
native continuation and uncertain effects.

Coordinate deletion with `SESSION_AND_INBOX_LIFETIME`. Preserve authored data.
Keep Dispatcher PostgreSQL and separate History pending review. Scope follow-ups
without blocking independent native work.

### `KUBERNETES_UID_CHECK_AUDIT` — audit Kubernetes names and exact-object checks

**Unscheduled (operator, 2026-11-04).** For ServiceAccounts, policy and RBAC,
Sessions and History, delegation, Environment/Pod/VM and controller deletion,
trace which checks follow names and which pin UIDs. Compare intended principal,
actual enforcement and failure after replacement. Include RoleBinding recreation,
Pod creation, token issuance, revocation lag, stale work, ownership and attribution.

Recommend keeping or changing each check with source evidence, tradeoffs and
migration. Preserve existing checks until review. Session Identity work can proceed.

### `SESSION_IDENTITY_CONTRACT` — Session identity and shared-Environment admission

**Decision.** Apply [one Agentplane Identity per Session](../docs/adr_identities.md#isolation)
(operator, 2026-11-05 and 2026-11-10). Require the same verified Identity
across a shared Environment. Processes, files and ambient egress defeat
nominal per-Session isolation. Keep Kubernetes accounts separate.

- Who may create or recreate an Identity, [register credentials](../docs/workload_authentication.md#workload-registrations),
  launch, delegate, bind, grant and revoke? Distinguish intentional revocation
  from declarative recreation. Follow [UID references](#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup).
  A same-name successor inherits no credentials or accepted work. Fail
  closed after Identity loss, preserving privileged operator access.
- Which [rebindings](identity_ownership.md#changing-identity-together) should
  be allowed? Compare no swaps, splitting shared Sessions and moving a whole
  Environment with its Sessions. A [stopped Environment rebind](identity_ownership.md#hosted-sessions-today)
  leaves retained Sessions pinned. Fence mismatches, concurrent attachment,
  wake, accepted work and partial changes. Never switch a running Identity.
- Review [admission examples](session_environment_model.md#sessions-identities-and-environments)
  for an existing Identity without an Environment, two matching Sessions,
  a shared permission request and a denied foreign Session. Show preset
  scope, delegation and cleanup. Presets confer no authority. Never grant
  to or delete an existing Identity implicitly. Defer fresh provisioning.

### `ENVIRONMENT_IDENTITY_BINDING_DESIGN` — Environment Identity binding and Session creation order

**Decision for new native Environments.** [Bind before start](../controlplane/environments/SPEC.md#identity).
Provision Identity and grant first or reserve the Session before binding?
Name the binder and the owner of abandoned reservations. Require exact UIDs,
a fresh workload credential after rebinding and no start while `IdentityMissing`.

Review [creation order](session_environment_model.md#session-scoped-identities-and-native-creation-order)
for existing and Session-scoped Identities, retry, concurrent claims,
replacement, deletion and partial failure. Already-bound reuse and central
creation without an Environment can proceed independently.

### `SESSION_IDENTITY_PROVISIONING_DESIGN` — Session-scoped identities

**Deferred (operator, 2026-11-10).** For a fresh Identity per Session, choose
Dispatcher, app or a [combined launch path](identity_and_kubernetes_accounts.md#open-questions-and-tricky-bits).
Review cleanup at retirement or deletion, remaining Environment and Connection
references, leaked Identities, retained attribution, owned policy grants and
revocation across recreation. Default to no Kubernetes account. Decide if
one is needed for unattended work. Measure costs before relying on the
operator's estimate of fewer than 10,000 Sessions.

Show central and native [launch](../docs/adr_identities.md#launch-is-three-operations),
authorization, readiness, retry, uncertain outcomes and cleanup. Gate
`SESSION_MANAGED_IDENTITY` alone.

### `SESSION_MANAGED_IDENTITY` — provision Session-scoped identities

**Deferred until `SESSION_IDENTITY_CONTRACT` and `SESSION_IDENTITY_PROVISIONING_DESIGN`.**
Reconcile exact Identity, owned `PolicyBinding` and durable progress. Keep
editable web presets and the `APP_IDENTITIES_UI` origin marker. Never adopt
foreign objects or rely on a Kubernetes ownerReference to a PostgreSQL
Session. Fail closed on unsupported delegation and deletion.

Test generated create/retry/status, PolicySet edits, denial, partial creation,
UID replacement and cleanup. Preserve existing-Identity permissions.
Session separation and permission requests can proceed independently.

### `SESSION_NATIVE_IDENTITY_WORKFLOW` — create native Sessions in new Environments with an existing Identity

**Blocked on `SESSION_IDENTITY_CONTRACT`, `ENVIRONMENT_SHARED_IDENTITY` and
`SESSION_IDENTITY_ENFORCEMENT`.** Create a new Environment with an authorized
existing Identity through app, Dispatcher, Environments and Environment Controller.
Use `ENVIRONMENT_IDENTITY_BINDING_DESIGN` for unbound creation. Already-bound
reuse needs no new sharing support.

Test generated create/retry/status, exact placement, SVID mismatch, concurrent
binding and recovery. Preserve presets and show the scope of shared grants.

### `SESSION_ACCESS_GROUPING_DESIGN` — access groups across independent Sessions and Environments

**Direct target selected (operator, 2026-12-19).** Use recorded execution
Identity for [Session access](../policy/client/sessionaccess/README.md), mailbox sends included
(its `send_inbox_message` operation; inbox tags removed, operator 2026-12-29). Decide launcher lifetime
independently.

**Open: one grant for many Identities (operator, 2026-12-30).** Inbox tags let one grant reach every
Environment carrying a tag, so many Identities could share a `public-coder` tag and be messaged under
one permission. A `send_inbox_message` grant now pins one Identity UID, so staging launches each
preset group as one shared Identity. Consider a more generic grouping, such as Identity groups, that
one grant can target ("a bunch of sessions you can message concisely").

Choose what to group, who owns membership and grants, and whether to reshape
or retire `HISTORY_ENVIRONMENT_RECORD`. Review [independent permissions](session_environment_model.md#session-access-grouping-and-tags),
including listing, attach/detach and revocation after Identity loss or
replacement. Cover absent, shared, changed and deleted targets and retained
History. Preserve accepted mail and prevent grant expansion. Align cross-principal
policy with Identity, attachment and lifetime reviews. Keep History read policy
on operator hold. Same-principal work can proceed.

### `SAMPLER_MULTI_ENVIRONMENT_EXECUTION` — Sampler Sessions use any Environment of their Identity

**Held: the routing is merged, and no Session gets these per-call command tools.** [#30303](https://github.com/agentydragon/ducktape/pull/30303), [#30304](https://github.com/agentydragon/ducktape/pull/30304) and
[#30318](https://github.com/agentydragon/ducktape/pull/30318) route each call by Environment UID; the binding table landed in [#30290](https://github.com/agentydragon/ducktape/pull/30290). Sessions without an
Environment run commands through the process tools instead (`SAMPLER_PROCESS_RPC_TOOLS`; operator's card,
2027-01-02 09:24 UTC: "Process tools only"). Sessions with a fixed executor keep their fixed tools until
`CENTRAL_SESSION_ENVIRONMENT_CONTRACT`. The routing stays until `SAMPLER_PROCESS_RPC_TOOLS` reports: it serves an
`exec_command` that names `environment_uid` if the operator keeps one, and is deleted otherwise. Each command
names its Environment. Key the
Sampler's executor binding by Session and Environment: native execution session, incarnation fence and process
handles. Record each call's Environment UID in its executor intent, so History shows which Environments a Session
used. A failure on one Environment leaves the others usable.

- **Naming.** Every command tool takes a required `environment_uid`, and process handles keep theirs. Rai,
  2026-12-31 20:35 UTC: "Environment uid on each command: yes I believe so". There is no Session-level current
  Environment and no default, and a target is never picked by name.
- **Discovery.** `ListEnvironments` already returns the caller's own Environments and those it may read. Agents
  call it directly; the tool description says so.
- **Working directory.** The Sampler manages none: a command starts in the Environment's workspace root unless it
  passes `workdir`. The tool description says that other Sessions may share the Environment and asks the agent to
  work under a directory named by its Session ID, which every command's environment already carries. Rai,
  2027-01-02 07:15 UTC: "My lean would be towards not managing it and just telling the session something to the
  effect of "hey you might have other sessions in the same sandbox so prefer to put your stuff into some place
  under workspace under your session ID"". Code Mode JavaScript gets the
  Session ID too; today it has no global for it. Rai, 07:17 UTC: "And we can also give agents the session ID in code
  mode JS somewhere".
- **Resume notice.** The [incarnation-change notice](../sampler/SPEC.md#harnesshost) names the Environment, with
  one fence per Session and Environment. Coordinate the wording with `AGENT_RESUME_NOTICE`.
- **Wake.** A call to a suspended Environment returns `STATE_SUSPENDED` and never wakes it.
  `CENTRAL_EXECUTOR_LIFECYCLE_DESIGN` decides whether a call wakes its target; agents can call
  `ResumeEnvironment` meanwhile.

Test two Environments of one Identity, a suspended one beside a live one, denial for another Identity's
Environment, an incarnation change on one, and recovery of handles in both after a Sampler restart.

**Exit:** the operator keeps the per-call tools and a Sampler Session runs them in two Environments on staging,
or the routing is deleted.

### `SAMPLER_PROCESS_RPC_TOOLS` — use process RPCs as the Sampler's command tools

**In flight: Sessions without an Environment get only the process tools (operator's card, 2027-01-02 09:24 UTC:
"Process tools only"); the rerun waits for a fresh worker in the new worker Environment (08:58 UTC card: "Fresh
Environment").** The first run reached every `processes__*` tool from Code Mode, but the old worker Environment's
Runtime served no ProcessBackendService. Friction read from the code so far: 8 KiB output pages with a
caller-carried offset, different wait defaults, write then read as two calls, and no PTY. Operator, 08:35 UTC: "I'm thinking that the
execution tools that sampler sessions could use could end up mostly being just the executor rpcs. Maybe,
depends on how easy/annoying it would be for agents using that". Sampler Sessions already get the
`processes__*` direct tools, the same peers as the MCP Edge
([`test_actions.py`](../../cluster/cdk8s/agentplane/test_actions.py)), and each
[ProcessService](../controlplane/environments/api/process_service.proto) call names its `environment_uid`.
The Sampler reader in `CENTRAL_SESSION_WITHOUT_ENVIRONMENT` declares no command tools for a Session without an
Environment, so trial Sessions use these alone. Compare one real task in a Sampler Session
using only process tools with the same task using `exec_command`: failed or repeated calls, output handling,
long-running commands and Code Mode use.

**Exit:** the operator keeps the process tools alone, adds a thin wrapper over ProcessService, or keeps the
per-call tools of `SAMPLER_MULTI_ENVIRONMENT_EXECUTION`.

### `SESSION_ENVIRONMENT_SETUP_DESIGN` — choose where setup belongs

**Decision, partly made.** A Sampler Session with no Environment can't run a [setup script](../sampler/SPEC.md#harnesshost)
before its first model request. Rai, 2026-12-31 11:06 UTC: "we would also need to get rid of session setup
scripts"; 11:18 UTC, as an option: "move session init scripts to be an option only for sessions attached to an
environment-ran harness". Both drop setup for Sampler Sessions. They differ for hosted harness Sessions, which
stays the operator's call and blocks nothing in the Sampler chain. Dropping it also ends the case where a Sampler Session
opened before its Environment is Ready fails setup and stays blocked (11:06 UTC: "Tbd").

The ducktape presets' setup script ([`ducktape_session_setup.sh`](../../cluster/cdk8s/agentplane/ducktape_session_setup.sh))
clones the repository and sets the fork remote. **Decided:** a short instruction replaces it, with no clone helper
in the image. Rai, 2026-12-31 20:36 UTC: "I would not even have a clone helper in the image I would just give a
short instruction to agents on where they should work / possibly by default", "Like how public coder by default
assumes ducktape".

Keep the stored and pending scripts of existing Sessions, and never repeat an uncertain setup. If setup scripts go,
the App's `SessionOverrides.setup_script_override` goes with them.

**Exit:** Rai picks the rule for hosted harness Sessions.

### `SESSION_IDENTITY_ENFORCEMENT` — enforce one identity per shared Environment

**Blocked on `SESSION_IDENTITY_CONTRACT`.** Apply the reviewed gate to
[native admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
and every Environment use path. Verify the SVID-backed Identity and exact
Environment incarnation atomically with admission or fence changes.

Test shared access, mismatches, concurrent rebind and wake, replacement,
revocation and accepted work for direct, delegated and privileged callers.
Sampler calls get this check from the Environments Identity route.

<a id="central-session-environment-independence"></a>

### `CENTRAL_SESSION_WITHOUT_ENVIRONMENT` — central Session without an Environment

**In flight. The Dispatcher ([#30325](https://github.com/agentydragon/ducktape/pull/30325), [#30353](https://github.com/agentydragon/ducktape/pull/30353)), History ([#30316](https://github.com/agentydragon/ducktape/pull/30316), [#30350](https://github.com/agentydragon/ducktape/pull/30350)) and card ([#30324](https://github.com/agentydragon/ducktape/pull/30324)) readers
merged, on the optional field from [#30309](https://github.com/agentydragon/ducktape/pull/30309). The Sampler reader waits for a fresh worker in the new worker
Environment (dispatcher thread, 2027-01-02 09:25 UTC).** Operator, 08:08 UTC, for this chain: "1234 can proceed via worker orchestration". The
readers outside the Sampler run beside the routing work, because no writer omits the field before
`CENTRAL_SESSION_ENVIRONMENT_WRITERS`. Opening a Sampler
Session names its Identity, route and
instructions, and no Environment, setup script or `cwd`. `CentralSamplerV1Placement.executor_environment_uid`
becomes optional (operator's card pick, 2027-01-02 07:15 UTC): readers accept it missing, writers then stop
sending it, and `CENTRAL_SESSION_ENVIRONMENT_CONTRACT` reserves it. No new placement kind and no row migration.
Readers first: every service accepts a Sampler Session with no `executor_environment_uid` while writers still
send it.

- **Dispatcher:** admission, placement, delivery and claims stop joining a Sampler Session to an Environment
  ([`sessionplacement.TargetUID`](../proto/sessionplacement/target.go) callers).
- **Sampler:** opening needs no Environment, builds no executor and declares no command tools; the
  `processes__*` tools run commands (operator's card, 09:24 UTC: "Process tools only"). A Session with no
  Environment that asks for a setup script or `cwd` is refused at creation.
- **History:** ingress and summaries take a Session's Environments from its executor intents and, for the
  process tools, from the `environment_uid` of its `processes__*` calls.
- **CLI and Action cards:** read the field as optional. App views are `SESSION_HISTORY_PRESENTATION`.

Hosted harness Sessions keep their Environment and native placement. Keep logical commit distinct from owner
materialization and effects. Preserve stable IDs, frozen prompts, attribution, History order and uncertain
outcomes. Report a missing target explicitly; never pick a replacement or replay an effect.

**Exit:** on staging, a Sampler Session opened with no Environment chats, runs commands in an Environment it
names and reads back in History, across a Sampler restart.

### `CENTRAL_SESSION_ENVIRONMENT_WRITERS` — stop sending a Sampler Session's Environment

**Blocked on `CENTRAL_SESSION_WITHOUT_ENVIRONMENT` and `SESSION_HISTORY_PRESENTATION` running on staging;
build go given.** The App launch form, CLI, presets, MCP Edge and Action callers of `CreateSession`, and gaffer-private
stop setting `executor_environment_uid`. Check each caller's pinned image first. Sampler presets drop their setup
script for a short instruction on where to work (`SESSION_ENVIRONMENT_SETUP_DESIGN`).

**Exit:** no new Sampler Session row names an Environment.

### `CENTRAL_SESSION_ENVIRONMENT_CONTRACT` — retire the fixed executor

**Blocked on `CENTRAL_SESSION_ENVIRONMENT_WRITERS` running on staging; build go given.** Reserve
`executor_environment_uid`, drop the Dispatcher's Environment column for Sampler rows in its own data PR, and
remove the Gateway's Executor path for the Central Sampler. In the Sampler, drop
`sampler_conversation.executor_session` and `executor_shell` in a data PR of its own, with the fixed transport
and the path for processes with no Environment.

**Hard cutover** (operator's card, 2027-01-02 08:58 UTC: "Hard cutover"). Sessions opened with a fixed executor
keep their fixed command tools until this step and lose them here. No per-Session tool contract: the
`per_command_environment` bit goes and its field is reserved. No backfill into `sampler_executor_binding`.
Post a card before the PR that breaks open Sessions.

**Exit:** nothing reads `executor_environment_uid`, and the Gateway serves only HarnessHost.

### `SESSION_LIFETIME_IMPLEMENTATION` — implement reviewed Session and inbox lifetimes

**Blocked on `SESSION_AND_INBOX_LIFETIME`.** Independent principals also need
`SESSION_IDENTITY_CONTRACT`, central changes `CENTRAL_SESSION_WITHOUT_ENVIRONMENT`.
Implement operator access after Identity loss and coordinated mailbox, History
and receipt retention at their owners. Bound reconnects before expiring receipts.
Preserve authored and unread data. Archive cannot delete a Session. Never
reattach automatically. Test lost replies, deletion races, inaccessible
principals and replacements. Native work can ship separately.

### `CENTRAL_SESSION_NOTIFICATIONS` — inboxes for Sessions without Environments

**In flight; the LiteLLM worker, reported by the dispatcher thread 2027-01-02 08:13 UTC.** It audits now; the
live proof waits on `CENTRAL_SESSION_WITHOUT_ENVIRONMENT`. Operator, 08:10 UTC: "I don't see why those should be
environment dependent", "It would just mean calling rpcs instead of agentplane cli". A Sampler Session creates,
renews and cancels subscriptions and reads and acknowledges its mailbox through the Dispatcher RPCs, which the
Sampler exposes as direct tools under the Session's own Identity. A Session with no Environment can't lose one,
so `SESSION_AND_INBOX_LIFETIME` and `SESSION_IDENTITY_CONTRACT` don't gate it; they still govern hosted
Sessions and shared Environments. Cross-principal grouping additionally needs `SESSION_ACCESS_GROUPING_DESIGN`.
Keep `CENTRAL_SESSION_INPUT_METADATA` independent.

**Operator, 2026-11-15.** Prove a provider-only Session can subscribe,
collect, read, acknowledge and receive notices across restart with no
Environment. Update backend and app together. Preserve pending messages,
idempotency, source authorization and wrong/stale Identity denial. Require
Environment fencing and unattended wake authority only for operations on
actual targets. Never fabricate or pick a target.

### `DELIVERY_DESTINATION_AUTHORITY_DESIGN` — assign Session send authority and internal fences

**Decision.** For extensions to [Session-ID delivery](session_send_authority.md),
compare [source checks, centralized admission and layered checks](../docs/runner_delivery_and_harness_design.md#destination-checks-and-authority).
Separate read, send, attach/detach and wake. Preserve actor and effective
caller. Prove admission authority, persist placement before acceptance or
wake, and fence delayed commands at the receiver. Source access grants no send.

Review [denial and race cases](session_send_authority.md#acceptance-for-extensions)
including unavailable placement, replacement, revocation, deletion, conflicting
retry and unknown outcomes. Scope implementation separately. Service grants and
queued revocation belong to `DISPATCHER_SEND_AUTHORIZATION_GENERALIZE`.
Decide central authority independently.

### `COMMAND_ADMISSION_REFUSAL_DESIGN` — distinguish refusal from unknown admission

**Unscheduled decision.** A [first-attempt HarnessHost refusal](../controlplane/session_dispatcher/dispatcher/SPEC.md#possible-command-forwarding-and-deletion-outcomes)
can prove failure. A later one leaves earlier delivery uncertain. November's
ten staging model-switch receipts needed sampler journals and traces to
establish rejection.

Adopt durable receiver decisions with typed non-OK details, or another
mechanism that also excludes late admission? Start with selected sampler
validation errors. Review native Runtime authority separately.

- Under the admission lock, return the recorded decision for the same
  Session, ID and payload before reevaluating policy. Reject conflicting
  reuse. Commit refusal before replying. Retry after repair with a new ID.
- Test both race winners, lost replies, ambiguous commits, mixed writers,
  rollback, decision expiry and ledger continuity after restore or handoff.
  Preserve existing admissions separately from effects.
- For historical `UNKNOWN`, require positive evidence or reviewed atomic
  closure against late arrivals. Missing records and bare errors cannot
  prove refusal. Preserve reasons, condition changes on receipt revision
  and keep old clients conservative. Review rollout before implementation.

### `SAMPLER_BLOCK_CAUSE_DESIGN` — represent blocked Session causes

**Unscheduled decision.** Which [block causes](../sampler/TODO.md#decide-how-to-represent-blocked-session-causes)
should the sampler persist versus derive from journal evidence? Compare
[HarnessHost status](../sampler/SPEC.md#harnesshost) with the original failure.
Never select recovery by `blocked_reason` text. Decide authority, API,
storage, legacy/mixed writers and automatic recovery tests. A different
replica ID cannot prove host termination. Hold manual staging recovery
until the shutdown fault is fixed and the operator requests it.

### `SAMPLER_ADMIN_API_DESIGN` — decide sampler administration and recovery authority

**Unscheduled decision.** After [automatic recovery](../sampler/SPEC.md#automatic-recovery-after-execution-failure-or-incomplete-interrupt-cleanup),
keep [`RecoverSession`](../sampler/api/sampler_admin.proto) for residual
blocks or executor rebinding? Decide manual `Compact` separately. Retain
caller and Session-owner checks. App allowlisting alone cannot confer
cross-owner authority.

If needed, compare app delegation, a Sessions proxy and a narrow operator
service. Review authenticated operator attribution, audit retention, denial,
revocation, isolation, concurrent recovery, cursor and lease fences,
failure and rollout. No grant or implementation authorized.

### `SESSION_AND_INBOX_LIFETIME` — decide Session and inbox lifetimes

**Decision before implementation.** Refresh the [original contract](https://github.com/agentydragon/ducktape/blob/448cd6eafce4427af1eb3baa801bc318578d4daa/agentplane/plans/central_session_contract.md#3-session_and_inbox_lifetime-what-outlives-an-environment-and-explicit-deletion)
and [#15436](https://github.com/agentydragon/ducktape/pull/15436) against
[Dispatcher states](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states).
Review native, central and [managed agents](persistent_agents.md#authority-wake-and-lifetime).

- **Environment loss.** Retain Session, inbox, subscriptions, receipts and
  History. Reconcile stranded notices and provider subscriptions (operator,
  2026-11-21). Preserve authorized collection, unattended wake and central
  notifications without attachments.
- **Missing Identity.** Keep [privileged inspection and administration](session_environment_model.md#decision-session-and-inbox-lifetimes-after-environment-deletion)
  distinct from reconciliation. Preserve UID pins across name reuse.
- **[Stop and archive](session_lifecycle.md#what-must-stop-settle).** Preserve
  web Stop and Restart (operator, 2026-12-05) and cancellation with a summary
  on reopen (2026-12-12). Decide which retained Sessions block cleanup or
  rebinding (#15444, #15445). Archive cannot prove settlement.
- **[Explicit deletion](session_environment_model.md#environment-deletion-and-explicit-session-deletion).**
  With `SESSION_DATA_OWNERSHIP_DESIGN` assign retention, failure and retry
  responsibilities for mailboxes, notices, subscriptions, GitHub source
  progress, History handoff and bounded reconnect. Preserve unread data
  and fence races with reattachment, UID replacement and uncertain commands.

Agree on owners and failure behavior before `SESSION_LIFETIME_IMPLEMENTATION`.
Independent native addressing and Sampler Sessions without an Environment can proceed.

### `MAILBOX_NOTICE_DELETED_ENVIRONMENT` — resolve notices without a live placement

**Blocked on `SESSION_AND_INBOX_LIFETIME`.** Decide notice status and delivery
while detached, after handoff or after permanent loss. Preserve authorized
collection, ordered reads and recoverable input. Keep the [scan exclusion](../controlplane/session_dispatcher/internal/sqlcdb/mailbox_notice.sql)
from [#22195](https://github.com/agentydragon/ducktape/pull/22195) until another
rule prevents repeated enqueue against a dead UID across restart. Regression
case from staging, 2026-12-05 — both replicas retried every five seconds.

### `ENVIRONMENT_DELETE_OPEN_SESSIONS` — what deleting an Environment does to its open Sessions

**Operator, 2026-12-05. Hold for later, including asking for a decision.**
The [app check](session_lifecycle.md#deleting-an-environment-with-open-sessions)
leaves backend policy open. Compare with `RECORD_COLOCATION_DESIGN` and
the live-use rule in `LINKED_DELETE_RULES`.

- Block deletion. EnvironmentService returns `FAILED_PRECONDITION` naming
  open Sessions. Serialize the check with creation, reopen and handoff.
- Require an explicit cascade request to stop them. Frontend confirmation
  alone conveys no instruction to the service.
- Stop them by default. Assess loss of recovery, queued input and collection
  under both cascades against `SESSION_AND_INBOX_LIFETIME`.

### `SESSION_HISTORY_PRESENTATION` — represent Sessions without a required Environment

**In flight: [#30314](https://github.com/agentydragon/ducktape/pull/30314), [#30328](https://github.com/agentydragon/ducktape/pull/30328) and [#30331](https://github.com/agentydragon/ducktape/pull/30331) merged. Lands before `CENTRAL_SESSION_ENVIRONMENT_WRITERS`.** Operator, 08:09 UTC: "App views should also happen so that those
sessions are visible". A Sampler Session with no Environment appears in the Sessions list, its page sends, and
it shows the Environments it used, each with its status. Adapt History summaries, Session views, grouping,
readiness and [filtered listings](../app/TODO.md#session-and-environment-listings).
Left: History `FindSessions` matches only the announced Environment, so an Environment's Sessions tab misses
Sessions without an Environment that ran commands there. Make it also match the executor Environments of
[#30329](https://github.com/agentydragon/ducktape/pull/30329) and, once History projects them, those of
`processes__*` calls.
Test visibility and historical reads without a live directory. Retain exact UID
provenance and access evidence.

### Service API transport tracks

Use [browser facades](../docs/grpc_services.md#browser-facades).
Review callers, authorization, behavior, tests, rollout and rollback
per service. [Open migrations](grpc_http_facade.md) follow their Go ports.

```mermaid
flowchart LR
    WEB_PUSH_SERVICE[Decision, unscheduled: Web Push as its own sender]
    SESSION_OPTIONS[In flight: typed Session options, viewable and settable in the App]
    SESSION_OPTIONS -. a later field: reviewer opt-in .-> AUTO_APPROVAL_DESIGN
```

### `SESSION_OPTIONS` — typed Session options, viewable and settable in the App

**In flight; the Identity worker, reported by the dispatcher thread 2027-01-02 01:41 UTC.** Operator, 00:29 UTC:
"Btw I guess this "per session setting" mechanism would be useful to build in a way that's good enough to keep it
around indefinitely, it's generally useful for guarding testing of features and stuff". Build go, 00:38 UTC: "have a
worker build the feature and UI for it, ie make the options viewable in the UI and settable. I'd be fine with this
needing something like manual json or text proto input." 01:16 UTC: "We can just start it with an empty proto".
`SessionOptions` starts empty ([#30126](https://github.com/agentydragon/ducktape/pull/30126)); each feature adds its
own typed field, such as the reviewer opt-in in the [auto-approval plan](auto_approval_judge.md). The Dispatcher
stores it on the Session ([#30137](https://github.com/agentydragon/ducktape/pull/30137)) and the App shows and edits
it ([#30140](https://github.com/agentydragon/ducktape/pull/30140)).

**Exit.** The Dispatcher and the App editor are live on staging, and this node is deleted.

### `WEB_PUSH_SERVICE` — Web Push as its own sender

**Unscheduled decision (operator, 2026-10-20 07:41 UTC).** Keep [Web Push](../action_service/README.md#action-live-updates-and-approval-web-push)
in Actions through MCP extraction. When another producer needs browser
notifications, consider a separate sender owning subscriptions and VAPID
settings. Keep agent Session inbox delivery independent.

### `HARNESS_IDENTITY_DESIGN` — decide private Session-to-store and native mapping

**Decision.** Keep public Session UUIDs and private process routing
(operator, 2026-11-02 and 2026-11-03). Preserve [authorized native handoff](../controlplane/session_dispatcher/README.md#reattaching-a-native-session).
Does the HarnessStore UID suffice for [private mapping](../docs/runner_delivery_and_harness_design.md#coherent-harness-ownership-alternatives)?
Review allocation, settings scope, durable reservation, native creation
proof, lost IDs, write fencing, retirement and authorized deletion.
Keep [child projection](task_freezer.md#native_subagent_threads--as-linked-agentplane-threads)
deferred. Feed diagnostics into [`RUNNER_HARNESS_OBJECTS_DESIGN`](#runner_harness_objects_design--decide-process-diagnostics-and-placement-policy).

### `RUNNER_STORE_SESSION_IDENTITY` — implement durable store and public Session mapping

**Blocked on `HARNESS_IDENTITY_DESIGN`.** Implement the reviewed private
binding, process selection, resume and store write fences. Migrate retained
state additively. Keep process incarnations out of durable addresses.
Coordinate callers, protobufs and pinned Runner and VM images before
changing live addresses.

Test [both adapters](../docs/runner_delivery_and_harness_design.md#harness-capability-boundary)
for exact and conflicting retries and crashes before native creation,
before mapping commit and before reply. Preserve orphaned data and expose
unresolved creation without duplicating conversations.

### `RUNNER_IDENTITY_LEGACY_CLEANUP` — retire only obsolete identity assumptions

**Blocked on `RUNNER_STORE_SESSION_IDENTITY` rollout.** Audit running Environments, saved presets, pinned runner
wheels and every caller before removing old per-Session-process assumptions and stale docs/protos.
Do not delete retained runner stores, native conversations or History. Confirm exact UID/Session
routing to the private store, suspended-queue retry and restart on the deployed images before retiring
old paths.

### `PROCESS_OWNERSHIP_DESIGN` — who owns a ProcessService process

**Decision, deferred by the operator.** A [ProcessService](../controlplane/environments/api/process_service.proto)
tool carries only the Environment UID and a process ID; no execution session holds the process. 2026-12-31 23:19
UTC: "About process calls, I am not sure, I'd like to delay the decision. I think it might be easiest if we just
said that processes belong to the environment and we don't try to even separate anything like different sessions
running on the same executor." The drawback the operator names: "higher risk of different sessions interfering with each
other when in the same sandbox and that would be to be either thought about or prompted against and tested". The
alternative is ownership by the Session or Identity that started the process. Handlers keep ownership behind one
seam so either rule is a small change.

**Exit:** an ownership rule; if processes belong to the Environment, a plan for keeping Sessions in one
Environment from interfering, by prompting or tests.

### `EXECUTOR_SESSION_RETIREMENT` — move the Sampler to ProcessService and retire `OpenSession`

**Blocked on `PROCESS_OWNERSHIP_DESIGN`.** Decision card, 2026-12-31 20:50 UTC: "Caller-owned processes":
`GetExecutor`, `ListProcesses` and `ReleaseProcess` replace `OpenSession`, `OpenFile` and `CloseFile`. ProcessService
serves the new forms; the Sampler still opens an execution session per Environment. Move it to ProcessService under
the chosen ownership rule, then remove the session-bound Executor RPCs once no caller's image uses them.

**Exit:** the Executor service has no `OpenSession`, `OpenFile` or `CloseFile`.

### `RUNTIME_SERVICE_ADDRESSES_DESIGN` — address HarnessHost and Executor apart from their Environment

**Decision, unscheduled; operator, 2026-12-31 UTC.** The operator asked to think later "about
whether we should maybe have separate harness host / executor addresses separate from environment to
demonolithize, if that would make sense". Today one Runtime per Environment serves HarnessHost,
Executor and EnvironmentRuntime, and every route names the Environment. The Central Sampler already
serves HarnessHost without one.

- **Could gain:** an execution-only Environment that serves Executor and no harness
  ([unified Environment API](unified_environment_api.md#decisions-still-needed)), a harness hosted
  apart from where its commands run, and replacing one service's server without the others.
- **Would change:** what each routing field holds, the proxies' table from address to Runtime
  connection, the Identity check against the Environment's binding
  ([Runtime proxy authorization](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization)),
  incarnation fences and autosuspend accounting.
- Separate addresses would add a route kind or option, but proxies would still read the address
  from the request.

Related: [`SESSION_RUNTIME_MODEL_DESIGN`](#session_runtime_model_design--sessions-harness-placement-and-execution-attachments).

**Exit:** a decision to keep Environment-addressed routing, or an address model with examples for
a native Session, the Central Sampler and an execution-only Environment.

### `RUNTIME_INCARNATION_FENCE_DESIGN` — keep the Runtime incarnation fence at all

**Decision, unscheduled; operator, 2026-12-31 08:12 UTC:** "let's do the field for now, and leave a
todo to consider whether that fencing is even useful". The fence is the `expected_incarnation_uid`
field on `ListSessionsRequest` and `GetStatusRequest`, named by the `environment_route` option's
`expected_incarnation_field`. The proxies answer `ABORTED` when the Environment runs another
incarnation.

- Only Python tests set it: the Gateway continuity test, `x/native_contracts/test_quiesce_cutoff.py`
  and the `suspend_resume`, `vm_environment_oom` and `central_sampler` system-test drivers. They wait
  until the proxy serves a new incarnation, then read from it. The proxy check exists for them alone.
- Production fences elsewhere: Executor calls carry `ExecutionScope.expected_incarnation_uid`, and
  HarnessHost writes carry a delivery guard with the Environment and placement generation.
- **Alternative:** tests check which instance answered from the response and retry. `GetStatus`
  already returns `environment_runtime_boot_id`; `ListSessions` returns no instance today.

**Exit:** keep the field, or drop it and `expected_incarnation_field` once the tests check the
response instead.

## 14. Identity and Kubernetes accounts cutover

This section tracks the remaining Identity-related design, implementation and deployment evidence;
actor provenance and Kubernetes account grants remain separate from service authentication. The
[Identities ADR](../docs/adr_identities.md) owns the decided model.

The target is one identity source with three credential forms (operator decision, 2026-11-10;
[ADR](../docs/adr_identities.md#one-identity-three-credential-forms)):
SVIDs over mTLS, the MCP edge's OAuth tokens, and Kubernetes' own authentication toward the Kubernetes
API alone. Agentplane receivers reject Kubernetes bearers; components authenticate with service SVIDs
([authentication contract](../docs/workload_authentication.md#service-authorization-and-attribution)).

**Remaining work.** Decide cross-Identity inbox targeting and parent-specific Session
authority. [Dispatcher admission](../controlplane/session_dispatcher/dispatcher/SPEC.md#placement-and-creation)
already checks both grants for native and central placement by Identity callers.
[Other Environment operations](environment_rules.md).

```mermaid
flowchart LR
    ADMIN_GRANT_NARROWING[Unscheduled: consider admin grants per operation or object]
    IDENTITY_GRANT_VISIBILITY[Unscheduled: reconsider who may read an Identity's grants]
    UNIFY_ADMIN_AND_AGENT_IDENTITIES[Unscheduled design: separate authentication from admin privileges]
    POLICY_WATCH_FRESHNESS[Decide how long services may use policy after losing their watch]
    APP_IDENTITIES_UI[Paused: remaining identity slices in the app]
    IDENTITY_OWNERSHIP_DESIGN[Decision: Identity binding and agent teardown]
    RECORD_COLOCATION_DESIGN[Unscheduled: which records share a database or service]
    IDENTITY_SUBJECT_AUDIT[Decision: who may send mail without an Environment]
    IDENTITY_OWNERSHIP_DESIGN -. cross-store invariants .-> RECORD_COLOCATION_DESIGN
    IDENTITY_CLAIMS_RETIRE[Unscheduled: retire the Identity claims mechanism]
    ENVIRONMENT_DECLARATIONS[Unscheduled: declare Environments through Crossplane]
    ENVIRONMENT_RECORD_GRANULARITY[Unscheduled: reconsider the Environment record's granularity]
    ENVIRONMENT_ATTACHMENT_AUTH[Authenticate the Environment attachment, not a Kubernetes owner]
    WORKLOAD_CREDENTIAL_VERIFICATION_DESIGN[Decision: certificates and revocation instead of a per-request lookup?]
    WORKLOAD_LAUNCH_LIFECYCLE[Open: credential issuance and failed launches] -. launch behavior .-> ENVIRONMENT_ATTACHMENT_AUTH
    POLICY_WATCH_FRESHNESS -. partition behavior .-> WORKLOAD_CREDENTIAL_VERIFICATION_DESIGN
    ENVIRONMENT_RECORD_GRANULARITY -. record shape to declare .-> ENVIRONMENT_DECLARATIONS
    RECORD_COLOCATION_DESIGN -. owners' records in one database .-> IDENTITY_CLAIMS_RETIRE
    UID_CANONICAL_REFERENCES[In flight: UIDs as canonical references, names for lookup]
    POLICY_DELETE_REFERENCED[Unscheduled: deleting an egress credential that others name]
    RECORD_COLOCATION_DESIGN -. same block or cascade question .-> POLICY_DELETE_REFERENCED
    LINKED_DELETE_RULES[Decision: one deletion rule per kind of link]
    LINKED_DELETE_RULES -. rule for configuration references .-> POLICY_DELETE_REFERENCED
    LINKED_DELETE_RULES -. rule for live use, Identity included .-> RECORD_COLOCATION_DESIGN
    SESSION_SUBAGENT_DELEGATION[Design: a Session creates and messages a sub-Session]
    SESSION_ACCESS_GROUPING_DESIGN[Decision: Session access grouping]

    CROSS_IDENTITY_SESSION_BINDING[Deferred: binding a Session to another Identity's environment]
    WAKE_ON_DELIVERY_DESIGN[Deferred decision: send to a suspended Session, Session and Environment states, wakeOnSend]
```

### `ADMIN_GRANT_NARROWING` — narrow admin grants

**Unscheduled.** Consider grants per operation or per object instead of grants for whole services.
Rai, 2026-12-31 08:53 UTC:

> yeah we do it first with those broad kinds, and leave a todo for later to consider making it narrower

### `IDENTITY_GRANT_VISIBILITY` — reconsider who may read an Identity's grants

**Unscheduled.** `ListPolicyBindings` uses the same read admission as `GetIdentity`.
Reconsider whether callers should be able to list any Identity's grants if RBAC becomes private.
Rai, 2026-12-31 12:48 UTC:

> Matching get identity sg, leave to-do to maybe reconsider later if I wanted to hide rbacs

### `UNIFY_ADMIN_AND_AGENT_IDENTITIES` — separate authentication from admin privileges

**Unscheduled design.** Decide when to remove the temporary link between OIDC logins and admin grant
eligibility, and when an Identity with a login can also back workloads. Rai, 2026-12-31 08:56 UTC:

> we can start with operator identities only, with a todo to consider widening at some point later

Rai, 2026-12-31 09:34–09:35 UTC:

> To be clear I think whether you auth by oidc or whether you auth by SPIFFE or whatever is orthogonal to whether you are admin or agent
>
> Or at least should be eventually
>
> I think something like "we only allow admin level bindings if you have Authentik login" would be okay to adopt as a shortcut if it makes things easier
>
> But probably the "Correct Thing" to do eventually would be to actually unify modeling of admins and agents

### `POLICY_WATCH_FRESHNESS` — decide how long services may use policy after losing their watch

Choose how long egress, Actions and controller operations may rely on their last policy snapshot
when they cannot reach PolicyService. Define what confirms freshness, what happens to new and
ongoing operations after the bound, and where the operator configures it. Egress already enforces
observed revocations and known expiries on open traffic.
[Review question](service_and_storage_boundaries.md#proxy-revocation-requirement) · [Egress behavior](../egress/SPEC.md#live-revocation)

### `IDENTITY_OWNERSHIP_DESIGN` — who owns an Identity and what binds to it

The [ownership plan](identity_ownership.md) records the current binding model and deletion rules.
Decide who finishes agent teardown after a partial failure and how a Session changes its own Identity.
Session release also depends on the [archive contract](#session_archive_contract--what-archiving-a-session-means).
The [record colocation decision](#record_colocation_design--which-records-share-a-database-or-service)
covers which live references should block deletion.

### `IDENTITY_CLAIMS_RETIRE` — retire the Identity claims mechanism

The Environment Controller, Dispatcher and MCP edge register claims because their bindings live outside
the Identity database. `RECORD_COLOCATION_DESIGN` decides which references should block deletion and
which owner can enforce that rule. Retire each owner's claim and repair loop once its chosen rule
works under concurrent binding and deletion. After the last owner moves, remove the claims table,
RPCs, clients, settings and fixtures.

### `UID_CANONICAL_REFERENCES` — use UIDs as canonical references and names for lookup

**In flight; the Observer worker, reported by the dispatcher thread 2027-01-01 10:55 UTC.** Operator direction, December 5 and 11, 2026.
Migrate [one reference per PR](service_and_storage_boundaries.md#where-a-name-is-the-durable-reference).
Use UIDs for stored references and service requests. Keep unique live names for lookup,
display and Git. Choose pinning or following replacement per declaration.

- Review [typed Environment selectors](permissions.md#environment-permissions) against
  today's implicit conjunction. Prefer explicit combined variants. Test grants and denials
  after rebind and same-name replacement.
- Keep [mail sender admission](service_and_storage_boundaries.md#which-operations-assume-the-caller-runs-in-an-environment)
  narrow pending the privilege decision. Resolve names at API and CLI edges, display UIDs
  and remove namespace dependencies from service targets.
- Remove the name fields still carried beside UIDs: `IdentityRef`, `EnvironmentTarget`,
  `BoundIdentitySelector`, `SessionIdentity` and `SetReference` in the
  [policy records](../../cluster/providers/agentplane/apis/v1alpha1/policy_rule_types.go) and their protos.
  `CredentialRef` still [looks up by name](../policy/SPEC.md#where-names-still-matter).
- Decide what replaces History's [name-only Session search](../history_service/api/history_service.proto)
  and how to treat rows that carry only a name.
- Decide how missing UIDs affect [cleanup previews](identity_ownership.md#follow-ups).
  Require the PolicyService dry run before optional Identity deletion in the Environment dialog.

**Per-reference removal gate.** Ship compatible readers before writers. Backfill only with
reliable evidence. Verify clients and supported rollback images before direct-only writes
or wire removal. Reserve retired protobuf numbers and names. Drop stored projections only
after the last supported writer stops producing them. Test fresh install and upgrade with
a same-name replacement. Track each cleanup until no service treats the name as the key.

### `POLICY_DELETE_REFERENCED` — what deleting an egress credential that others name does

**Decision requested 2026-12-05.** No recommendation yet. PolicySets already refuse
([spec](../policy/SPEC.md#grants)). For referenced
[egress credentials](../policy/internal/rpc/egress_credentials.go), choose a rule under
`LINKED_DELETE_RULES` alongside `RECORD_COLOCATION_DESIGN` and `ENVIRONMENT_DELETE_OPEN_SESSIONS`.
Deletion of managed credentials already fails.

- **Refuse.** Check referrers in the same transaction. Return `FAILED_PRECONDITION` naming them.
  Crossplane retries once the binding is gone. A referenced name stays occupied.
- **Cascade.** Edit or delete referrers. Account for Crossplane restoring Git declarations.
- **Allow.** Leave [UID references](../policy/SPEC.md#where-names-still-matter) dangling.
  A same-name replacement requires each referrer to adopt its new UID explicitly.

Implement and test the reviewed choice. [Name resolution review](service_and_storage_boundaries.md#where-a-name-is-the-durable-reference)

### `LINKED_DELETE_RULES` — one deletion rule per kind of link

**Operator decision requested 2026-12-05.** Choose [one rule per link](service_and_storage_boundaries.md#candidate-rules)
for ownership, live use, configuration and attribution. Decide when to refuse, revoke
or cascade, how multi-owner grants end and what `validate_only` shows. Separate stopping
work and withdrawing access from erasing data.

- Review an unchecked [Also delete Volumes](service_and_storage_boundaries.md#what-is-an-environment-across-backends)
  option. Keep independent Volumes by default.
- Prioritize [purging bulky History and sampler data](service_and_storage_boundaries.md#which-records-can-stay-as-stubs-and-which-data-needs-a-real-delete)
  (operator, December 13). Choose Session removal or a stub. Coordinate mailbox retention
  with `SESSION_AND_INBOX_LIFETIME`.

**Exit.** Record the rules and [ownership migration](service_and_storage_boundaries.md#existing-ownership-mechanism-to-review)
in one ADR for `ENVIRONMENT_DELETE_OPEN_SESSIONS`, `POLICY_DELETE_REFERENCED` and
`RECORD_COLOCATION_DESIGN`. Identify divergent paths to retire.

### `ENVIRONMENT_DECLARATIONS` — declare Environments through Crossplane

**Unscheduled.** Git declares no [Environments](../controlplane/environments/README.md)
today. The operator, 2026-12-05: "The move of those templates - and probably environments too - should come with xplane
CRs that configure them in DB, that's how the current ones should be managed". Templates are gone. Add an Environment kind to `crossplane-provider-agentplane` that writes through the
EnvironmentService API, beside API-created Environments. Preserve existing Environment UIDs:
Dispatcher placement, queued work and History use them. Whether the declaration carries run state is
[open](session_lifecycle.md#stop-and-start-versus-crossplane-reconciliation).
If registration shares a database with Identity, a reference could replace the Environment claim
(`IDENTITY_CLAIMS_RETIRE`).

### `ENVIRONMENT_RECORD_GRANULARITY` — reconsider the Environment record's granularity

**Unscheduled.** Compare splitting the registration, credential binding, runtime attachment and
optional provisioning intent, using the managed Pod and local process traces in the [Environment
sketch](service_and_storage_boundaries.md#sketch-two-ways-to-start-an-environment). Also test the
split against [shutdown and
deletion](service_and_storage_boundaries.md#what-must-stop-before-an-environment-can-go-away). Share
the compute resource type and Identity binding across [execution-only Environments and Session
hosts](service_and_storage_boundaries.md#could-an-environment-be-execution-only). Keep
workspace and harness storage independently manageable. Decide whether Session hosting needs a
separate lifetime and what depends on it.

### `WORKLOAD_LAUNCH_LIFECYCLE` — credentials for a launched workload

**Left open by the operator, December 27.** Decide when to issue and activate a
credential, how to handle [failed launches](service_and_storage_boundaries.md#where-does-workload-registration-end-and-provisioning-begin)
and retries, and whether to revoke on failure. Compare a lost issuance reply before
Pod creation with replacement of an accepted workload. Decide which component tracks
each case. Keep the current behavior pending review.

### `ENVIRONMENT_ATTACHMENT_AUTH` — authenticate the Environment attachment, not a Kubernetes owner

**Direction confirmed.** Leave launch behavior to `WORKLOAD_LAUNCH_LIFECYCLE`. Check the exact
Environment and credential IDs. Follow the [certificate preference and rollout gates](service_and_storage_boundaries.md#where-does-workload-registration-end-and-provisioning-begin).
Before issuance, prove credential ID uniqueness and non-reuse, extension support, reader
and writer scope enforcement, Certificate admission and receiver compatibility. Cover
standing workloads and rollback. Test that a rebind invalidates the old credential and
that a different Runtime acting as the same Identity cannot take over.

Exercise local process attachment with the real Runtime and no Kubernetes API,
including command delivery and reconnect. Keep the live PolicyService check for this
path. Local verification is a separate decision.

### `WORKLOAD_CREDENTIAL_VERIFICATION_DESIGN` — decide whether certificates and revocation replace the per-request credential lookup

**Open operator decision.** Keep `ResolveWorkloadCredential` on every request or verify
signed binding fields locally with a pushed revocation watch keyed by credential ID?
[Recommendation](service_and_storage_boundaries.md#can-certificates-and-revocation-replace-the-per-request-lookup):
retain the lookup initially. Before switching, settle catch-up after restart, stream cutoff
and partition behavior under `POLICY_WATCH_FRESHNESS`. Evaluate SPIRE issuance and JWT-SVID
support separately.

### `IDENTITY_SUBJECT_AUDIT` — find operations that assume an Environment caller

**Operator decision: mail without an Environment.** The
[caller audit](service_and_storage_boundaries.md#which-operations-assume-the-caller-runs-in-an-environment)
found that even self-mail requires an Environment owner. Should authenticated Identities without
an Environment get the same self-mail exemption, or require an explicit grant for every send?
Recommend keeping self-mail for the exact execution Identity and requiring an explicit
sender-to-recipient Identity grant for other mail. Decide how to resolve the recipient for
unattached Sessions. Resolve these questions with `SESSION_ACCESS_GROUPING_DESIGN`
before expanding admission.

Once authorized, an Identity without an Environment should be able to send and recover its receipt.
Key ownership, retry deduplication and quotas by Identity UID across Environments. Preserve
optional authenticated Environment provenance, including the original on retry. Cover a sender
without an Environment, two Environments sharing one Identity, same-name replacement, spoofed
attribution and foreign-Identity denial. Keep recipient authorization separate.

### `RECORD_COLOCATION_DESIGN` — which records share a database or service

**Unscheduled decision (operator, November 26–30, 2026).** Services may share PostgreSQL under
[separate schemas and roles](../docs/service_boundaries.md#invariants). Decide [which changes must be atomic](service_and_storage_boundaries.md#when-does-deletion-favor-keeping-records-together)
before moving records. Choose service and process boundaries independently.

- Review [Identity deletion](service_and_storage_boundaries.md#which-identity-dependencies-justify-sharing-a-database)
  alongside `IDENTITY_OWNERSHIP_DESIGN`. Compare claims, revocation with advisory preview
  and transactional guards. Keep each owner's claims and `identity_claims` settings until
  its replacement meets `IDENTITY_CLAIMS_RETIRE`. Preserve [standing workload access](service_and_storage_boundaries.md#where-does-workload-registration-end-and-provisioning-begin).
- Use [Dispatcher's cancellation transaction](../controlplane/session_dispatcher/internal/store/subscription.go)
  to decide what must commit on [Session close](#session_close_subscriptions--cancel-subscriptions-on-close)
  and which [provider work](../github_observer/README.md) can follow by durable handoff.
  Preserve new subscriptions on quick reopen. Keep purge scope with `SESSION_AND_INBOX_LIFETIME`.
- Trace deletion through Session mail, History and receipts.

**Exit.** Map each record to its owner and store. For every edge specify a transaction,
fenced cascade, tombstone or outbox and the cleanup owner. Start with the [reference inventory](identity_ownership.md#follow-ups).
Feed `KUBERNETES_DECOUPLING_DESIGN`.

### `APP_IDENTITIES_UI` — identities in the app

**Paused.** Shipped slices are in the app's
[Session creation](../frontend/SPEC.md#session-creation) and
[Environment deletion and cleanup](../frontend/SPEC.md#environment-deletion-and-identity-cleanup)
contracts. Remaining slices, each independent:

- Track the [permission approval card](#agent_permission_requests--request-and-manage-permissions-on-an-identity)
  with its Action. It needs `ACTION_SURFACES_DESIGN`.
- Offer Identity cleanup on Thread finish once `SESSION_AND_INBOX_LIFETIME` and
  `SESSION_LIFETIME_IMPLEMENTATION` define the backend operation. Default cleanup to selected
  only when creation evidence identifies the Identity the app minted for that launch. Today only
  Flux origin is recognizable. `SESSION_MANAGED_IDENTITY` must stamp Session-created Identities
  so `identities/origin.ts` can distinguish them.
- List an Identity's bound Connections and Sessions on its
  [page](../frontend/identities/identity_page.tsx), beside its Environments (operator, 2026-11-09).
- Choose a retained source and retention policy for the Identities an environment previously ran
  as. Its current Environment-owned WorkloadCredential and revoked records give an incomplete history.

**Exit:** cover each slice's BFF routes and capture its screens in visual tests.
[Operator UI design](identity_and_kubernetes_accounts.md#operator-ui)

### `SESSION_SUBAGENT_DELEGATION` — a Session creates and messages a sub-Session

Decide what extra authority a parent Session needs. A [creation receipt](../docs/adr_environment_rules.md#decisions)
alone grants no access to the child. Keep configured services' creation path and
same-Identity read, steer, interrupt and cancel rights. Preserve operator-provisioned
steering.

Use the [delegation contract](../docs/delegated_authorization.md) and verified sender
attribution for same-Identity messaging and wake. Coordinate Environment-free creation with
`CENTRAL_SESSION_WITHOUT_ENVIRONMENT`. Expose configured central models alongside native
choices in Environment discovery.

**Exit.** Review the parent authority and delegation design and identify implementation steps.

### `WAKE_ON_DELIVERY_DESIGN` — whether delivering Session work wakes its environment

The scheduled-agent use case is consolidated in
[persistent agents](persistent_agents.md#authority-wake-and-lifetime). Cron adds no wake authority;
this deferred replacement-policy decision is not released by that proposal.

**Deferred (operator, 2026-11-11); questions added by the operator 2026-11-16.** The
[`environment` rule](../docs/adr_environment_rules.md#decisions) uses `resume` for explicit requests. It has no
`wake` operation. Today a delivery wakes a suspended Environment through the implied same-Identity path
(`identityWakeAssessment`) or a configured broker role (Environments `wake_service_callers`;
Action-attributed sends use the Actions service's broker grant until
[`ACTION_WAKE_AS_IDENTITY`](#action_wake_as_identity--authorize-action-originated-automatic-wake-as-caller-identity)),
gated by `spec.wakeOnSend` and wake budgets. Direction: the sender's right to deliver is already a
grant, so whether delivery starts the Environment is the recipient's choice, a property of the Environment or
of the Session living in a harness inside it, rather than a sender-side "X may wake S" rule. A
per-sender wake rule is not planned (YAGNI, operator 2026-11-11); add it only if a use appears.

Questions for the operator (2026-11-16):

- **Send contract.** The operator's candidate: a send grant is held at Session level ("may send to
  Session X") and implies reviving that Session's Environment as needed. Constraints from the current
  code: lifecycle policy already tells an idle-suspended Environment from a requested stop
  (`WAKE_REASON_OPERATOR_REQUESTED_STOP`), and a requested stop wins over automatic wake today; one
  Environment can host several Sessions, so waking it for one wakes them all; wake budgets are reserved
  per waking caller (Identity or broker service). Session-scoped send grants are also open under
  [`SESSION_ACCESS_GROUPING_DESIGN`](#session_access_grouping_design--access-groups-across-independent-sessions-and-environments).
- **State machine.** One model of Session and Environment states and the transitions between them (send,
  idle suspension, requested stop, resume, deletion), including central Sessions with no environment,
  which have no Environment to revive.
- **`wakeOnSend`.** Whether to keep the per-Environment wake-on-message boolean at all.

Decide which object carries the wake choice (if any remains), how budgets bound a permitted sender,
and what replaces the broker role. **Exit:** a decided design and the PRs it implies.

### `CROSS_IDENTITY_SESSION_BINDING` — binding a Session to another Identity's environment

**Deferred (operator, 2026-11-11).** A Session–environment binding requires the Session's Identity
to equal the environment's bound Identity, with no policy override
([admitting a binding](../docs/adr_environment_rules.md#decisions)). A later rule may allow a binding across
Identities. It needs its own model of what each side may see and do: the environment's Identity
would run work directed by a conversation carrying another Identity's history. Picked up only when a
use needs it. **Exit:** a decided design, or a recorded decision not to allow it.

## 15. Cleanups

Deletions and simplifications that exist only because of a transition, a migration, a superseded
design or a track that has landed: dead code, met gates, compatibility shims, stale names, redundant
tests and docs. **Unblocked** has no gate, or a gate met on devel; **Blocked** names the node, PR or
merge it waits for; **Future** waits on an undecided design or a track not started. Each entry says
what goes, where, the gate and the source; a removal a track's own node lists is linked, not copied,
and feature or design nodes stay in their sections. Not cleanups: fakes kept to inject faults the
real API server cannot produce (named at the fake); the delta settlement flag (operator, 2026-10-13
PDT); upstream-gated tombstones with a verifiable condition in code. Doing one still needs the gate
observed on devel and every reader found.

```mermaid
flowchart LR
    PROTO_PACKAGE_ALIGNMENT[Future: align protobuf packages with their directories]
    RUNNER_LAYERING_VM[Paused: layered VM guest, section 7] --> K3S_TEST_GUEST_RETIRE[Blocked: delete the k3s test guest]
    HISTORY_SERVICE_RENAME[Unscheduled rename, section 8] -. takes its name .-> HISTORY_DATABASE_RENAME[Deferred: rename the sandbox_service database and role]
    CONTROL_PLANE_MIGRATIONS_MERGE[Unscheduled: one migration history for the control plane]
    ENUM_NAME_STRINGS[Unscheduled: stop building and trimming enum names outside the CLI]
```

### Unblocked

Dispatchable now. "Unscheduled" is the operator's priority statement, not a gate.

#### `CONTROL_PLANE_MIGRATIONS_MERGE` — one migration history for the control plane

**Unscheduled; operator, 2026-12-26.** The control plane's database still holds one Goose
history per component, from when they were separate binaries: the Dispatcher's (`public.runner_gateway_dispatcher_goose_version`,
[`session_dispatcher/migrations/`](../controlplane/session_dispatcher/migrations/migrations.go)) and
the Environments record store's (`environment_records.environments_goose_version`,
[`environments/migrations/`](../controlplane/environments/migrations/migrations.go)).
Merge them into one history under `controlplane/migrations/`, the `<component>/migrations/` layout,
with one baseline adopted at both recorded versions. Decide whether `environment_records` folds into
`public`.
Keep every row in place, and check that a fresh install and an adopted copy of staging end with the
same schema.

#### `ENUM_NAME_STRINGS` — stop building and trimming enum names outside the CLI

**Unscheduled; found 2027-01-02 reviewing [#30251](https://github.com/agentydragon/ducktape/pull/30251),** which
applied the operator's pick ("Full proto names, in and out") to the `agentplane` CLI only. Two other places still
build or trim protobuf enum names as strings:

- [`recordstore/runtime_assignments.go`](../controlplane/environments/internal/recordstore/runtime_assignments.go)
  stores Runtime admission without its `RUNTIME_ADMISSION_` prefix and rebuilds the name on read. The
  `runtime_assignment_admission_check` constraint lists the short names, so a change needs a migration.
- [`history_service/cmd/config.go`](../history_service/cmd/config.go) `eventPackers` reads
  `event_block_target_bytes_by_kind` keys as `EVENT_KIND_` plus the uppercased key.

The operator has not yet said whether these should change.

### Awaiting operator review

- **`SAMPLER_STABLE_PROVIDER_PREFIX`** ([#16401](https://github.com/agentydragon/ducktape/pull/16401)):
  decide whether and how changed tools or instructions reach an existing conversation. The sampler
  [reuses the previous request's tools and instructions](../sampler/internal/providerrequest/preparation.go)
  on later requests, so a rollout leaves them unchanged. **Operator, 2026-11-14 UTC:** "older threads
  can stay broken"; no repair or migration of Threads broken by earlier prompt changes.

  Provider rules, from current documentation (2026-11-14):

  - **Anthropic Messages.** A thinking block's signature binds the top-level `system`, the `tools`
    set (name-sorted, so reordering is safe) and every earlier message. Editing them is a 400 when
    enforced (accounts created on or after 2026-08-31, or any request setting
    `thinking.block_binding.prefix_mismatch_behavior`); `drop_block` drops that block and every later
    one. Append-only forms: a mid-conversation `role: "system"` message for instruction changes;
    `tool_addition`/`tool_removal` blocks in such a message (beta
    `mid-conversation-tool-changes-2026-07-01`, tools declared up front with `defer_loading`); and,
    under beta `inline-tools-2026-09-15`, a `tool_addition` carrying a full definition that replaces
    a same-named tool's definition from that point on, with `tools[]` left as first sent.
  - **OpenAI Responses** ([preserved reasoning](https://developers.openai.com/api/docs/guides/preserved-reasoning)).
    The prefix includes `tools`, `instructions`, `text.format` and earlier input items. A change is
    not rejected: reasoning items after it are silently dropped (reported in
    `input_transformations`), with no parameter to change that. Append-only forms: an
    `additional_tools` item to add tools, `tool_choice.allowed_tools` to restrict them, a
    `configuration_update` item for effort or output schema, and an appended developer message for
    instructions.

  Proposal: at a turn boundary, compare the stored baseline with what current code renders and express
  the difference through the provider's append-only form. A difference with no such form on that
  route waits for an explicit boundary (new Thread, compaction). Never edit the baseline; keep
  `drop_block` off. Test by continuing a stored conversation under a changed tool description and
  asserting that the provider accepts it and keeps its reasoning (empty `input_transformations` on
  both APIs). Covers the Responses and Anthropic Messages paths. Tool changes within a Session are
  [`CENTRAL_SAMPLER_DYNAMIC_TOOLS`](#central_sampler_dynamic_tools--change-tool-definitions-during-a-session).

### Blocked

Grouped by the node, PR or merge each waits for.

#### `K3S_TEST_GUEST_RETIRE` — delete the k3s test guest

**Blocked on `RUNNER_LAYERING_VM`.** The system tests' `_vm` targets boot a Bazel-built test guest
under `system_tests/vm/guest`, a second implementation of `agentplane/env/images/vm.nix`'s guest boot
contract (disks by serial, workspace format, harness and tool paths); the two share the static
runner/slice units and native supervision backend. Delete it once the production guest is Bazel-built
and boots in seconds under emulation, and point the k3s VM scenarios at that guest.

### Future

The gate is a decision not yet made or a track not started; nothing here is dispatchable.

#### `PROTO_PACKAGE_ALIGNMENT` — align protobuf packages with their directories

**Future; the source moves it waited for (operator, 2026-11-12) are done, the naming scheme is
undecided.** Inventory Agentplane-owned `.proto` package declarations against their filesystem
locations, including the History read API. Operator, 2026-12-22: for now, no version in package
names or directories. Decide the rest of the scheme and document deliberate exceptions; moving a
file does not by itself require a wire rename. A package rename changes fully qualified message and
service names, including gRPC method paths and `Any` type URLs, even if field numbers stay the same.
Before each proposed migration, inventory clients, persisted or queued payloads, descriptors,
reflection, authorization rules and mixed-version rollouts; define compatibility, data handling and
rollback, with tests for old/new interoperability. Dispatch reviewed migrations separately, rather
than coupling them to package-directory moves.

#### Decisions and tracks

- **The observation naming layer** (`Event.observation`, Runtime's observation handling, History's
  `ReadSessionObservations` and `ReadNativeFrames`, the debug UI): squash to "Event" if the operator
  agrees it is not a deliberate distinction. Source: [frontend TODO](../frontend/TODO.md#session-view-ux).
- **One result shape for executors:** the MCP edge and sampler share an [Action result formatter](../action_service/client/actionresult/results.go).
  Remove its per-executor dispatch once all executors return MCP tool results. The conditions and retained rationale are in the
  [Action Service follow-up plan](../action_service/plans/followups.md#one-result-shape-for-executors).

#### Authentication: waiting on a decision

- **Pod-bound checks per route** ([identity plan open question 1](identity_and_kubernetes_accounts.md#open-questions-and-tricky-bits)):
  Dispatcher and the lifecycle manager no longer gate privilege on Pod proof. Once every workload
  is an Identity SVID with a per-incarnation credential, each route decides whether Pod proof still
  adds anything; delete checks that do not.

#### `HISTORY_DATABASE_RENAME` — name the database for its owner

**Deferred by the operator; not dispatchable until selected.** The old Sandbox Service is gone, but
the `sandbox_service` database, role and `postgres-sandbox-service` Secret remain in use by the
History Service. This is a naming cleanup, not permission to recreate or drop the database. Rename
the database and role in place (`ALTER DATABASE`/`ALTER ROLE ... RENAME`) and have the CNPG
`Database` and managed role adopt the new names; recreating the database under a new name would copy
the log. Verify the History Service reconnects with no data movement. Update the
`history_service/migrations/migrations.go` and `cluster/cdk8s/agentplane/history_service.py` docstrings.

## 17. Two binaries and the Go layout

### Stored data cutovers

Use the [migration census](migration_census.md) to check remaining rows. Record counts alongside
the serving staging revisions. The closeouts worker runs it (reported by the dispatcher thread 2027-01-01 10:55 UTC). Retire a format when no retained data or live consumer needs it.

Session inbox content is outside the ProtoJSON migration. Agents read these messages directly,
including natural-language mail, provider events and Dispatcher cancellation notices with embedded
Sources. Keep existing payloads readable in their current formats. Whether to keep JSON or introduce
a typed envelope with a free-text option is a separate mail design decision. Internal subscription
state and routing metadata remain in scope.

**SAMPLER_RECEIPT_ENCODING** is a separate decision about Action receipts in BoundaryRecord
evidence. Preserve correlation and fragment ordering during reconstruction.

#### `RELEASE_SEQUENCING_GATE` — hold a rollout step until live predicates hold

**In flight, research only; the Research worker, reported by the dispatcher thread 2027-01-01 10:55 UTC.** Rai, 2026-12-31 20:29 UTC: "checking predicates like "agentplane sampler
must be reporting healthy from a image cut from at least this image and this migration must report
complete" would be nice, the existing issue should cover that as a thing". Rollout steps are sequenced
by hand today: reader before writer, image before config, removals after callers' images are pinned.
[#4339](https://github.com/agentydragon/ducktape/issues/4339) proposes declared prerequisites that block
a merge until met ([design comment](https://github.com/agentydragon/ducktape/issues/4339#issuecomment-8264742646):
incident timeline, two shapes, Prow and Tide as precedent); [#9599](https://github.com/agentydragon/ducktape/issues/9599) covers gating on migration
and replacement-rollout health. The operator prefers not to tie the mechanism to GitHub.

A pinned image is not enough. The GitHub Observer's JSON column drop
([#29711](https://github.com/agentydragon/ducktape/pull/29711)) merged seven minutes after its binary-only
callers ([#29709](https://github.com/agentydragon/ducktape/pull/29709)), with the callers' image pinned.
Research the same day found that the drop ran while replicas on the older image still served, and those
lost webhook ingest. So a gate checks what is live: the image every serving replica runs, and whether a
migration reports complete.

**Exit:** a proposal for Rai naming where predicates are declared, how each is proved live, and how a step
is held until they pass.

### Existing Go layout work

Use the [Go reorganization plan](https://agentydragon.github.io/ducktape/agentplane-organization/) for evidence and line-level steps.

Before another fixture split, check whether the [December selector replay](../../devinfra/ci/debug/system_test_feedback/selector_fanout_2026_12_12.md) still covers the proposed change. Measure matched warm and cold required feedback in the [qualification tracker](https://github.com/agentydragon/ducktape/issues/16099).

| Plan stage                      | DAG node                        |
| ------------------------------- | ------------------------------- |
| 5. Waiting on service decisions | `JOURNAL_REPRESENTATION_DESIGN` |
| 6. Deferred                     | `PROTO_PACKAGE_ALIGNMENT`       |

```mermaid
flowchart LR
    ENVIRONMENT_KEEP_ALIVE_HOLDS[Proposed design: keep-alive holds]
```

### `ENVIRONMENT_KEEP_ALIVE_HOLDS` — keep an Environment awake until a time

**Proposed design; operator, 2026-11-14 05:18 UTC:** "I'm sure you can find a good solution. I think
something like "please keep this sandbox alive for me until time X"'would be probably reasonable."
Today only the Runtime extends awake time. Proposal (Go plan, keep-alive): one hold per Environment and
holder with an absolute expiry; while the latest unexpired hold is in the future the controller
starts no idle suspend and reports holders on the Environment's status. Holds never wake, a requested
stop wins, expiry only suspends, the controller re-evaluates on hold changes and at the expiry
without polling, and whoever may resume an Environment may hold it. **Exit:** a reviewed record shape and
authority, then the controller change.
