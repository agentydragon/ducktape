# EnvironmentService

`EnvironmentService` owns managed Sandbox creation, template listing, discovery, watches, and
separately authorized lifecycle and policy mutations. It is a separate gRPC service from the Session Dispatcher,
served by every Sandbox Controller replica on its independent listener at `environments:8082`. Its public contract is defined in
[`agentplane/environments/v1/environment_service.proto`](../../v1/environment_service.proto).
Its discovery and resume method paths are:

- `/agentplane.environments.v1.EnvironmentService/ListEnvironments`
- `/agentplane.environments.v1.EnvironmentService/GetEnvironment`
- `/agentplane.environments.v1.EnvironmentService/WatchEnvironments`
- `/agentplane.environments.v1.EnvironmentService/WatchEnvironment`
- `/agentplane.environments.v1.EnvironmentService/ResumeEnvironment`
- `/agentplane.environments.v1.EnvironmentService/WakeEnvironment`

The receiver admits workload SVIDs naming the live Identity and exact service SVID role grants.
It rejects Kubernetes bearers and performs no TokenReview. Actions delegation uses a service SVID
and typed effective-Identity/provenance metadata on explicitly configured methods. Read, management,
launcher and operator grants remain independent. Identity callers can list/get/watch only Sandboxes
whose current acting Identity pin exactly matches their live name and UID. Recreating an Identity
under the same name does not transfer access; the Sandbox must be explicitly rebound to the new UID.
Credentials for the old UID are refused.
Use `EnvironmentSelector{uid}` to select an exact Sandbox. A legacy target can also check namespace and name.
Absent, replaced and unauthorized targets
remain `NOT_FOUND`.

`GetEnvironment` returns the current descriptor immediately. `WatchEnvironment` accepts the same
exact target and sends a current descriptor followed by changed snapshots. It observes Kubernetes
state, including current incarnation Pod diagnostics, even while the target is suspended, with
no connection to its Runtime. Each snapshot repeats the live target and caller-specific Identity
ownership check. Metadata changes and observation timestamps alone
do not emit duplicate snapshots.

The watch is a current-state subscription: intermediate states may be coalesced, and reconnection
starts with a fresh snapshot. Target deletion/replacement or loss of access ends it with `NOT_FOUND`;
a lost Kubernetes source ends it with `UNAVAILABLE`. Clients retain their last observation as stale
and reconnect to observe again. Waiting for readiness is a client operation over this stream;
neither get nor watch requests resume. CLI and Action/MCP wait adapters are separate work.

List requires a limit from 1..100. Identity
callers page through their visible Sandboxes with a lexical Sandbox-name cursor; it only skips
entries and cannot widen access. Broad direct readers may page over the namespace using a Kubernetes
continuation token.

`ResumeEnvironment` separately checks the exact target and either an explicit Identity `resume`
rule or direct operator authority through the shared [lifecycle manager](../../lifecycle/README.md).
Identity grants cannot override operator stops. Ordinary ServiceAccount self-resume remains denied. Listing or reading a target does not authorize
changing it. The observed wake generation and opaque resume precondition bind an ordinary request to
that Sandbox UID and generation; the backend rechecks current identity, policy and state when the
token is used.

Workspace paths and harness/model/effort choices are deployment-configured facts. They are returned
only when the target's exact template has a published mapping; custom templates preserve
these fields as unavailable. The workspace descriptor says whether the configured root is enforced
by that template's Runner; it does not add a cwd restriction. The current Runner creates missing
requested cwd directories while materializing a Session.
Per-target instructions are absent because the Sandbox API has no such field; bootstrap scripts are
not treated as instructions. Platform guidance is a separate source.

Readiness, operating mode, stop stage, automatic wake-on-send status and explicit-resume eligibility
are separate current facts. Explicit-resume eligibility includes a denial reason and is evaluated
against the caller's live UID and its explicit Identity rule or configured direct operator grant;
it does not depend on `wakeOnSend`. Automatic Identity wake has its own assessment
and uses the shared lifecycle manager under the `wakeOnSend` and existing
`resumePolicy.allowOwnServiceAccount` opt-in. Environments' configured `wake_service_callers`
remain automatic-only broker grants for its own assessments and `WakeEnvironment` service
requesters. Dispatcher preserves the Actions service as requester for Action-attributed rows
and keys service wake budgets by exact SPIFFE ID.

`WakeEnvironment` admits only exact service SVIDs in `wake_executors`. The request names the target,
the requester whose delivery waits (a live Identity or a service SPIFFE ID) and the wake generation
the executor reserved budget to advance. The requester's automatic-wake policy applies, never the
executor's own grants, and the write happens only at that generation. It has no HTTP facade.

`GetEnvironmentTemplate`, `CreateEnvironmentTemplate`, `UpdateEnvironmentTemplate` and
`DeleteEnvironmentTemplate` admit only exact service SVIDs in `template_writers`, such as the
Crossplane provider applying template declarations. They keep templates in the record store under
unique names; the store assigns each template a UID. A create may carry an idempotency key: a retry
with the same spec returns the template it made, and a key whose template is gone stays spent.
Update and delete name the UID and fail `FAILED_PRECONDITION` once the name holds another template.
Specs decode strictly into `SandboxTemplateSpec` and must pass the controller's own template checks.
Sandboxes start from these rows, and `ListEnvironmentTemplates`, for Environment launchers and managers,
lists their names. The template-writer RPCs have no HTTP facade.

Call `EnvironmentService.ResumeEnvironment` explicitly, then observe the same target again.
`REQUESTED` confirms acceptance of desired running state, not readiness; no Session or input is
opened or replayed. Reconcile an uncertain reply before taking another action. The
`agentplane environments` commands and their endpoint and credential selection are in the
[Agent CLI](../../../docs/agent_cli.md#commands).

For a child Session, choose a separate path under the configured root, such as
`/state/workspaces/ci-latency-2026-10-31`. The Runner creates missing cwd directories while materializing
the Session, so a prior `mkdir` is unnecessary. On templates that omit a configured workspace
boundary, this path is guidance on the mounted workspace volume; the Runner's existing path checks
remain authoritative. The target's workspace volume is shared by its Sessions; a distinct cwd is
workflow organization, not isolation.

`WatchEnvironments` sends an initial caller-visible inventory in bounded chunks and a completion
marker, followed by per-environment upserts and UID-fenced removals. List, get, and both watches
use `EnvironmentDescriptor`, with configuration, observed state, caller-specific actions, and
Kubernetes diagnostics grouped into separate submessages. Reconnection starts a new snapshot;
intermediate changes may be coalesced. Exact service SVIDs in `service_readers` can read all Sandboxes;
the grant authorizes no writes and is not inherited by delegated callers. Identity callers see only Sandboxes bound to that Identity; their descriptors
omit the execution ServiceAccount and automatic-wake eligibility. They expose resume eligibility,
wake generation and a token only while an explicit rule authorizes resume. A delegated Action's component reader grant is never inherited by the
effective Identity.
An idle stream stays open while its credential remains valid and closes when revalidation fails.

Service SVID role grants and delegation: [SPEC.md](SPEC.md#resume-and-ownership).

The implementation is internal to Environments. Consumer tests use the wire interface through
`environments/testing/servicetest`; production consumers use gRPC. Explicit resume and `WakeEnvironment` are internal at
`environments/internal/resume`. Both RPCs use the same guarded-write implementation in
`environments/lifecycle`. The Dispatcher reserves budget and calls the RPC through
[`dispatcher/wake`](../../../session_dispatcher/dispatcher/wake/manager.go).
