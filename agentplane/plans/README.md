# Agentplane plans

Agentplane is running on staging. Implemented contracts live beside the app, runner, egress proxy,
Action Service, LLM ingress, acceptance suite, and durable evidence under [`../docs/`](../docs/).
This directory contains current design gates, genuinely deferred decisions, and north-star context;
the [task DAG](task_dag.md) is authoritative for status and dependencies.
[Maintenance conventions](../docs/task_dag_maintenance.md) distinguish dispatchable phases,
operator decisions and proportional acceptance from the [low-priority freezer](task_freezer.md).

For the control plane, see [current routing](service_and_storage_boundaries.md#which-deployment-routes-a-session),
[remaining work](task_dag.md#control-plane-migration) and the [handoff history](control_plane_rollout.md).

Start with the [operator’s current interests and release decisions](task_dag.md#operator-interests-2026-11-22).
The operator listed the directions without ranking them.

## Open plans and gates

- [Policy Actions](policy_actions.md) — agent requests for user-approved policy administration
  and temporary access through PolicyService.

- [Control plane rollout](control_plane_rollout.md) — current deployment split, lifecycle
  handoff and management consolidation. See [component boundaries](control_plane_components.md).

- [Central Anthropic follow-ups](../sampler/plans/anthropic.md) — deferred BuildBuddy
  credentials, dynamic tools and optional Langfuse export
- [Background compaction](../sampler/plans/background_compaction.md) — summarize a prefix
  while the sampler continues to append turns
- [Incremental provider input](../sampler/plans/incremental_input.md) — send only new items
  like Codex: Responses over HTTP for stored routes, WebSocket for the subscription route, and
  Anthropic message threads
- [Central sampler workflow gaps](../sampler/plans/codex_parity.md) — concrete reliability
  regressions and remaining delegation usability/exposure, followed by Codex feature candidates
- [Service and storage boundary review](service_and_storage_boundaries.md) — which records need
  a common authority, which capabilities can run alone, and where a process boundary earns its cost
- [Architecture overview](architecture_overview.md) — the whole-system directions for where
  Agentplane's objects and data live, the operator's workflows through each, what Agentplane borrows
  from Kubernetes, and the current per-kind storage map; the store axis is settled kind by kind
- [Decoupling from Kubernetes](kubernetes_decoupling.md) — what ties Agentplane to Kubernetes, which
  tests need it, and four composable options (API-server-only test tier, seams behind service APIs,
  environments without Kubernetes, moving the record store). A useful cluster-free workflow is
  required. Sandbox records have been database rows since 2026-12-05; their granularity is
  [`ENVIRONMENT_RECORD_GRANULARITY`](task_dag.md#environment_record_granularity--reconsider-the-environment-records-granularity).
- [Identity ownership](identity_ownership.md) — how Sessions and Sandboxes bind to an Identity, where
  its record lives, when it may be deleted, and the agent teardown order; the PostgreSQL store and
  Crossplane declaration path are implemented, while binding and teardown questions remain open
- [History tags and History's Sandbox records](sandbox_tags.md) — older Sandbox-scoped History
  proposal; inbox tags ship, but grouping ownership, grants and lifetimes need review for independent
  Sessions before this is treated as an approved prerequisite
- [Thread sync](thread_sync/README.md) — what is still open on the deployed Electric design (pending-command paging, body compaction, measurement), and the seams and candidates for a second implementation
- [Task DAG](task_dag.md) — remaining work and proposed priorities, including unranked future
  harness-capability candidates, deployed acceptance, UI/history, and native recovery
- [Authored conversation CLI experiment evidence](../debug/authored_conversation/README.md) — our own loop with
  Qwen through LiteLLM, a shared thread operated through tools, and bounded comparative win
  conditions; the eventual history architecture remains open
- [Thread spike](thread_spike.md) — proposed standalone messenger with Identity participants,
  an Actions facade and optional Session delivery; scoped, not released
- [Thread prior art](thread_prior_art.md) — how other agent systems, and this project's coordinator
  chat, route an agent's speech through explicit message tools; for the Thread spike
- [Sampling outside Sandboxes](sampling_outside_sandboxes.md) — research on running Codex's agent loop in the
  control plane with only exec servers in Sandboxes: what Codex already routes to an environment, code mode,
  where AGENTS.md comes from, what it would enable and cost, and why Claude stays put; central upstream Codex was rejected, Claude remains open
- [Native harness interfaces](native_harness_interfaces.md) — what the Runtime translates between
  Claude/Codex and the neutral Commands and Events, who reads each form, and native pass-through
  versus Runtime translation with where a shared commands layer would live; Runtime translation
  stays by default, no migration planned
- [Agentplane permissions](permissions.md) — UID references, Session and Environment targets,
  authorization and migration of existing grants
- [Identities, workload authentication and Kubernetes accounts](identity_and_kubernetes_accounts.md) —
  open identity-lifetime, grouping and account questions; the decided model is the
  [Identities ADR](../docs/adr_identities.md)
- [Agent pushes to gaffer-private](gaffer_private_push.md) — repo-scoped GitHub App token via
  egress, rulesets limiting pushes to `agent/**`; the proxy's Git handlers exist, and the
  operator's App, rulesets, workflow audit and cutover remain
- [Remaining `environment` rule operations](environment_rules.md) — `read`, `suspend` and `delete`
  grants, Session creation without an environment, and the positions on #15436
- [Cross-agent communication and authorization](multiagent_communication.md) — broader
  cross-principal transcript reads, archive policy and Session grouping; Sandbox-scoped examples do
  not settle the independent Session contract
- [Caller-privilege Session delegation](session_delegation_workflows.md) — natural-agent usability,
  instruction composition, budgets and deferred environment provisioning; the shipped tools are
  documented in [Session delegation](../action_service/session_delegation/README.md)
- [Persistent agents and scheduled wake](persistent_agents.md) — declaring a managed agent
  (instructions, execution Identity, placement, subscriptions, notice cadence) as a Flux CR applied
  by a new reconciler; declaration path decided, remaining design unscheduled, nothing released
- [Generated HTTP facades](grpc_http_facade.md) — remaining app contracts, Session-opening
  follow-ups, browser error codes, attribution, and direct browser access as a later option
- [Egress relay rename](egress_relay_rename.md) — deferred rollout for the relay binary,
  image, settings and template names
- [JSON persistence](json_persistence.md) — the remaining JSONB columns and the payload work left in
  GitHub notifications and the App
- [Event storage in PostgreSQL](event_compaction_policy.md) — candidate layouts and profiles for
  retained journal values, feeding `JOURNAL_STORAGE_DESIGN`
- [Storage representations and compression](storage_representations.md) — active historical HTTP
  body migration and WAL investigation, alongside broader content ownership, deduplication,
  compression and metadata design
- [Sampler journal retention](sampler_journal_retention.md) — proposed ownership transfer for
  exported events, with replay and recovery gates before local reclamation
- [Scoped Session reads](scoped_session_reads.md) — held broader cross-principal read policy
- [KubeVirt execution environments](kubevirt_environments.md) — the live gates for VM Sandboxes that no
  DAG node names; the design is [VM Sandboxes](../docs/vm_sandboxes.md)
- [Remaining VM storage work](vm_block_storage.md) — the retained legacy VM's operator hold and the
  deferred move of Pod and VM state to block storage
- [User stories](user_stories.md) — north-star product context, not an implementation queue
- [Input metadata](notification_presentation.md) — a sequenced follow-up to command admission
- Notification follow-ups: [subscription authorization](task_dag.md#subscription-authorization-before-broader-sources)
  and [missed-update reliability](task_dag.md#github_mergeability_freshness--obtain-a-current-result-after-base-only-changes).
  Current behavior belongs in the [service docs](../github_observer/README.md).

## Other active design and rollout notes

- [Runner delivery and harness identity](../docs/runner_delivery_and_harness_design.md) — approved
  Session addressing and lifecycle direction, current delivery boundaries, and open send-authority,
  store and harness-identity decisions
- [Session and Environment model](session_environment_model.md) — selected placement baseline and
  open zero-environment Session, attachment, authority and lifetime decisions
- [Session lifecycle](session_lifecycle.md) — today's Session states, stopped Sessions that can or
  cannot restart, and what stopping does to subscriptions, archive, Crossplane declarations and
  Sandbox deletion
- [Session command authority](session_send_authority.md) — outcome visibility, service revocation,
  central Sessions and post-deletion inbox sends
- [Credential destination transport](../egress/plans/credential_transport.md) — historical source
  inventory and a still-unselected scheme/port restriction proposal; desired config is not live
  traffic evidence
