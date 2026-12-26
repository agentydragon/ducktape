# Durable SSH-backed processes

[Deferred · SSHDURABLE](../../agentplane/plans/task_freezer.md#sshdurable--durable-ssh-backed-processes).
Resume when a process must outlive [one-shot SSH](../README.md).

## Host adapter

- Deploy root-owned `agentplane-execd` on `rugged` and `wyrm2` via NixOS/Ansible.
  Use system transient units so no user lingering is required.
- Run `agentplane-execctl` over SSH as the configured target user. Pass structured
  stdio requests to a local Unix socket. Derive caller, `User=` and `Group=`
  from kernel peer credentials. Test rejection of requested users, UIDs, PIDs,
  arbitrary units/properties, forwarding, PTYs and unbounded journal queries.
- Scope all operations to that caller and a unit derived from a server-issued
  Execution ID. Keep Action schemas in code. The Action Service owns approvals,
  control rights, durable state, leases and reconciliation.

## Acceptance tests

- `start(execution_id, command, timeout_seconds)` returns a durable Execution.
  The unit survives disconnect. Reject duplicate starts without rerunning.
- After an uncertain start, record `execution_unknown`. Reconcile via
  `status(execution_id)` on the same unit, even across executor or daemon
  restarts. Never replay start or depend on a persisted PID.
- `read_output(execution_id, cursor, max_bytes)` resumes bounded journal
  reads from that unit alone.
- `signal(execution_id, signal)` reaches the unit cgroup including children
  (`KillMode=control-group`). Test SIGINT and denial across users.
  `terminate(execution_id)` applies reviewed termination and cleanup.

Defer stdin streaming and PTYs until these checks pass.
