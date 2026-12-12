# Code structure: remaining work

Start with the [layout](../README.md#layout) and [proof glossary](../docs/proof_glossary.md). These follow-ups from #22250 can land independently of the schedule proofs.

## Small changes first

1. **Clarify the schedule entry points.** [Operations.Schedule](../operations/Operations/Schedule.lean) calls `checkLinkedSchedules` with existing links. [`checkStructuralSchedule`](../EsmSplit/CoreJS/LinkedPivotCertificate.lean) takes programs instead. Document which work each caller can reuse. Keep the [refusal codes](../EsmSplit/CoreJS/StructuralRefusal.lean) stable: [Operations](../operations/host_profile_test.mjs) and [Excalidraw](../integration/excalidraw/icon_exception_order_test.mjs) assert their strings.
2. **Distinguish checks from certificates.** [`bindingCertificate`](../EsmSplit/CoreJS/BindingCertificate.lean) checks a statement’s footprint and returns a Boolean. Reserve “certificate” in new APIs for evidence supplied to a verifier. Rename existing helpers only alongside work on their callers.
3. **Check reduction requirements before optimizing.** Trace the kernel comments in [Fast](../EsmSplit/Fast.lean) and [ModulePath](../EsmSplit/ModulePath.lean) to concrete proof users, including `decide +kernel`. Keep the rationale where a proof depends on reduction.
4. **Check consumers before moving experiments.** [NativeJs](../native_js/README.md) parses JavaScript for Operations. The [Node tools](../frontend/README.md) support comparisons and translation experiments. Check Lean imports, Bazel reverse dependencies, scripts and fixtures before moving a tool under `x/`. A tool outside the CLI can still be a test oracle.

## Defer broad renames

The module path `Operations.*` and declaration namespace `EsmSplit.Approaches.Operations` differ. Aligning them, regrouping `CoreJS.LinkedBehavior` under a schedule directory or dropping the `EsmSplit/` prefix would touch many proofs. Revisit only when a specific dependency or naming conflict warrants it. Keep graph input ([LinkedInput](../EsmSplit/CoreJS/LinkedInput.lean)) distinct from schedule equivalence ([LinkedBehavior](../EsmSplit/CoreJS/LinkedBehavior.lean)).

For a necessary move, change one module and its callers together. Update imports, Bazel labels, [Lake roots](../lakefile.toml) and links. Compare `lean_proof_test` modules and required theorems before and after the rename, then run the affected tests and axiom audits. Keep proof changes separate.
