# TODO

Operations CLI work: [operations PLAN](operations/PLAN.md) and [acceptance tracker](https://github.com/agentydragon/ducktape/issues/20280). Track-specific TODOs: [effects](effects/TODO.md), [translation](translation/PLAN.md).

## Implementation limits that can block a certificate

These bounds come from the implementation, not ECMAScript. Reaching a model bound gives no evidence about how the JavaScript would finish. Keep that outcome distinct from a JavaScript exception or a successful comparison.

- [Function.prototype.apply](EsmSplit/CoreJS/Runtime/ECMAScript/Function/Apply.lean): length above 32,768 stops before the first indexed getter. Meter work as it happens so a getter throwing on index 0 still throws. Distinguish budget exhaustion from unsupported conversion.
- [Startup timers](operations/Operations/Reference.lean): reject millisecond budgets that overflow UInt32 before starting either reference or deployment replay. See [W7](../docs/acceptance_gaps.md#corejs-and-world-fidelity).
- [Proxy property access](EsmSplit/CoreJS/Runtime/Object/Properties.lean): `proxyGetDispatchLimit` and `proxySetDispatchLimit` each allow 32 Proxy dispatches. A longer chain can be valid. Replace the fixed depth with an explicit evaluation budget and test exhaustion separately from exceptions thrown by a trap.
- [Typed array allocation](EsmSplit/CoreJS/Runtime/ECMAScript/TypedArrays/Operations.lean): `allocateLength` reports an unknown result above 1,048,576 elements. Move this memory guard into a configurable host resource budget measured in bytes. Keep the language's invalid-length checks separate.
- [Prefix projection](EsmSplit/CoreJS/PrefixProjection.lean): measure peak memory on long schedules. The old 32-fact cutoff refused valid moves with many live receivers. If storage needs pruning, use the linked cells' last uses and check that unrelated declarations cannot change the verdict.

## Other work

- **Acorn source layout.** Consider an authored Lean Operations YAML spec for a pinned Acorn release that recovers the upstream `acorn/src/` module layout as far as the emitted bundle and checker allow. Record any units that must stay grouped or in the entry. Add a small Node smoke test that imports the emitted entry and compares Acorn's parse output for representative JavaScript with the original package.

- **Deferred async functions and methods.** An async function body whose `await`s are all top-level statements (`await e;`, `x = await e;` for a local `x`, `const x = await e;`) runs to its first `await` and leaves the continuation as a Promise reaction; the continuation does not run yet. Other `await`s, async methods and async arrows with expression bodies stay deferred until the general suspension design. Stack and callable-source inspection need their own later contract.

- **Remaining Rust resolver consumers.** The stock Operations CLI resolves the authored Excalidraw spec directly. Track remaining imported-placement consumers and the Rust deletion gate in the [Operations plan](operations/PLAN.md).

- **Lean formatter and optional linter.** Evaluate [`lean-fmt`](https://github.com/jcreinhold/lean-fmt), pinned to the project's Lean toolchain ([`lean-toolchain`](lean-toolchain); `v4.36.0` has matching releases). As of 2026-11-21, nixpkgs code search finds no package and our pinned nixpkgs lacks `pkgs/by-name/le/lean-fmt/package.nix`; package it through the shared Nix tool environment if still absent. Check idempotence and compile the formatted corpus before adding pre-commit hooks; land the reformat separately from proof changes. Assess lint rules individually. Keep compilation and axiom audits in Bazel/CI. Existing hooks already check trailing whitespace and final newlines.
- **Incomplete remote proof-build logs.** On 2026-11-21, `bbr` exited 1 with its streamed log ending during runner cleanup of the checkout, while [invocation c308531d](https://app.buildbuddy.io/invocation/c308531d-d73d-4f83-9b7b-16dc12991c4b) had completed with Lean errors. BuildBuddy's `GetInvocation` and `GetLog` recovered the diagnostics. A later run also lost its execution-tool websocket; the failing layer is not established. Investigate the execution transport and CLI stream; until then, check authoritative invocation logs before classifying a silent exit as a runner failure.

- **Generator construction.** Calling a generator whose parameters are plain identifiers makes a generator object suspended at its start (`Invocation.suspended`); resuming it stops. Still open: parameters whose binding runs code (defaults, destructuring), which need a concrete parameter prologue beside the opaque body, resumption itself, and async generators.

## Retired Rust pipeline

`devinfra/js/debundle/rust_pipeline/` was deleted after [`c9c6b1c577`](https://github.com/agentydragon/ducktape/tree/c9c6b1c577f658b63314dbe25b40a87259d18fe2/devinfra/js/debundle/rust_pipeline); consider porting to the Lean path. Paths are relative to that tree.

- **Placement search + spec writing.** `modules propose` searched a checked placement for residual units; `modules apply` wrote synthesized selectors back into YAML. `cli/module_proposals.rs`, `cli/module_apply.rs`, `cli/source_unit_apply.rs`, `peel/`.
- **Spec edit commands.** `bindings assign/unassign/rename`, `modules merge/delete/comment`: gated YAML edits carrying selectors and notes. `cli/binding.rs`, `cli/module.rs`, `cli/comment.rs`, `cli/edit_gate.rs`.
- **Spec queries.** `bindings list`, `modules list`, `spec stats`, `describe`, `inspect-source`: members, homes and source by ID. `cli/bindings_commands.rs`, `cli/modules_commands.rs`, `cli/inspection_commands.rs`; `spec_stats` lived in `devinfra/js/debundle/spec/`.
- **Selector authoring.** `synthesize-selectors` (codemod name pins → `source_matches`), `selector-debt` (fragile-selector inventory), `match-selector` (test or explain one selector). `cli/spec_commands.rs`, `cli/selector_explanation.rs`; libraries lived in `devinfra/js/debundle/selectors/{authoring,diagnostics}/`. A port keeps candidates as suggestions: each repair or synthesized selector names its target, evidence and skip reason, passes the shared resolver on the same source and spec before it is written, and is re-resolved if either changed since review.
- **Residual atomic-group inventory.** `atoms`, `--full-report residual_atomic_groups`: what must move together. `cli/inspection_commands.rs`, `peel/plan`. Operations refuses `per_atomic_group` for unclaimed units.
- **Gate diagnosis with suggested cuts.** `gate list/describe/cut/diagnose` over saved reports. `cli/gate.rs`.
- **Spec comment emission.** Rust emitted module, binding and anonymous-statement `comment:` into JS. Confirm whether Operations emits them; it parses module and `claim_statement` comments.
- **Skills.** `debundle_{architect,explain,intake,integrator,lane_worker,mint_names,orchestrator,plan_work,stabilize}`, built on the commands above. `skills/`.

## Lean build and runtime wiring

- **Runtime module granularity.** Revisit whether small builtin families read better as one module, such as `Runtime/ECMAScript/Array.lean` or `Runtime/ECMAScript/Function.lean`. Compare which operations callers import and how a representative edit affects Lean rebuilds before consolidating.

- **Typed frontend conformance tests.** Evaluate moving existing Node.js conformance and differential tests to the typed Lean entry point. Compare typed parser results in memory and use Node.js for reference behavior. Keep ESTree JSON coverage for the supported interchange paths.

- **Test262 conformance coverage.** Use a pinned revision of [Test262](https://github.com/tc39/test262) as an independent oracle for the native JavaScript frontend and, separately, modeled module behavior. Adopt it in pieces: start with a reported parser census, then gate reviewed subsets as support lands. Respect module and strict-mode flags, feature metadata, and parse versus resolution versus runtime negative phases. Report supported passes, expected refusals or unsupported features, and unexpected mismatches separately; turn mismatches into minimal regression cases. Keep the existing Acorn differential and emitted-JavaScript tests. A passing subset does not establish full ECMAScript conformance.

- **Remove the [rules_lean patch](../../../../patches/martianoff_rules_lean_proof_gates.patch) one hunk at a time.** When upstream can pass `--error=hasSorry` to each Lean compile, configure it there and drop the compiler hunk. Drop the audit hunks when upstream can check the transitive axioms of each named declaration (including imported definitions) and reject missing names and empty import-only audits. Verify those cases with the unpatched rules before removing the patch from [MODULE.bazel](../../../../MODULE.bazel). These checks still apply to proofs compiled at build time.
