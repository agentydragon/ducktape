# Agentplane direction changes

This log records approaches we tried and later left behind. Links point to the decisions and code
at the time; some use the old names _Thread_ for Session and _Sandbox_ for Environment.
For current behavior, follow the linked design docs. Dates are UTC.

## 2026-10-27 · Agentplane-owned sampling, not a central upstream Codex app-server

- **Tried:** [#12209](https://github.com/agentydragon/ducktape/pull/12209) ran an upstream Codex
  app-server centrally and relayed work to an executor. It was a spike, not a production cutover.
- **Why:** The [decision record](design.md#central-upstream-codex-app-server-rejected) calls out
  “No registration path” for the relay. It also records a failure the architecture had to expose:
  “Exactly-once shell effects cannot be inferred from a missing receipt.”
- **Changed to:** An Agentplane-owned Central Sampler first landed in
  [#12225](https://github.com/agentydragon/ducktape/pull/12225).
  [#13426](https://github.com/agentydragon/ducktape/pull/13426) deleted the spike and kept its findings.
- **Keep:** Test a candidate harness against lost replies and executor reconnects, not just a
  successful tool call. Loss of a reply is not evidence that a side effect did not happen.

## 2026-11-14–18 · Runtime calls and the November service split

- **Tried:** In October, Pod and VM Runtimes dialed the Gateway
  ([#10111](https://github.com/agentydragon/ducktape/pull/10111),
  [#10123](https://github.com/agentydragon/ducktape/pull/10123)). The Gateway tracked which
  connection owned each Runtime. The Sandbox Controller and Runner Gateway were separate
  deployments ([#9941](https://github.com/agentydragon/ducktape/pull/9941)).
- **Why:** The [routing change](https://github.com/agentydragon/ducktape/pull/16335) records that any
  authenticated Gateway replica could call the Runtime, so connection ownership was no longer
  part of routing. The [two-binary ADR](../controlplane/docs/adr_two_binaries.md) records Rai's
  “Adopt it” for the deployment split. The reason for choosing two binaries specifically isn't recorded.
- **Changed to:** The Runtime listens and checks the Sandbox UID, workload UID and boot identity.
  [#16365](https://github.com/agentydragon/ducktape/pull/16365) deleted the former connection
  records and routes. Sessions and Environments rolled out beside the old deployments
  ([#17225](https://github.com/agentydragon/ducktape/pull/17225),
  [#17355](https://github.com/agentydragon/ducktape/pull/17355));
  [#17590](https://github.com/agentydragon/ducktape/pull/17590) scaled the legacy deployments to
  zero after traffic moved. The two-binary layout was itself superseded; see the current
  [Control Plane and Runtime Gateway deployment](../controlplane/README.md).
- **Keep:** Authenticate the workload at the receiver and fence execution ownership separately
  from transport routing. Move callers before taking old deployments down.

## 2026-11-30–12-05 · Native Kubernetes records to PostgreSQL

- **Tried:** Agentplane used native Kubernetes objects as its authoritative records for Identity,
  policy, Sandbox, templates and workload registrations. Early sources include the
  [PolicySet and PolicyBinding CRDs](https://github.com/agentydragon/ducktape/pull/10125) and
  [Sandbox and SandboxTemplate](https://github.com/agentydragon/ducktape/pull/10149).
- **Why:** The [Identity ADR](adr_identities.md) records that “reference invariants need one
  transaction, which Kubernetes lacks across objects.” The
  [Environment migration plan](https://github.com/agentydragon/ducktape/commit/c4515dcfad) records
  Rai's sequencing: “first move to DB, then consider granularity and such”. It also says to
  preserve Environment UIDs because Dispatcher, queued work and History use them.
- **Changed to:**
  - Policy Service gained PostgreSQL Identity rows
    ([#21060](https://github.com/agentydragon/ducktape/pull/21060)); Crossplane began declaring
    Identities through its API ([#21061](https://github.com/agentydragon/ducktape/pull/21061)),
    and the native Identity type was retired
    ([#21211](https://github.com/agentydragon/ducktape/pull/21211)). Crossplane recreated
    declared PolicySets and PolicyBindings through Policy Service CRUD while Identity UIDs
    stayed in place ([#21170](https://github.com/agentydragon/ducktape/pull/21170)).
    Egress credentials also moved to Policy Service before the old type was removed
    ([#21275](https://github.com/agentydragon/ducktape/pull/21275),
    [#21474](https://github.com/agentydragon/ducktape/pull/21474)).
  - Environments mirrored Sandbox rows before switching authority and removing the last native
    Sandbox CRD and its install path
    ([#22047](https://github.com/agentydragon/ducktape/pull/22047),
    [#22264](https://github.com/agentydragon/ducktape/pull/22264),
    [#22366](https://github.com/agentydragon/ducktape/pull/22366)).
    Templates and workload registrations moved separately: templates into the Environment API
    before native retirement ([#22201](https://github.com/agentydragon/ducktape/pull/22201),
    [#22291](https://github.com/agentydragon/ducktape/pull/22291)); registrations to the
    database-backed store and issuer before the WorkloadCredential CRD was removed
    ([#22214](https://github.com/agentydragon/ducktape/pull/22214),
    [#22352](https://github.com/agentydragon/ducktape/pull/22352),
    [#22356](https://github.com/agentydragon/ducktape/pull/22356)). EnvironmentTemplate was later
    removed as a product resource; the settings stayed in Git
    ([#28887](https://github.com/agentydragon/ducktape/pull/28887)).
- **Keep:** Preserve identities that other services reference; do not combine a storage cutover
  with a resource redesign. Crossplane declarations remain for resources such as Identity and
  policy, but they reconcile through service APIs. Kubernetes still runs workloads; its objects
  are not Agentplane's product database.

## 2026-12-21–25 · gRPC-Gateway JSON routes to native gRPC and browser Connect

- **Tried:** The October [gRPC-Gateway spike](https://github.com/agentydragon/ducktape/pull/10662)
  led to generated JSON endpoints, including Dispatcher
  ([#11116](https://github.com/agentydragon/ducktape/pull/11116)). App browser RPCs also used
  REST and NDJSON.
- **Why:** The [Connect cutover](https://github.com/agentydragon/ducktape/pull/26924) records that
  “Connect-Web and Connect-Go handle production framing” and that no new proxy or deployment was
  needed. A separate reason for standardizing all RPCs on this boundary isn't recorded there.
- **Changed to:** App serves browser RPCs with binary Connect and forwards remote calls over
  native gRPC. [#27003](https://github.com/agentydragon/ducktape/pull/27003) removed
  gRPC-Gateway generation for Actions and Web Push, and
  [#27748](https://github.com/agentydragon/ducktape/pull/27748) removed the old JSON Connections
  routes. Login, OAuth callbacks and other non-RPC endpoints still use HTTP. See
  [service boundaries](service_boundaries.md).
- **Keep:** Give the browser one typed RPC boundary without forcing browser transport onto
  backend services. During a protocol cutover, don't turn a failed write into an implicit retry.

## 2026-12-23–24 · Electric shapes to History events

- **Tried:** In September, [#7563](https://github.com/agentydragon/ducktape/pull/7563) added
  Electric-backed synchronization, and [#7689](https://github.com/agentydragon/ducktape/pull/7689)
  gave each thread a windowed shape.
- **Why:** The [accepted plan](https://github.com/agentydragon/ducktape/blob/6f7c1446e5/agentplane/plans/thread_sync/README.md#why-replace-electric)
  records “Server events retire client positions”: migration 39 and the December 22 switchover
  invalidated the slot, purged shapes, and caused open clients to reread their windows. It also
  records eager body reads, broad replay after reconnect, and the operational cost of the slot and
  deployment.
- **Changed to:** History's `ReadSessionEvents` and `FollowSession` serve filtered Events, and
  the browser folds them into the view
  ([#27530](https://github.com/agentydragon/ducktape/pull/27530)).
  [#27589](https://github.com/agentydragon/ducktape/pull/27589) removed Electric from staging;
  [#27597](https://github.com/agentydragon/ducktape/pull/27597) removed App/test support;
  [#27599](https://github.com/agentydragon/ducktape/pull/27599) removed its publication and grants.
  See [Session view sync](session_view_sync.md).
- **Keep:** Make range reads, body budgets, and reconnect positions explicit in the API rather
  than exposing database replication positions. Changing the sync protocol did not require
  redesigning the persisted event format in the same cutover.

## 2026-12-30 · Own-Identity RPCs no longer go through Actions by default

- **Tried:** Reflected agent calls entered the Action Service under the caller profile. First a
  PolicySet and then [#29289](https://github.com/agentydragon/ducktape/pull/29289) auto-approved
  this route for the agent's own Identity.
- **Why:** [#29289](https://github.com/agentydragon/ducktape/pull/29289) records the authority
  rule: “Any agent may call any Agentplane RPC as itself without approval, and the called service
  decides what that Identity may do.” The direct route preserves that rule without using an Action
  as the ordinary RPC transport.
- **Changed to:** MCP Edge and Central Sampler call annotated unary RPCs directly under delegated
  caller authority. [#29426](https://github.com/agentydragon/ducktape/pull/29426) switched Edge;
  [#29446](https://github.com/agentydragon/ducktape/pull/29446) retired the reflected
  caller-profile route in both hosts. Actions remain for named-Identity approval and explicit
  Action workflows, including History's long-running wait. See
  [agent RPC authority](agent_rpc_authority.md).
- **Keep:** The receiver authorizes the effective Identity on either route. A refused or
  ambiguous direct call must not silently become an Action.

## 2027-01-01–02 · Code Mode stdio host to supervised cell workers

- **Tried:** The Central Sampler initially ran JS cells through a resident stdio host
  ([#12225](https://github.com/agentydragon/ducktape/pull/12225)). Cells and their saved values
  depended on that process.
- **Why:** The [pool design](https://github.com/agentydragon/ducktape/blob/59bbb7d92e/agentplane/sampler/plans/code_mode_isolates.md)
  records that all 260 observed losses in its staging sample followed owner changes, not host
  crashes. Rai asked for “storing data in postgres for store/load and orderly drains for
  peaceful rolls” and selected the shared pool first.
- **Changed to:** PostgreSQL holds cell state and events; supervisors lease work to workers. An
  expired supervisor lease records worker loss without replaying the cell
  ([#29630](https://github.com/agentydragon/ducktape/pull/29630)).
  [#29936](https://github.com/agentydragon/ducktape/pull/29936) switched new cells in staging;
  [#29951](https://github.com/agentydragon/ducktape/pull/29951) restored the pool after rollback.
  [#30185](https://github.com/agentydragon/ducktape/pull/30185) removed the old executable and
  [#30577](https://github.com/agentydragon/ducktape/pull/30577) removed the remaining Sampler
  host and test peer. In-memory stdio cell state did not migrate.
- **Keep:** Make the owner and outcome of in-flight work durable. A replacement worker is not
  permission to replay a cell or its callbacks.

## 2027-01-02 · Sandbox Actions retired in favor of bound Environments

- **Tried:** The Sandbox Action family provisioned and ran isolated boxes for agents.
  [#10150](https://github.com/agentydragon/ducktape/pull/10150) moved staging boxes to plain
  Pods; [#11393](https://github.com/agentydragon/ducktape/pull/11393) added the Go execution path.
  These boxes were separate from the native Sandbox records described in the PostgreSQL migration.
- **Why:** The [retirement plan](https://github.com/agentydragon/ducktape/pull/30161)
  explicitly accepted that “Haku and public-coder lose automatic creation of separate boxes.
  They can run processes in a bound Environment.” The withdrawal was gated on proving the
  replacement provisioning and resume path.
- **Changed to:** Use Processes in an authorized bound Environment.
  [#30227](https://github.com/agentydragon/ducktape/pull/30227) withdrew the staging Action
  group, [#30228](https://github.com/agentydragon/ducktape/pull/30228) removed its executor and
  cards, and [#30229](https://github.com/agentydragon/ducktape/pull/30229) removed obsolete
  grants and packaging. The [rollout record](https://github.com/agentydragon/ducktape/pull/30326)
  gives 06:57 UTC for withdrawal and 06:59 UTC for deletion of the last three staging boxes.
- **Keep:** Prove a replacement can provision storage and resume work before withdrawing the old
  workflow. Record which capability is intentionally lost; access to an existing Environment is
  not permission to create another one.

## 2027-01-02 · Environment-free Sampler Sessions use Processes RPCs

- **Tried:** `exec_command` and `write_stdin` addressed a Session's executor. The
  [multi-Environment trial](https://github.com/agentydragon/ducktape/pull/30318) also exercised
  naming an Environment on a per-command call.
- **Why:** The [comparison plan](https://github.com/agentydragon/ducktape/pull/30326) put
  fixed Environment, per-call Environment and Processes variants side by side. Rai chose “Process tools only”
  for Sessions without an Environment in the
  [January 2 decision](https://github.com/agentydragon/ducktape/pull/30363). The record does not
  give a separate rationale for preferring that variant.
- **Changed to:** [#29879](https://github.com/agentydragon/ducktape/pull/29879) exposed the
  Processes RPCs as direct tools. A new Central Sampler Session doesn't acquire a fixed executor
  ([#30569](https://github.com/agentydragon/ducktape/pull/30569)); calls name the bound
  Environment and then the process. This was not a blanket removal of native exec tools or a
  rewrite of previously authorized fixed-executor Sessions.
- **Keep:** Select the Environment explicitly and let the receiving service check the agent's
  binding. An Environment identifier is not a grant.

## 2027-01-02 · Session setup scripts (removal in progress)

- **Tried:** [#8698](https://github.com/agentydragon/ducktape/pull/8698) added a one-time shell
  setup script before each Thread's harness launch, with durable setup events.
  [#17963](https://github.com/agentydragon/ducktape/pull/17963) kept interrupted setup terminal
  rather than replaying it. This was distinct from the older
  [once-per-Environment bootstrap hook](adr_environment_bootstrap.md), removed in December ([#28254](https://github.com/agentydragon/ducktape/pull/28254)).
- **Why:** On January 2 at 16:25 UTC, Rai said that central Sessions should not attach an
  Environment: “I'd just let it ride on attachment of environment to identities probably”
  ([#30540](https://github.com/agentydragon/ducktape/pull/30540)). At 20:19 UTC he extended
  the removal to hosted harnesses too, “to be uniform with central sampling”
  ([decision and plan](https://github.com/agentydragon/ducktape/pull/30580)).
- **Changed to:** [#30553](https://github.com/agentydragon/ducktape/pull/30553) stopped the App
  from sending an Environment, working directory, or setup script for Sampler Sessions. For
  hosted harnesses, [#30581](https://github.com/agentydragon/ducktape/pull/30581) replaced
  preset `setup_script` and `cwd` with short workspace and checkout instructions (merged
  January 2 at 20:33 UTC). The DAG node `SESSION_SETUP_SCRIPT_REMOVAL` tracks what's left:
  App refusal of the old fields, removing the script machinery after a staging-wide setup
  count, and a separate PR for stored setup data.
- **Keep:** Workspace preparation and Session startup have different lifecycles. Retiring a
  startup hook doesn't make preparation unnecessary, and an interrupted side effect must not be
  silently retried.
