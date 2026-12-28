# Conversation synchronization acceptance: remaining gates

Checked against `devel` on 2026-10-15. This file tracks only remaining acceptance work;
component contracts and implementation details belong in
[Session view synchronization](../docs/session_view_sync.md) and
[Session sync requirements](../docs/session_sync_requirements.md). The accepted D6
browser-cache growth is a deferred desire, not an open gate.

## Open gates

- **Server memory bound:** the latest saved update-heavy probe,
  [invocation 51f6033b](https://app.buildbuddy.io/invocation/51f6033b-b25a-41ad-a2c6-1c7281b0d2e2),
  saw process RSS grow from 315,904 to 332,232 KiB while cgroup use grew
  536,506,368 bytes and file cache grew from 56.3 to 561.6 MB. This finite probe
  does not establish a container-wide bound, post-compaction behavior or a
  long-running bound.
- **Open and reload cost:** the bytes and time to a usable tail on a phone, for a
  fresh open and a reload from a stale cache, are unmeasured on staging. The
  [budget sizes](../docs/session_view_sync.md#reads) are estimates from fold rows.
