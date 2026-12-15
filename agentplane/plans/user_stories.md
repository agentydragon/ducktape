# User stories: the shape Agentplane is growing toward

Status: **north star, written down from Rai's description (2026-09-03).** These are the
experiences the stretch nodes in [`task_dag.md`](task_dag.md) exist for. Each story names what
already stands under it and what is still missing; a story leaves this file when the app delivers
it. A recurring theme is the **trust tier** of an agent identity: which credentials it may hold,
which data it may receive, which transcripts it may read, and who judges its channel. A tier is an
application built on those separate parts, a convenient named bundle, not a concept the base
requires ([principles](../docs/principles.md#separate-concepts-mixed-and-matched-no-opaque-bundles)).

## 1. Ask me, I decide

Rai chats with an agent. Mid-task the agent needs something it does not have: use of a token for
one call, a Kubernetes permission, a command run on Rai's own machine for diagnostics. The ask
reaches Rai as a card wherever Rai is, with the agent's rationale; Rai approves or denies either
the single operation or a standing grant. The agent keeps working meanwhile and learns the
decision as a later input in its thread.

Standing under it:

- Agents ask through the Action Service: `request_action` on the MCP edge or
  [`agentplane actions submit`](../docs/agent_cli.md) records the request, and `get_action_result`,
  `submit --wait` or the runner-session inbox returns the Decision. The agent working on Agentplane
  lives this story from the agent's side every time it needs a key it does not hold.
- The [Action Service](../action_service/SPEC.md): one invariant ActionRequest, a separate human
  Decision, automatic at-most-one Execution, a namespaced Action catalog with MCP executors, and
  Action policies that auto-approve within reviewed scope.
- Submission is non-blocking. Agents can follow Decision/result events through an SA-authorized
  runner-session inbox and machine notices from the [notification service](../notification_service/README.md).
  Replacing the source's idle Action-history polling remains
  [`NOTIFICATION_ACTION_FEED`](task_freezer.md#notification_action_feed--remove-idle-action-history-polling).
- [External access](task_freezer.md#access--delegated-versus-brokered-external-access) (deferred): delegated identity where the target's RBAC can
  express the boundary, brokered credential where it cannot, agent-requested grants, and the
  revocation gate (placeholder token, substitution only while the ledger and the apiserver agree).
- Credentialless egress, running on staging: per-Pod sidecar, central proxy holding the
  credentials and the per-identity rules, placeholder tokens the agent cannot use elsewhere
  (<../egress/SPEC.md>). Two halves of the ask are already there — a refused call comes back as
  `403` with a machine-readable reason, and an agent can read which rules it is bound to, so it can
  tell what it lacks from what it was never given.
- A standing grant already has an object to be: a `PolicyBinding` the app creates and revokes
  for the operator while a Sandbox runs, each grant its own binding with its own expiry ([`../docs/egress_composition.md`](../docs/egress_composition.md#a-grant-after-launch-is-a-new-binding)).
- Host commands: Haku's node daemons (`hostexec`) already run an approved command on a named
  machine.
- Delivery to Rai: the Action Service sends one batched approval Web Push for the pending requests
  ([README](../action_service/README.md#action-live-updates-and-approval-web-push)), as Haku
  Console does for waiting tool calls ([`haku/SPEC.md`](../../haku/SPEC.md)), and the app shows the
  waiting queue in a strip whenever its sidebar is closed
  ([README](../app/README.md#action-live-updates-and-browser-notifications)).
- [`../docs/hooks.md`](../docs/hooks.md): a `PreToolUse` deny with a reason is the cheapest way to
  turn a refused call into an ask the model understands.

Missing:

- **A permission-request Action type** whose approval view shows the account, sets and duration
  ([`AGENT_PERMISSION_REQUESTS`](task_dag.md#agent_permission_requests--an-action-type-and-approval-view-for-permission-requests)).
- **Standing grants as a separate product.** A `PolicyBinding` represents reusable authority, for
  any rule type, written by the operator in the app; it is not
  another outcome or repeated Execution of one ActionRequest.

## 2. Trusted orchestrator, untrusted fleet

Haku holds Rai's personal data and runs on Anthropic models; it is trusted. Rai wants Haku to
spawn, manage, and delegate to a fleet of Codex agents on OpenAI models, on one condition: the
work Haku hands them involves only public data. Codex agents build generic, non-sensitive things
in public (code, simulations, tooling; `finance/augur` is the model), and Haku slots the private
data in afterwards, for instance to run a personalized simulation. Those agents hold only the
tokens Rai is fine with OpenAI touching. A later, optional safeguard could put a classifier or
judge on the channel between Haku and the fleet to check for sensitive content; it would not
guarantee that nothing sensitive crosses. This is outside v1.

Standing under it:

- One Sandbox per agent, each running as a ServiceAccount of its own, which is what the central
  proxy keys credentials and rules on.
- Threads outlive sandboxes (`T1`): every event on both sides of a delegation is stored under
  a thread, so the audit of what crossed the channel is the same store the UI reads.
- The threads API is the seed of cross-transcript reads. Haku's
  [information trust tiers](../../haku/plans/information_trust_tiers.md) sketch scopes conversation
  reads to the reader's trust tier: the fence is the tier, not the room.
- Same-privilege delegation: an agent or MCP client opens child Sessions in an existing environment
  of its own account, submits input and reads compact retained turns and the final assistant text
  ([`session_delegation`](../action_service/session_delegation/README.md)), so an orchestrator need
  not follow every native frame.
- Messaging in any topology: a `session_inbox_access` rule grants one direction of sends to tagged
  or named Sandboxes, independently of transcript reads
  ([API](../session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes)).

Missing:

- **Tiers as bundles over identities.** A sandbox can be launched with the tier of the model
  provider it talks to, and the tier pre-selects the credential set the proxy will substitute (the
  OpenAI-safe set), the transcripts the agent may read, and whether a judge sits on its channel.
  Each part stays separately configurable, and backends see the resolved parts, not the tier name.
- **Delegation across tiers.** One candidate uses the objects Rai uses: it creates a sandbox
  from a template its identity may use, opens a session, sends an `Input`, and reads the
  session's events. Its prompt tells it which templates and RBAC configurations it may create
  without asking, that doing so is allowed, and how to start and monitor an agent. This candidate
  needs no additional task/delegation object. A2A for communication remains an
  [open alternative](multiagent_communication.md#prior-art-and-protocol-scope); its
  [harness/thread-protocol rejection](../docs/a2a.md) remains decided.
- **Optional future content safeguards.** A classifier or trusted-model judge could examine
  cross-tier messages; outbound disclosure and inbound prompt injection are different concerns.
  This is outside v1. Placement, allow/redact/block semantics, evidence and implementation remain
  [open](multiagent_communication.md#information-transfer-and-v1-scope), and do not replace messaging
  permissions.
- **The orchestrator's identity on the API.** Haku creates and suspends sandboxes under
  its own Kubernetes identity, presenting an audience-scoped token the way the Ducktape agent does
  on staging today. What it may create is a permission on that identity, held wherever the app
  keeps policy; a SandboxTemplate is a Pod shape and carries no permission, because editing a
  template never changes a running Pod, while a permission on the identity can (Rai).
- **Delivery and safeguards for cross-tier messaging** remain open in the
  [communication design space](multiagent_communication.md).
- **Subscriptions to lifecycle events.** An agent that spawned another subscribes to what happens
  to it, "this sandbox died" first of all, and gets that as an input; the same delivery path as
  an approval decision, with the sandbox inventory as the source.

## 3. An orchestrator with specialists

Haku decides on its own to spin up specialist agents, delegates parts of a task, waits for or is
woken by their results, and folds them together. Rai sees the fleet: which agent is working on
what, for whom, under which tier, and can step into any thread.

Standing under it: everything in story 2, plus named threads and search (`T2`, `T3`), which is how
"which agent did this, and why" is answered later.

Missing:

- **A fleet view.** Threads grouped by the orchestrator that owns them, with the delegation edges
  visible, in the same app that shows a single session today.
- **Wake-ups.** A specialist's `TurnCompleted` reaching an idle orchestrator as an input, when it
  asked to be woken, is the same delivery path as an approval decision; the batcher makes a burst
  of results one input.
- **Every agent-addressed event in the inbox.** The
  [notification service](../notification_service/README.md) inbox is the queue an agent reads
  and explicitly acknowledges, with a notice telling it the inbox is non-empty; it receives Action
  and GitHub events and peer messages. A sandbox dying and a turn completing are not sources yet.
- **Cross-transcript reads for the orchestrator**, tier-scoped, so Haku can read what a specialist
  did without the specialist being able to read Haku.

## 4. Haku itself lives here

Haku is not a client of Agentplane: it is an agent running in an Agentplane harness, long-lived,
managing Rai's life and doing whatever is useful. Its definition and its memories live in a git
repository, as the current `haku-state` does (the root cards `AGENTS.md`, `SOUL.md`, `MEMORY.md`
and the hubs; [`haku/README.md`](../../haku/README.md)), so the sandbox is disposable and
Haku is not: a new sandbox clones the repository and resumes.

Standing under it:

- A sandbox whose harness resumes across process restarts and suspend/resume, and whose
  thread outlives it (`T1`).
- `haku-state` on Forgejo with tokens minted by the GitOps controller
  ([`tf/gitops/haku-state`](../../tf/gitops/haku-state)), which is exactly the credential the
  egress proxy substitutes for Haku's identity. The shape is proven: staging's sandboxes reach
  GitHub's API and HTTPS git as `agentydragon-agent` with a PAT they never hold, and the acceptance
  suite checks it against the proxy's own record rather than the agent's account of it.
- Standing instructions on the session (<../env/runtime/docs/session_protocol.md>): what a long-lived agent is for reaches
  the model on every turn, including a resumed one, without being written into the harness or into
  the first input. They are fixed for the session's life, which is the strongest promise both
  harnesses can keep — Codex accepts an override on resume and silently ignores it.
- The tier model of story 2: Haku is the private, trusted tier; everything it authors inherits
  that.

Missing:

- **A long-lived session as a first-class thing**: a thread that is never archived, survives
  harness compaction and pin refreshes, and is woken by events rather than only by Rai.

## 5. Agentic UI: Haku authors its own affordances

Haku manages a dashboard app Rai interacts with. Some or all interactions wake Haku and let it
act: Rai presses "No, I don't care about this", and Haku dismisses the card and rewrites the
paragraph that led to it. One agent writes the interaction surface it is then driven through.

Standing under it:

- The [notification service](../notification_service/README.md): a UI event
  can later be another source-owned subscription. Events go to a runner-session inbox; a batched automated
  user-message notice tells the agent to retrieve them. UI providers and automatic wake are not v1.
- Haku already owns a deployed UI: it authors the `haku/ui` repository on Forgejo, the image is
  published from it, and Flux applies the workload under the constrained `haku-state` reconciler
  ([`cluster/generated/haku/ui-image-webhook`](../../cluster/cdk8s/haku/ui_image_webhook.md)).
  The page Haku writes is a solved problem; the pipe from the page back to Haku is not.
- Haku-authored workloads keep running under Haku's Kubernetes identity, deployed by Flux from
  `haku-state`, and Haku the agent manipulates them by committing; Agentplane hosts none of it
  and only takes the events the UI posts.

Missing:

- **The event pipe.** Rai clicks; the click reaches `haku-ui`, Haku's own code behind an
  Authentik proxy defined in ducktape; that code decides whether Haku the agent should hear
  about it and posts JSON to an ingress that is Agentplane's code, which batches and rate-limits
  and stores it in Haku's runner-session inbox, with an automated notice delivered through the runner.
  Haku is allowed to write code that gets deployed where it can send messages to Haku; if it built the UI to lie,
  it would be lying to itself. So the UI posts as Haku's Kubernetes identity, the envelope names
  `haku-ui` as the source, and Rai's identity is Authentik's business at the UI's edge, not the
  envelope's. The UI never gets a direct pipe: a provider authenticates the source, and the standalone
  service manages the subscription, inbox, and runner notice. This future provider needs its own
  source/destination access policy; a UI event must not imply permission to wake a stopped harness.
- **Rendering state Haku owns**: the cards and paragraphs are data Haku edits, so "dismiss and
  rewrite" is a write to that state followed by the page re-rendering, not a redeploy.

## What this fixes about the order of work

- Story 1 still lacks a permission-request Action and standing grants as their own product; the
  proxy, the Action Service and approval delivery stand.
- Story 2 has the proxy's per-identity credential sets, the thread store, same-privilege
  delegation and directed peer messaging, and proposes tiers. A judge is an optional later addition.
- Story 3 is story 2 with the orchestrator in the driver's seat and the fleet view on top.
- Story 4 is the long-lived thread and memory-in-git on top of a resuming sandbox and `T1`; story 5
  is the event pipe on top of story 4, Haku's existing UI pipeline, and the approvals delivery
  path.

## Open questions

- Whether a future optional judge is a classifier, a judge agent, or both in series, and what "sensitive"
  means as data classes the judge is told about rather than left to infer.
- How the ingress admits a workload: the Sandbox's own workload SVID, as the egress proxy does, or a
  per-workload secret the deploy pipeline mints; the former needs no new secret.
