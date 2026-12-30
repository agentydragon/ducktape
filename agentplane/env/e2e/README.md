# Environment end-to-end tests

This package exercises complete Environment environment topologies with real pinned Linux harnesses,
container process boundaries, and VM supervision. Production contracts live with their owners:
[Environment Runtime](../runtime/SPEC.md) and
[Execution Service](../runtime/execution/SPEC.md); protocol references are
[Runtime control](../runtime/docs/control.md), [Session protocol](../runtime/docs/session_protocol.md)
and [Codex executor integration](../runtime/execution/docs/codex_executor.md). Test helpers live in
[`testing/`](testing/), and this package defaults to test-only in Bazel.

## Tests

Process-supervision acceptance coverage (PID 1 and Execution companion containers, the VM systemd
fixture and VM scenarios) is described in
[supervision](../runtime/supervision/docs/supervision.md#acceptance-coverage).

### Native subagents

Both launches enable native delegation: Codex multi-agent tools and Claude's `Agent`,
`SendMessage`, and `TaskOutput`. Children remain native harness conversations, not additional
Agentplane Sessions. Discovery, attachment, independent child controls, and child transcript UI
are not provided.

All received native frames remain in the Session's raw event history. Normalized transcript and
turn state belong only to the root conversation: Codex notifications are scoped by root thread ID;
Claude child-attributed frames and task lifecycle notices are raw-only. Control requests and RPC
responses still receive normal handling, without child output acknowledging pending root inputs.
Root delegation calls and results remain visible, including Codex child-state summaries.

Codex v2 `subAgentActivity` maps to an existing tool item. Its successful result means the reported
activity was observed (including an interruption), not that the child succeeded. The result retains
the native activity kind and child identity; unrecognized future activity kinds remain raw-only.

`test_subagents.py` drives both real harnesses with mock model responses, checking background-child
isolation while the parent is idle (Claude) or active (Codex), with only one Agentplane Session.

### Test infrastructure

Use the [`driver` fixture](testing/fixtures.py) to exercise a Session through the real Go Runner.
[Turn tests](test_turns.py) run one script against both pinned harnesses. The `endpoint` fixture
selects the local model server and `model` adapts it to the [shared scripting API](../../testing/scripted_model.py).
[`launches.py`](testing/launches.py) builds the [launch configuration](testing/config.py) with that
endpoint. [Model configuration](testing/model_config.py) is a separate scripted service.

Control and Events take different paths.

- [`RunnerDriver`](testing/driver.py) sends commands through a [direct client](testing/gateway.py)
  of the Runner’s control listener. These commands bypass the Environments proxy.
- The [Runner subprocess](testing/process.py) pushes its journal to the
  [Go History Service](../../history_service/testing/go_service.py) backed by PostgreSQL.
  The [local CONNECT proxy](testing/history_ingress.py) forwards only the configured ingress
  address and leaves TLS end to end. `SessionFollow` reads Events through the History reader.
  A create acknowledgement can precede the first push, so it waits for the Session to appear.
  Use [Event assertions](testing/events.py) on the resulting stream.

For [restart tests](test_restart.py), [`start_runner`](testing/process_fixtures.py) launches each
generation in a PID 1 container on the same state directory. When recovery depends on a durable
Claude turn, [wait for the native transcript](testing/claude_transcript.py) before killing the process.
[Failed-call evidence](testing/failure_journal.py) is collected before teardown. Register
`pytest_runtest_makereport` alongside the `runner` fixture as in [conftest.py](conftest.py).
[PID 1 diagnostics](testing/pid1_diagnostics.py) also capture waits during fixture setup.

### Tests through Environments

Use [`runtime_fixtures.py`](../../testing/runtime_fixtures.py) when the proxy is part of the contract,
as in the [App](../../app/bridge_test_cases.py) and [Dispatcher](../../controlplane/session_dispatcher/test_gateway_continuity.py)
tests. [`run_runtime_with_history`](testing/runtime_with_history.py) waits for the Runner through
Environments. A second History replica trusts the Environments CA for Runtime ingress. Both
replicas use the same database. The [native contract fixtures](../../testing/native_service_fixtures.py)
provide a separate `start_runtime` for PID 1 tests.

The [production image](../images/image.nix) uses nixpkgs harnesses. Its header describes the
live checks needed after a harness bump. These pinned-binary tests do not run that image.

Durability unit tests live beside the code in [`env/runtime/`](../runtime) (`journal/`, `ingress/`,
`supervision/` and the Session process tests); none are physical power-loss tests.
