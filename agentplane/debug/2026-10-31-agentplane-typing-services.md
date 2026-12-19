# Agentplane typing audit: services and shared code

Source audit of `agentplane/**` outside the runtime/UI paths in the [dispatch](2026-10-31-typing-audit-dispatch.md). Pinned sha and verification scope are there. No runtime proof.

Preserve external JSON strings, protobuf wire values, SQL text, Kubernetes CRD JSON, provider payloads and unknown numeric enum values. Introduce types inside Go; convert at protocol or storage boundaries.

## Findings

### DEV-S03: history folding dispatches on oneof field-name strings

**Priority:** P2 · **Confidence:** High

`history_service/internal/threadfold/fold.go:43-52` reflects over the protobuf descriptor (`oneofName`, `observationName`) and returns the set oneof field as a string. `Touched` (`fold.go:61-106`) and `folder.fold` (`fold.go:479` onward) switch on those strings; so does the controls switch at `fold.go:434-470`. `folder.admit` (`fold.go:383`) already uses a typed `command.GetOperation().(type)` switch.

**Fix:** use `event.GetObservation().(type)` switches for dispatch. Derive a persisted name only where a name is stored. Keep unknown-oneof handling.

**Check:** existing fold and `Touched` tests unchanged: same touched keys, fold results, unknown-event behavior.

### DEV-S08: Kubernetes UIDs in Sandbox status are plain strings

**Priority:** P3 · **Confidence:** Medium-high

`sandboxes/api/types.go` stores `RunnerCredential.PodUID`/`LastVMIUID` (lines 98-100), `RuntimeAssignment.IncarnationUID` (162), `Incarnation.UID` (72) and `WorkspaceBinding`/`StateBinding.UID` (251, 263) as `string`. `environments/internal/controller/controller.go` converts `types.UID` to string and back at its comparisons (e.g. `:138`, `:349`, `:555`, `:688`, `:802`); `controller.go:285,363` compare `string(pod.UID)` with the runtime-reported UID.

**Fix:** keep `types.UID` in the CRD API models and controller records; convert only at annotation, SQL, protobuf and other string-only boundaries. Keep JSON names. No UID format constraint: Kubernetes UIDs are opaque.

**Check:** regenerate CRD schemas; each field stays `type: string` with the same optionality; deepcopy compiles; stale Pod/VMI/PVC UID comparisons still covered.

## Accepted boundary uses

- `action_service/internal/admission/catalog` validates external JSON against a reflected schema before decoding; strings at that boundary are correct.
- `action_service/internal/admission/policies` evaluates dynamic MCP tool arguments; unknown keys/types stay unapproved.
- PolicySet rule `map[string]any` values preserve arbitrary future rule fields; do not close the schema.
- History native Claude/Codex record maps and selective decoding in `history_service/internal/storage` preserve provider payloads, explicit nulls and numeric details.
- Pass-through JSON payloads (protobuf `Struct` status, protobuf JSON views, SQL driver `any`, settings/config maps, Kubernetes unstructured objects) drive no business decision on dynamic Go types.
- `notification_service` and Action Service storage codecs map protobuf enums to documented DB/legacy spellings and validate unknown values. Do not replace them with enum `.String()` without a migration.
- `mcp_edge` enum parsing and CLI state/event mapping reject unknown values.
