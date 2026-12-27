# Current Agentplane selector fanout

This replays four ordinary source-file edits through the current
[`bazel_ci.py`](../../bazel_ci.py) affected-target and test queries. The
checkout started at `ce81d1d515ca74ff3a946c27aa31631dad35e702` and included the
VM scenario dependency split described below. The replay used the same
`bazel-diff generate-hashes` options and generated-target filtering as CI, and
appended a language-appropriate comment to each representative file so the
file changed without changing behavior. One base hash was reused for all four
candidate hashes. The source files were restored in a `finally` block on the
remote runner; no tests ran.

The counts below are target-graph fanout, not test duration. “Affected targets”
is the count after CI removes source-file labels and manual-tagged rules. The
test counts are the `tests(set(affected))` results before and after the CI
`-live_openai_api,-manual` filters. Manual targets are also excluded from the
affected-target query, as in the current selector.

| Representative edit                                                                   | Affected targets | Selected tests before / after CI tag filters | Agentplane system tests after filters |
| ------------------------------------------------------------------------------------- | ---------------: | -------------------------------------------: | ------------------------------------: |
| App API schema: `agentplane/app/api/app_service.proto`                                |              550 |                                      80 / 79 |                                     9 |
| Shared fixture renderer: `agentplane/system_tests/deployment/render_fixture.py`       |               37 |                                      17 / 16 |                                    16 |
| Responses provider: `agentplane/sampler/providers/responses/responses.go`             |               52 |                                      25 / 25 |                                     6 |
| Guest-only unit file: `agentplane/system_tests/vm/guest/agentplane-workspace.service` |               31 |                                        2 / 2 |                                     2 |

The App schema edit selects these system-test targets after CI filters:

- `//agentplane/system_tests/driver:test_agent`
- `//agentplane/system_tests/driver:test_app_environment`
- `//agentplane/system_tests/driver:test_harness_pair`
- `//agentplane/system_tests/driver:test_scenario`
- `//agentplane/system_tests/scenarios:test_suspend_resume`
- `//agentplane/system_tests/suites:test_pod`
- `//agentplane/system_tests/suites:test_pod_worker`
- `//agentplane/system_tests/suites/mcp:test_actions`
- `//agentplane/system_tests/suites/mcp:test_services`

The shared renderer selects the following 16 system-test targets:

- `//agentplane/system_tests/deployment:test_pki_lifecycle`
- `//agentplane/system_tests/deployment:test_render`
- `//agentplane/system_tests/suites/mcp:test_actions`
- `//agentplane/system_tests/suites/mcp:test_gateway_budget`
- `//agentplane/system_tests/suites/mcp:test_gateway_crash`
- `//agentplane/system_tests/suites/mcp:test_sampler_roll`
- `//agentplane/system_tests/suites/mcp:test_services`
- `//agentplane/system_tests/suites/mcp:test_services_central`
- `//agentplane/system_tests/suites:test_dispatcher`
- `//agentplane/system_tests/suites:test_firecracker`
- `//agentplane/system_tests/suites:test_pod`
- `//agentplane/system_tests/suites:test_pod_platform`
- `//agentplane/system_tests/suites:test_pod_storage`
- `//agentplane/system_tests/suites:test_session_deletion`
- `//agentplane/system_tests/suites:test_vm`
- `//agentplane/system_tests/suites:test_workload_reader_roll`

The Responses provider edit selects six MCP system tests: `test_actions`,
`test_gateway_budget`, `test_gateway_crash`, `test_sampler_roll`,
`test_services`, and `test_services_central`. The guest-only edit selects only
`//agentplane/system_tests/suites:test_vm` and
`//agentplane/system_tests/vm/guest:root_layout_test`.

## Decision

The VM scenario shared its source library with the manual Codex OOM scenario,
which imported the App client for runtime diagnostics. Moving the OOM code into
`vm_sandbox_oom` and extracting certificate checks into the App-independent
`runner_identity` library removes that dependency from the required `test_vm`
suite without losing its runner identity coverage. The App schema replay drops
from 551 to 550 affected targets, from 81/80 to 80/79 selected tests, and from
10 to 9 selected system tests. The removed system-test target is `test_vm`.

The shared renderer still feeds all 16 selected system tests. The Responses
provider selects the six MCP suites that exercise sampler services, while a
guest-only edit stays limited to the required VM test and its root-layout unit
test. Those selected targets retain relevant coverage.

The four-case replay is [BuildBuddy `1d208204`](https://app.buildbuddy.io/invocation/1d208204-726b-44fd-b94e-43dc2c8ddd25),
with the App schema result confirmed in [BuildBuddy `26510c9f`](https://app.buildbuddy.io/invocation/26510c9f-7c7c-4091-96d0-4290ec1b3831).
These runs establish selector fanout only; they do not provide matched
warm/cold execution timings or a full required-gate feedback measurement.
