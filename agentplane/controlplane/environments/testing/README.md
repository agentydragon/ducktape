# EnvironmentService test fixtures

## Python processes

[`run_environment_service`](environment_service_process.py) starts the [production listener](../internal/serving/)
in a [child process](serving_fixture/) against a supplied Kubernetes API server. Tests drive Sandbox state in
place of the leader-only reconcilers. Use the [k3s stack](../../../system_tests/deployment/README.md) for the
Controller manager and deployment wiring.

- Supply a [Policy Controller](../../../policy/testing/policy_controller_process.py) with an Environments
  database. Replicas share its Sandbox and template records. [`SandboxRecords`](sandbox_records.py) writes the row
  and its change notification in one transaction.
- Set `caller_uri` for the primary client. The server presents the Sandbox Controller SVID.
  [Reserve an endpoint](environment_service_endpoint.py) when the Policy Controller needs the peer address
  before startup. The endpoint supplies its own CA. `restart(while_stopped=…)` retains the listener and credentials.
- The Runtime proxy defaults on and connects to Sandboxes with its own SVID. Grant Controller and Executor
  operations separately. `wait_for_runner` probes `list_sessions` through this peer.
  [`run_dispatcher_with_environment`](../../session_dispatcher/testing/dispatcher_process.py) starts the Session
  Dispatcher on a separate listener alongside it.
- The fixture's Sandbox Controller never asks a Runtime to quiesce, so a stop seals nothing and goes on at once.
  The exception is a connected Runtime the test is already quiescing: the stop waits until it reports `QUIESCED`.
  The controller then replaces that Runtime's Pod, but it records the seal only from a live connection. Stop the
  process after the successor Pod appears ([`replace_runner_pod`](sandboxcluster/kubernetes.py)).
- Use one [`EnvironmentInventory`](environment_inventory.py) per `WatchEnvironments` stream. It collects the
  snapshot before publishing an inventory and checks UIDs on removals. Start fresh after reconnecting.

## Go clients

Inside Environments, [`testscheme.New(t)`](testscheme/testscheme.go) registers Kubernetes built-ins, KubeVirt,
Sandbox, policy and WorkloadCredential types. The [visibility rule](testscheme/BUILD.bazel) limits this helper
to Environments tests. Registration lets a client handle Go objects even when the API server
does not serve the corresponding resources.

[`servicetest`](servicetest/) serves production handlers over TLS. Wrap the test run in
[`RunTests`](servicetest/records.go) from `TestMain` and use `NewRecords(t)` for a private PostgreSQL clone.
Both clients resolve Identities through the supplied PolicyService.

- [`Launcher`](servicetest/launcher.go) grants Actions inventory reads and launch. It also connects PolicyService
  to the same inventory for Sandbox checks.
- [`Sessions`](servicetest/sessions.go) grants the Dispatcher inventory reads and wake execution.
  `wakeServiceCallers` selects whose automatic wake requests Environments accepts.

For stopped Sandboxes without a Kubernetes API server, [`inventory.Start`](inventory/) serves PostgreSQL-backed
inventory to Actions with an empty client for Pod and ServiceAccount lookups.
