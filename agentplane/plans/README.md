# Agentplane plans

The [task DAG](task_dag.md) owns status, prerequisites and release decisions. Start with the [operator’s priorities](task_dag.md#priorities-2026-12-31). Keep [deferred work](task_freezer.md) separate and follow [DAG maintenance](../docs/task_dag_maintenance.md). Use [user stories](user_stories.md) for product direction and [component docs](../docs/) for implemented contracts.

## Control plane and execution

- [Architecture](architecture_overview.md) and [service and storage boundaries](service_and_storage_boundaries.md) — decide which capabilities need a common authority and which can run alone.
- [Control plane interfaces](control_plane_components.md) and [Kubernetes decoupling](kubernetes_decoupling.md) — backend contracts and cluster-free workflows. See [current routing](../controlplane/README.md) and [rollout checks](../controlplane/README.md#rollout-with-active-sessions).
- [Runtime call routing](../controlplane/environments/runtimeproxy/SPEC.md#destination-and-deadline) — route HarnessHost, Executor and EnvironmentRuntime calls by an annotated request field.
- [Session and Environment model](session_environment_model.md) — attachments, placement and [record granularity](task_dag.md#environment_record_granularity--reconsider-the-environment-records-granularity). [Session lifecycle](session_lifecycle.md) covers restart, subscriptions, archive and deletion.
- [VM gates](kubevirt_environments.md) and [block storage](vm_block_storage.md) — retain the legacy VM hold. [VM design](../controlplane/environments/docs/vm_environments.md).
- [Runner delivery and harness identity](../docs/runner_delivery_and_harness_design.md), [native interfaces](native_harness_interfaces.md) and [remote tools](sampling_outside_environments.md) — decide where to translate harness calls and how to recover across disconnects. [Codex placement decision](../docs/design.md#central-upstream-codex-app-server-rejected) · [Claude evidence](../debug/claude_execution_placement.md).

## Identity, access and networking

- [Identity ownership](identity_ownership.md) and [Kubernetes accounts](identity_and_kubernetes_accounts.md) — binding, lifetime and teardown under the [Identities ADR](../docs/adr_identities.md).
- [Permissions](permissions.md), [Environment operations](environment_rules.md) and [Session command authority](session_send_authority.md) — grant targets, revocation, inbox sends and outcome visibility.
- [Auto-approval judges](auto_approval_judge.md) — candidate, not decided: a judge between deterministic Action grants and the operator, prior art and cost.
- [Information labels](information_labels.md) — candidate, not decided: labels on data, sticky marks on Identities, conflicts, model rules and declassification.
- [Gaffer contribution](gaffer_private_push.md) — CI and merge policy, dedicated App and rollout. [Current grants](../egress/README.md#staging-contributors).
- [Egress gateway](../egress/plans/gateway.md) — inference cutover, spend authority, routing and policy enforcement.
- [Credential destinations](../egress/plans/credential_transport.md) and [relay rename](egress_relay_rename.md) — scheme and port proposal, deferred rollout.
- [Connect facades](grpc_http_facade.md) — Session opening, browser errors and attribution.

## Communication and notifications

- [Authored Thread trial](thread_spike.md) — compare explicit messages with diagnostic History. [CLI evidence](../debug/authored_conversation/README.md) and [prior art](../debug/authored_conversation/prior_art.md).
- [Cross-agent authorization](multiagent_communication.md), [scoped Session reads](scoped_session_reads.md) and [History tags](environment_tags.md) — reconsider Environment-based proposals for independent Sessions. Broader transcript access remains on hold.
- [Delegation workflows](session_delegation_workflows.md) — instruction composition, budgets and provisioning beyond [current tools](../action_service/session_delegation/README.md).
- [Persistent agents and scheduled wake](persistent_agents.md) — deferred Flux declarations, Identity, placement and subscriptions.
- [Reliable wake, watch lifetime and filtering](notification_wake_and_filtering.md) — move to agent-controlled notifications (direction 2027-01-02, mechanism open); inputs, the January 1 inbox flood and prior art.
- [Input metadata](notification_presentation.md), [subscription authorization](task_dag.md#subscription-authorization-before-broader-sources) and [missed GitHub updates](task_dag.md#github_mergeability_freshness--obtain-a-current-result-after-base-only-changes). [Observer behavior](../github_observer/README.md).

## Sampler and History

- [Sampler workflow gaps](../sampler/plans/codex_parity.md), [Anthropic follow-ups](../sampler/plans/anthropic.md), [incremental provider input](../sampler/plans/incremental_input.md) and [background compaction](../sampler/plans/background_compaction.md).
- [Session view budgets](session_view_budgets/README.md) — History rendering on mobile and folded tool calls.
- [Journal retention](sampler_journal_retention.md) — ownership, replay and recovery gates. Local deletion remains on hold.
- [Storage representations](storage_representations.md) and [event layouts](event_compaction_policy.md) — retained bytes, WAL and body sharing. [Staging measurements](../debug/storage/README.md).
- [JSON persistence](json_persistence.md) — caller text, webhook replay and the deferred no-fact marker. [Migration census](migration_census.md).
