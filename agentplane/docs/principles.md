# Agentplane design principles

These are the commitments new Agentplane design is checked against. Each states the rule, what it
means in practice, and the question a proposal has to answer. A design that breaks one needs an
explicit reason recorded in its design doc, not a silent exception.

## Composable services, not a platform you sign up for whole

Operators can deploy the capabilities they use. A hosted agent can run with Actions disabled.
An external MCP client can use approvals without deploying an Agentplane runner.

- The Action Service is an MCP aggregator with operator approvals and auto-approval policies. The
  standalone MCP edge exposes it to external products (Claude.ai today) over OAuth, without
  requiring an Environment or runner.
- A runner session reaches Actions only when it asks for one; nothing in the runner requires the
  Action Service to be deployed.
- The egress proxy fronts workloads that are not Agentplane Environments at all (for example the
  public coder's OpenClaw).
- The integration app is a client of the backends, never their dependency
  ([dependency rule](service_boundaries.md)).

Staging deploys these services on Kubernetes. The design must also support a useful installation
with no Kubernetes cluster. A capability that provisions Pods or grants cluster RBAC needs a
target cluster. For other capabilities, name the operation that would require one.

The integration app exists to serve people: one frontend over Actions, Environments, Sessions, Threads and the
rest. Its ideal form is a thin facade in front of N small services that serves that frontend and
owns no backend state. State it holds today is a candidate to move into a dedicated service, not a
pattern to extend.

**Question for a proposal:** can someone who wants only this capability deploy it without the
rest? A new hard dependency between services needs a reason stronger than convenience. Does new
state belong in the app, or in a service the app fronts?

## Separate concepts, mixed and matched; no opaque bundles

Agentplane does not have a monolithic "agent" object that silently decides identity, permissions,
network reach and approvals together. Each concern is its own visible object, and a configuration
is a combination of them:

- identity: an `Identity`, which Environments and Sessions name;
- what may run without a human: `PolicySet`/`PolicyBinding` ([action policies](../action_service/docs/action_policies.md));
- network reach and credentials: `PolicySet`/`PolicyBinding` rules of type `egress` ([egress](../egress/SPEC.md));
- cluster permissions: ordinary RBAC bindings;
- execution environment: `EnvironmentTemplate`; harness and model per session.

A launch preset pre-fills these choices and carries no authority of its own: runtime services
receive the resolved concrete configuration and never see a preset name ([launch presets](../app/docs/launch_presets.md)).

Bundles are welcome as applications on top of this base. Launching a coder agent with hundreds of
preconfigured choices in one click is a feature, and so would be named access levels or profiles.
What the base must not do is make such a bundle the only supported way to configure a session.

**Question for a proposal:** if it introduces a name that stands for several of these at once (a
"profile", "tier" or "role"), is it an application built from the parts, or does the base start
to require it? Can a user still see and change each part separately, and does any authority attach
to the name rather than to the parts?

## Explain overlapping paths

When two paths in the system overview accomplish the same operation, ask why both exist. Identify
their callers, authority and failure semantics. Intentional coexistence needs a concrete reason;
a transitional path needs a migration and removal node in the task DAG. Different transports or
clients can justify separate surfaces, but do not by themselves justify duplicate backend ownership.

**Question for a proposal:** if another path already performs this operation, why should both remain?

## Keep options open; avoid hard-to-reverse choices

Prefer the design that leaves the most choices available later, and be wary of one that is hard
to undo once it lands. A convenient abstraction that bakes a decision into the contract costs
more than it saves when the decision turns out wrong.

For example, an "agent of type X" is only an integration-app preset over the separate parts above.
A one-off session with unusual permissions is therefore just a different combination chosen at
launch. Nobody has to mint a one-off agent type for it, and the backends never learn type names
they would later have to keep honoring.

This is a lesson from Haku Console, Agentplane's predecessor. It bundled its parts into big
concepts too early and became unmaintainable. Agentplane may still, once the use cases are better
understood, decide that a single concept such as "agent" or "trust tier" is the right shape. That
call is deferred as long as possible, and until then bundles live where they are cheapest to pull
out by the roots: as presets in the integration app, not in backend contracts.

**Question for a proposal:** which future options does it close, and how expensive is it to back
out of? If it is hard to reverse, is that cost stated and accepted?

## Keep the information; make dropping it a decision

What crossed a boundary is retained as it crossed, so a later reader can see what actually
happened rather than a summary of it.

The boundary where this matters most is **harness ↔ runner**. Claude Code and Codex are
third-party binaries we do not control, so when one misbehaves the exact frames it sent and
received are the evidence. The runner journals those frames verbatim in both directions, and
derived events cite the native frames they came from ([Runtime session protocol](../env/runtime/docs/session_protocol.md)). A weird
bug's frames can then be pulled straight out of the log and turned into a harness ↔ runner
behavior test ([scripted harness tests](../env/native/README.md)). Any change that trims or
reshapes payloads must keep this boundary verbatim.

Elsewhere:

- The Action Service keeps an append-only event history per request, the policy versions behind
  each Decision, and the upstream `CallToolResult` as returned.
- The LLM ingress forwards provider-native request and response bodies untranslated.
- Projections for display may compact, but only what can be rebuilt from retained evidence.

Preserving is the default; storage is mostly cheap. Dropping data happens only as a deliberate,
design-level decision, such as compacting streamed deltas once a turn completes, never as a side
effect of a convenient schema.

Errors follow the same rule. There is no `except: return "something went wrong"`: a failed Session,
Action or request tells the operator what failed, why, and what is known about its outcome. Show
failure and stale-update details where the operator is working, without requiring a hover or a
log search. Retain enough evidence to inspect the failure after a reload or from another browser.
Distinguish a confirmed refusal from an unknown outcome; do not present an uncertain operation as
safe to retry. A fallback logs its cause when it is genuinely correct
([`STYLE.md`](../../STYLE.md) § Exceptions).

The app user is currently the trusted system operator, not an untrusted tenant. Give that operator
useful diagnostic context, including the failing component and actionable upstream cause when
available. This does not grant the same visibility to workload identities or external clients, or
require exposing credentials and bearer tokens. If a detail cannot cross a boundary, preserve it in
operator-accessible diagnostics and identify the affected component and operation in the user-facing
failure.

**Question for a proposal:** what does it discard or summarize, and who decided that? If it fails,
what will the operator see?

## Components roll and fail independently

Restarting or breaking one service affects only the work that actually needs it right now.

- Each service owns its durable state and recovers from it: the runner reopens its journal on the
  Environment's volume; the Action Service resumes dispatches by lease and marks lost work
  `execution_unknown` rather than guessing ([executor liveness](../action_service/docs/executor_liveness.md)).
- A running agent keeps working while the app, or a service it is not currently calling, restarts.
  When the notification service has crashed, agents saw its errors, noted that it was having
  trouble, and carried on with their work.
- Backend paths are accepted with the integration app unavailable.
- A roll is not an incident (operator, 2026-11-10). Losing reachable process handles, abandoning
  accepted work or requiring an operator to recover a Session when an unrelated server restarts
  mid-operation is a defect, not a cost of deploying. Resume a dropped stream inside the peer's
  retention window when possible; hand off ownership and continue committed work.
- Treat the Session and the user's view of it as the continuity boundary. A brief outage or roll
  should not strand a turn, prevent retained History from catching up, or leave the user unable to
  send the next input. Retain queued input and partial output. If an executor has actually
  disappeared, tell the agent what was lost and let the Session continue when safe; do not present
  unknown work as completed.
- Design orderly handoff and crash recovery separately. On shutdown, stop local admission before
  releasing ownership; fence stale owners so a successor can take over promptly. A crash or
  partition may need lease expiry. Closing a connection does not prove an admitted remote effect
  stopped: preserve its uncertain outcome, and retry only operations whose replay is safe.
- Specify bounded, cancelable retries, retention budgets and what happens to accepted, in-flight and
  unknown work. Exercise the relevant service restart or connection loss through real boundaries,
  including History and a subsequent user input; a mocked retry test alone does not establish
  Session recovery.

**Question for a proposal:** while this component is down or rolling, what else stops? Anything
that does not need it should not. What does a restart in the middle of its longest operation cost
the agent and the user? What happens if the old owner or executor does not return, and how does
the next input get through?

## Strong outer sandbox, free agent inside it

Agents do not hold real credentials. Inside their sandbox they are otherwise unrestricted.

- The sandbox receives placeholders (`agentplane-credential-<name>`); the egress proxy authenticates
  the Pod-bound workload token and substitutes the real credential per request
  ([ADR](../egress/docs/adr_environment_proxy_gateway.md), [workload authentication](workload_authentication.md)). The
  LLM ingress holds the model-provider key.
- Within the sandbox the harness runs without per-command approval: Claude Code's `can_use_tool`
  is answered allow, Codex runs with `approval_policy: never`.
- Agentplane never parses the shell commands an agent runs, and never maintains allowlists of
  "safe" binaries or flags. Such semi-permeable filters are brittle and give a false sense of
  containment. The boundary is the Pod today, with KubeVirt VMs as the stronger option; control is
  at what leaves it: egress policy, Actions, RBAC.

The sandbox also protects the agent from itself. Claude Code and Codex assume the agent runs
commands on the same machine as the harness; they do not split into "harness in one Pod, commands
in another". So the harness and the agent's work share a sandbox, and the agent should be free to
run memory-hungry work without being able to kill its own harness by accident. Constraints that
keep the harness alive (resource partitioning inside a VM, for example) serve that freedom; they
are not command policing.

**Question for a proposal:** does it put a real secret where agent code can read it, or does it
try to police what happens inside the sandbox instead of at its boundary?

## Agent-facing affordances are scriptable APIs

What Agentplane offers an agent is an API the agent can call from its own shell and programs: it
can query a subfield, pipe results through `jq`, loop, and write scripts against it, instead of
spending a model turn per tool call. This is the Agentplane-level counterpart of harness modes
that let an agent script MCP tools from code.

- Agents script egress rules, Actions, and policies through the egress proxy using documented schemas.
  Notification workload operations use the gRPC-backed `agentplane notifications` CLI; the App also
  exposes its generated browser facade ([`platform_instructions.j2`](../session_instructions/platform_instructions.j2)).
- Kubernetes access is the agent's own `kubectl`, not a wrapper tool.
- MCP is an additional surface, not the only one: the Action Service also serves its operations as
  MCP tools over OAuth.

**Question for a proposal:** can an agent drive this from a script, with a documented schema?

## Any MCP-capable product, no lock-in

Agentplane's approvals and auto-approvals work for any LLM product that can talk to an MCP server,
whoever makes it. The standalone MCP edge uses standard MCP with OAuth discovery and dynamic client
registration; an external Connection gets the same policies and operator review as a workload in an
Environment.

For agents Agentplane hosts itself, the runner drives native harnesses (Claude Code and Codex)
through their own protocols, and model calls go through LiteLLM, so a harness is not tied to its
vendor's models.

**Question for a proposal:** does it work only for one vendor's client, harness or private
protocol? If so, is that confined to an adapter rather than the contract?
