# Console work list

[Capability boundary](README.md#capability-tier) · [Identity work](../../plans/oauth_architecture.md#haku-product-sequence)

## Routine launches

- Decide whether the launcher is shared or Operator-owned before multi-Operator use.
  Decide independently of Google connection ownership.
- Check for a runs API covering all launch paths before adding history (status,
  start, link) or blocking concurrent launches. The [launcher](tools/routine.py)
  returns one session URL. Evaluate the SDK for both listing and launch if
  supported. Preserve the required version header and server-only bearer.
- Consider presets for Gmail scans, CPAP checks and PR triage. Show the full
  per-run text in the [trusted confirmation](docs/containment.md#requestlaunch--fire-the-launch-routine-capability).

## Agent records

- Show client software, granted scopes and reconnect history.
- Add revoke/disable, rename/history and tombstone/reconnect with API, UI and
  audit coverage per operation. Preserve [authority rules](docs/agent_authority.md).

## Browser login · deferred

- F3. Unless [renewal](plans/operator_session_renewal.md) resolves it, let the
  operator initiate sign-in after a background 401. Automatic navigation discards
  unsaved frame state.
- F6. Pair visible sign-out with RP-initiated logout. Local `/auth/logout` alone
  leaves Authentik able to sign the operator straight back in.
