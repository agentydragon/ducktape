# Agentplane typing audit: runtime and UI

Source audit of `agentplane/{env,x,native,proto,system_tests,testing}/` and `agentplane/app/frontend/` per the [dispatch](2026-10-31-typing-audit-dispatch.md). Pinned sha and verification scope are there. No runtime proof.

## Findings

### DEV-R01: supervision mode is a string through the Go runtime

**Priority:** P2 · **Confidence:** High

`env/config.proto:187` declares `string supervision` constrained by buf to `pid1`/`systemd`. Go copies it into strings: `env/configuration/configuration.go:179,343`, `env/configuration/resolved.go:35`, `env/runtime/internal/coordinator/runtime.go:58`. The runtime re-validates and branches on literals at `coordinator/runtime.go:185-191` and `coordinator/close.go:187`.

**Fix:** a Go `SupervisionMode` type with `pid1`/`systemd` constants, decoded and validated once at the config boundary and carried through `Resolved` and `coordinator.Config`. Keep the proto spelling and the pid1/systemd launcher invariants.

**Check:** valid and unknown modes at decode; pid1-with-launcher and systemd-without-launcher rejections.

### DEV-R02: executor placement and implementation are untyped strings

**Priority:** P3 · **Confidence:** Medium-high

`env/runtime/execution/backend/server.go` defines string constants `ImplementationNative` (29) and `PlacementDirect`/`PlacementSystemd` (77) but `Config.Placement`/`Implementation` are plain `string` (checked at `server.go:139`; copied through `env/runtime/execution/service/config.go:27-28,64`, `service.go:67`). `Owner` in the same package is already a named type.

**Fix:** named `Placement` and `Implementation` types like `Owner`; `ResolveImplementation` and `Validate` keep rejecting unknown values.

**Check:** one valid config per value; unknown value; invalid field combinations.

### DEV-R04: process-domain generation is a UUID carried as a string

**Priority:** P3 · **Confidence:** High

The companion mints `uuid.NewString()` (`env/runtime/execution/companion/main.go:135,426`) into `companionStatus.Generation string` (`main.go:176`). The wire fields are `string generation` (`env/runtime/execution/companion/control/control.proto:19,38,42`). Consumers only check non-empty and compare strings: `main.go:81,236`, `env/runtime/execution/backend/server.go:455-467,504-517`.

**Fix:** parse to `uuid.UUID` where the proto string is decoded and use `uuid.UUID` internally (`*uuid.UUID`/zero value for the initial absent prior generation), so malformed values fail at the boundary. Keep the proto field `string`.

**Check:** valid, malformed and missing generation; first start with no prior generation; stale generation keeps waiting for fence evidence.

### DEV-R05: `SignalProcessRequest.signal` is a free string that only accepts `interrupt`

**Priority:** P2 · **Confidence:** High

`env/runtime/execution/executor.proto:156` declares `string signal`. Producers pass the literal `"interrupt"` (`sampler/internal/executor/processes.go:236`, carried by `sampler/internal/executor/transport/operations.go:343`). The adapter rejects anything else (`env/runtime/execution/adapter/methods.go:106`) and forwards the string to native `process/signal` (`methods.go:112`, `adapter/protocol.go:112`).

**Fix:** an enum at the Agentplane boundary, mapped to the upstream `"interrupt"` string in the adapter. Do not change field 5 in place (string to enum changes the wire type); add a new enum field or RPC with a deliberate transition, or regenerate all callers together if peers upgrade atomically. Reject unspecified/unknown values; never map them to interrupt.

**Check:** `interrupt` maps to exactly `"interrupt"`; unspecified and unknown values reject before native dispatch; generated Go and Python clients.

## Accepted boundary uses

- `environmentruntimetransport.SecurityMode` rejects unknown values.
- The Codex adapter keeps unknown item JSON as raw evidence (including integers above 2^53); keep that fallback.
- Claude native blocks use a discriminated union with an unknown-block fallback; tool-input dictionaries stay open for provider schemas.
- Provider requests/results, boundary payloads, native frames and archived observations are open. `BoundaryRecord.boundary/direction` and `ExecutionProgress.kind/phase` in `proto/event.proto` label recorded data with differing producer vocabularies; narrowing them risks losing future variants. Executor `process/read` stream names come from the upstream JSON-RPC protocol.
- System test Kubernetes dictionaries model Kubernetes API objects, not Agentplane state.
- Keep command submission/refusal/unconfirmed delivery, executor completed/rejected/unknown outcome, durable intent result and model continuation as separate vocabularies; an uncertain effect is never safe to replay.
- Frontend turn labelling returns `unrecognised` for newer generated enum names; egress `decisionOutcome` returns `unknown` for unrecognized outcomes (`app/frontend/egress/decision_groups.ts`).
