# Control plane

Build `//agentplane/controlplane/cmd:control-plane`. The Sessions deployment runs
`/usr/local/bin/control-plane` from `//agentplane/controlplane/cmd:image`, which CI publishes as
`agentplane-control-plane`. Staging and the system tests use the same topology.

[The process](process.go) validates both configurations before opening the shared
listener on `controlplane:8080`. It owns the database connection, policy feeds, API
handoff, and shutdown. Both components must be ready. If either fails, the process
cancels and joins its sibling before releasing the shared resources.

- [Sessions](session_dispatcher/) owns durable admission, delivery and wake budgets.
- [Environments](environments/controlplane/) owns inventory, lifecycle and reconciliation.
  Its records live in the `environment_records` schema of the same database.
- [Runtime Gateway](../runtime_gateway/SPEC.md) is a separate deployment built from
  `agentplane/runtime_gateway/`. It connects to the same control plane endpoint as other
  EnvironmentService callers.

The shared listener presents `spiffe://agentplane/session-dispatcher`. Each API retains its own methods and grants. Dispatcher uses the [local Environment API](session_dispatcher/component/server.go) for inventory and automatic wake. [Schema ownership and upgrades](session_dispatcher/README.md#schema-changes).

## Rollout with active Sessions

Rehearse mixed versions in isolation, then use dedicated [staging canaries](../../cluster/k8s/agentplane-staging/README.md#sessions-and-environments-rollout-checks) before widening traffic. Check both APIs, stale-caller denial, watch resynchronization and [Environment owner takeover](environments/README.md#reconciliation-and-handoff). Keep existing client trust and grants during overlap. Add narrow successor grants before moving traffic. Drain issued writes and re-read actual resources before handing off ownership.

- Run a native turn on a shared host, a central turn after a long command and a queued send to a suspended Environment with automatic wake. Check the next input and mailbox delivery after the switch.
- Compare command IDs, receipts, journal cursors, queue order, process handles, workload UIDs, Runtime boots and Volume pins. Require one generation advance, one debit and one delivery for the wake. Check pending handoffs during database rehearsals. See the [debit rollback test](environments/internal/recordstore/writes_integration_test.go) and [Dispatcher scenario](../system_tests/scenarios/dispatcher.py).
- Stop on unknown receipts, duplicate effects, stalled delivery, lost output, stale routes or unexpected replacement. Inspect receipts before another send. Stop assigning new calls before draining an endpoint. Keep a compatible replica serving pinned streams until idle. Never force a switch by restarting a workload, quiescing a host or replaying an uncertain command.
- Record checkpoints, owner and rollback evidence at each switch. Roll back only to a compatible shared-listener build with both APIs, the Runtime Gateway SVID in `gateway_tls`, scoped writers and per-Environment ownership. Retain Environment migrations 18 and 19. A pre-handoff binary can ignore row ownership.

The [process fixture](environments/testing/serving_fixture/) runs the same
listener, inventory and atomic wake path. Tests supply Environment records in place
of Kubernetes reconcilers. A separate inventory peer lets Runtime Gateway tests
exercise stale inventory and reconnection independently of the control plane.
