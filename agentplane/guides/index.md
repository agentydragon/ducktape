# Agentplane guides

Run `agentplane guide` or call `docs__GetGuide()` to read this index. Pass any path below unchanged,
for example `agentplane guide /egress/credentials.md` or `docs__GetGuide(path="/egress/credentials.md")`.
Live APIs describe current operations, permissions and deployment settings.

- `/platform.md` — operating guidance and permissions.
  - `/platform/rpc_troubleshooting.md` — diagnose missing RPC routes and authentication failures.
- `/code_mode/reference.md` — cell controls, media, timers, storage limits, and process execution.
- `/actions/index.md` — discover Actions and check policy.
  - `/actions/action_lifecycle.md` — submit and follow an Action.
  - `/actions/recovery.md` — recover a submitted Action after a timeout or lost reply.
  - `/actions/session_delegation.md` — delegate work and read Session history.
  - `/actions/kubernetes.md` — check Kubernetes access.
  - `/actions/grants.md` — request a temporary PolicySet grant.
- `/egress/index.md` — network access.
  - `/egress/credentials.md` — present credentials and diagnose refusals.
- `/notifications/index.md` — subscriptions and inboxes.
  - `/notifications/subscriptions.md` — follow Actions and manage subscriptions.
  - `/notifications/inbox_handling.md` — handle notices, including Thread edits, and acknowledge inbox entries.
  - `/notifications/github.md` — follow GitHub activity.
  - `/notifications/messages.md` — preferred for assignments and replies with existing workers when inbox access allows.
