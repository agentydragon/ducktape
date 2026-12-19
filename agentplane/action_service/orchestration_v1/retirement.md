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

In the policy database, screen whole sets conservatively, including unbound sets.
One set mentioned the group, with one referring binding. Neither the set nor any
other set mentioning the group matched a legacy Session operation. Inspect any
positive match before proceeding: unrelated rules can use the same operation names.

```sql
WITH sets AS (
  SELECT name, uid, object::text ~
    '"(create_session|submit_input|interrupt_turn|change_model|change_reasoning_effort|get_session|list_sessions|read_turns|wait_for_turn)"'
    AS legacy
  FROM policy_object WHERE kind = 'PolicySet' AND object::text LIKE '%orchestration_v1%'
), refs AS (
  SELECT name, json_array_elements(object->'spec'->'policySetRefs')->>'name' AS ref
  FROM policy_object WHERE kind = 'PolicyBinding'
)
SELECT legacy, count(DISTINCT sets.uid), count(DISTINCT refs.name)
FROM sets LEFT JOIN refs ON sets.name = refs.ref GROUP BY legacy;
```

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
