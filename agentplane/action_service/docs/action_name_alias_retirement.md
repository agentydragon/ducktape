# Reflected Action name alias retirement

Keep the alias-removal change in draft until the drain gate below passes. This change removes the
old annotation and derived snake-case names from admission, policy matching, configuration
normalization and execution. A request still queued under an old Action name cannot finish after the
change, so the rollout must drain those requests first.

## Required rollout order

1. Merge and deploy the canonical-name cutover to every Action Service replica. Verify discovery,
   direct MCP tools, app policy displays and agent guides show the exact RPC method names.
2. Migrate every ActionPolicy, Action Service setting, direct-tool pin, hidden-action entry, script
   and caller to the exact RPC method name. Keep local Actions such as `history/wait_for_turn` at
   their own configured names.
3. Observe Action requests for longer than the maximum retry and queue lifetime of all deployed
   callers. There must be no new RPC-backed request whose stored Action name differs from the method
   suffix in its stored RPC pin.
4. Drain or finish every nonterminal request with a legacy name, and verify no dispatch task still
   references one. This query also catches pre-pin requests in reflected groups, whose migration
   default left `rpc_method` empty. The following read-only query must return zero rows:

   ```sql
   SELECT r.id, r.action_group, r.action_name, r.rpc_method, r.state, e.state AS execution_state
   FROM action_request AS r
   LEFT JOIN action_execution AS e ON e.request_id = r.id
   WHERE (
       (r.rpc_method <> '' AND r.action_name <> split_part(r.rpc_method, '/', 3))
       OR (
         r.rpc_method = ''
         AND r.action_group IN ('environments', 'history', 'sessions', 'threads')
         AND NOT (r.action_group = 'history' AND r.action_name = 'wait_for_turn')
       )
     )
     AND (
       r.state NOT IN ('succeeded', 'failed', 'denied', 'cancelled')
       OR e.state IN ('pending_dispatch', 'dispatching', 'running')
     );
   ```

5. Record the observation window and zero-row result in the rollout change before changing this PR
   from draft or merging it.

Terminal historical receipts may still contain an old Action name. Keep them unchanged and
readable. Frontend renderers and notification formatters must continue mapping those names to the
same presentation until the receipt retention period ends. This gate does not require rewriting
receipt identities or RPC method pins.
