# Session broker retirement: staging, 2026-12-19

At 22:59 UTC, read-only queries found no pending or executable `orchestration_v1` work
and no PolicySet granting a legacy broker Session operation. Keep the receipts. In
particular, the one `execution_unknown` submit is [terminal](../internal/store/models.go):
its effect is uncertain and must not be replayed.

## Recheck before retirement

In the actions database, inspect all states, including launches whose saved arguments
might still request a legacy grant. At the snapshot, the 1,319 submits comprised
1,317 successes, one failure and one unknown outcome. The 24 launches naming old
grants were successful (22) or cancelled (2). All other operations were terminal too.

```sql
SELECT action_name, state, count(*),
       count(*) FILTER (WHERE (arguments->'launcher_grants')::text ~
         '"(create_session|submit_input|interrupt_turn|change_model|change_reasoning_effort|get_session|list_sessions|read_turns|wait_for_turn)"')
         AS legacy_launches
FROM action_request WHERE action_group = 'orchestration_v1'
GROUP BY action_name, state;
```

Check the policy catalogue through [PolicyService watches](../../policy/SPEC.md#policy-resource-watches)
with an authorized reader. [Migration 41](../../policy/internal/identitystore/migrations/00041_drop_policy_json.sql)
removed the JSON column. The December snapshot found one set naming the group, one referring
binding and no legacy Session grants.

- Inspect `WatchPolicySets` through `caught_up`, including unbound sets. Inspect the group and
  operation together. Operation names recur in unrelated groups.
- Consume `WatchPolicyBindings` with `every_binding`. Match
  [ordered set references](../../policy/SPEC.md#reference-resolution) by UID. Refresh both views
  if they change during the check. The streams do not provide an atomic cross-kind snapshot.

Inventory [staged tools](../../../cluster/cdk8s/agentplane/staging.py), direct clients, launcher
grants and [Dispatcher](../../../cluster/cdk8s/agentplane/control_plane_workload.py) and
[History roles](../../../cluster/cdk8s/agentplane/history_service.py). Preserve receipts,
required inbox grants and roles used by replacement Actions.

## Rollout and rollback

Staging discovery offers launch and preset listing only. New launch grants are
`send_message`, `session_read`, `session_control` and `session_create`. Session commands
use the [Sessions group](../session_dispatcher/contract/inputs.go). The two active
Actions replicas (e4da850), previous image (fc7ee78) and oldest retained ReplicaSet
image (b33a8c3) share the same broker input contract. Each needs the staging
`hidden_actions: [submit_input]` setting to prevent new broker submissions.

Deploy a binary that accepts that setting without offering the retired operation.
Keep the setting through the old replicas' rollback window. If it has been removed,
restore it **before** rolling back Actions. Check discovery and the launch grant enum
again. Never translate a Sandbox approval into access to all Sessions of an Identity.
