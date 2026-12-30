# OpenClaw 2026.8.1 state recovery

Four successive failures kept Public Coder down ~5 h after #5369. The Haku
spike needed only the agent migration (6 s). Public Coder is now
[parked](../../../cluster/parked/public-coder-agent/README.md#paused).
These Jobs capture the September 2026 recovery. **Adapt before use**.

## Runbook for another instance

1. Preserve a restorable copy of the state. Keep the Deployment at zero
   and confirm the gateway stays absent throughout migration. Manual Flux
   suspension can be reverted by the parent Kustomization.
2. Adapt both Jobs to the target release, image, pull Secrets, namespace,
   PVC, mounts, trust material and placement. They pin different historical
   GHCR images. Check exported migration symbols against the target bundle.
3. For an outdated agent DB, run [maintenance](maintenance-job.yaml) with
   one lease per database. Check `user_version` before and after. On
   Public Coder both moved from 1 to 19. Let startup finish transcript directives.
4. For legacy `sessions.json`, run [doctor](doctor-job.yaml). Check UID 1000
   can write the PVC root. The Job changes ownership of that directory only,
   then runs `doctor --fix --yes` with **`OPENCLAW_NIX_MODE=0`**. Empty falls
   back to 1 under the wrapper and blocks writes.
   - For ambiguous legacy `agents/main/` rows, set
     `agents.defaults.sessionStore.agentId` to the verified live owner in the
     migration config. Here `coder` was temporary. Check both stores migrated
     before reverting. Never delete a store to bypass preflight. ~259 KB of
     ambiguous rows blocked files holding 357 sessions (~24 MB).
5. Resume the Deployment. [Verify HTTP readiness](../../AGENTS.md#verifying-a-rollout),
   inspect doctor warnings and test the authenticated UI.

## Failure signatures

- **“Stop active agents” / exit 1.** `autoMigrateLegacyState` gated
  `migrateLegacyMediaPersistence` on doctor mode but ran
  `migrateHistoricalTranscriptDirectives` without the required schema or
  maintenance authority. `withAgentDatabaseMaintenanceLease` around
  `migrateOpenClawAgentDatabaseForMaintenance` supplied it. Synchronous work
  can starve the heartbeat past its 60 s TTL. Public Coder’s 24 h override
  (`OPENCLAW_AGENT_DB_MAINTENANCE_LEASE_MS=86400000`) addressed measured HDD
  stalls. Keep defaults elsewhere unless measurements justify a change.
- **`workboard` missing chunks.** A partial `dist-runtime/extensions/`
  lacked shared modules. Verify the built `dist-runtime -> dist` symlink.
- **`Legacy session store requires migration`.** Only doctor ran
  `repairSessionFiles`. Unresolved owner can defer the migration.
  `EPERM … fchmod` before that step implicated a root-owned restored PVC root
  even with mode 777.
- **WebSocket 1008, pairing required after `phase=auth_validated`.**
  The retired `gateway.controlUi.dangerouslyDisableDeviceAuth` was ignored.
  [Public Coder](https://github.com/agentydragon/ducktape/blob/rendered/cluster/parked/public-coder-agent/app/app.k8s.yaml)
  uses `gateway.auth.trustedProxy.deviceAutoApprove.enabled` (#5514).

[Outstanding decisions](../../../cluster/parked/public-coder-agent/TODO.md)
