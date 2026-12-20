# Control Plane

Build `//agentplane/controlplane/cmd:control-plane`. The deployment still consumes
`//agentplane/session_dispatcher:image`. Its entrypoint is `/usr/local/bin/control-plane`.

- [Process wiring](process.go) owns startup, migrations and coordinated shutdown.
  The [Dispatcher component](../session_dispatcher/component/) configures the listener and admission.
- [Session Dispatcher](../session_dispatcher/) owns durable admission and delivery.
- [Environments](../environments/controlplane/) owns inventory, reconciliation and lifecycle.
  Runtime Gateway remains a separate process.

## Listener rollout

1. Deploy the combined server everywhere before switching callers. Verify both services on
   `sessions:8080` with the session-dispatcher server identity. Check inventory startup,
   Dispatcher readiness and method denial for callers without a grant.
2. Roll clients that support the shared endpoint. Switch the address and expected server
   identity together. Keep caller identities and per-method grants intact.
3. Check long-lived watches and lifecycle calls after reconnect. Keep the compatibility
   listener on 8082 available for client rollback until all callers have moved.
   Check existing Sandbox relays separately: processes that read routing settings
   only at startup need to drain or restart before the old endpoint disappears.
4. Replace `environment_service.rpc` with `shared_listener_only: true` in the embedded
   configuration. Retire its probe, Service port and server certificate together.
   To roll clients back after that point, restore the compatibility listener first.
