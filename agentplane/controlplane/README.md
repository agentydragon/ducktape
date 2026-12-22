# Control plane

Build `//agentplane/controlplane/cmd:control-plane`. The Sessions deployment runs
`/usr/local/bin/control-plane` from `//agentplane/controlplane/cmd:image`, which CI publishes as
`agentplane-control-plane`. Staging and the system tests use the same topology.

[The process](process.go) validates both configurations before opening the shared
listener on `sessions:8080`. It owns the database connection, policy feeds, API
handoff, and shutdown. Both components must be ready. If either fails, the process
cancels and joins its sibling before releasing the shared resources.

- [Sessions](session_dispatcher/) owns durable admission, delivery and wake budgets.
- [Environments](environments/controlplane/) owns inventory, lifecycle and reconciliation.
  Its records live in the `environment_records` schema of the same database.
- [Runtime Gateway](../runtime_gateway/SPEC.md) is a separate deployment built from
  `agentplane/runtime_gateway/`. It connects to the same control plane endpoint as other
  EnvironmentService callers.

The two APIs authenticate the same server identity but retain their own methods
and grants. During a roll, verify both services, watch reconnection and denial of
unauthorized calls. Exercise a hosted turn and a queued wake; verify a single
generation change and debit. Roll back to an image that supports both services
on the shared listener unconditionally and accepts the Runtime Gateway SVID in
`gateway_tls`. Deploy that image before applying the simplified chart.

The [process fixture](environments/testing/serving_fixture/) runs the same
listener, inventory and atomic wake path. Tests supply Sandbox records in place
of Kubernetes reconcilers. A separate inventory peer lets Runtime Gateway tests
exercise stale inventory and reconnection independently of the control plane.
