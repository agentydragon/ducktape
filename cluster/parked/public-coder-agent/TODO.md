# Public Coder follow-ups

## On [resumption](README.md#resuming)

- Choose a system agent in [config](../../cdk8s/public_coder/config.py).
  Consider Matrix-bound `coder` for `agents.defaults.systemAgent.agentId`.
  Verify dreaming cron reconciles and heartbeats run. Unset ownership in
  multi-agent mode produced minute-by-minute “Agent-less cron job has no
  resolvable owner” and “no ambient heartbeat owner” warnings.
- Test widgets and MCP app frames under trusted proxy auth. Route the
  sandbox listener (gateway port + 1) or set `mcp.apps.sandboxOrigin`.
- On manual restore, verify state root ownership before
  [migration](../../../openclaw/debug/2026_8_1_recovery/README.md).
  Run an offline integrity check before trusting restored databases.
- Recheck [heap retention](../../../openclaw/debug/2026_09_session_store_copy_leak.md)
  and [state I/O](../../../openclaw/debug/2026_09_state_db_io.md) on the revived
  release and storage class.

## Upstream

Reproduce the 2026.8.1 transcript migration ordering failure against a current
release before filing. Include the doctor-only prerequisite, missing lease
and Nix write guard from the [failure signatures](../../../openclaw/debug/2026_8_1_recovery/README.md#failure-signatures).
