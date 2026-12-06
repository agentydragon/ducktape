# TODO

Operations CLI work: [operations PLAN](operations/PLAN.md) and [acceptance tracker](https://github.com/agentydragon/ducktape/issues/20280). Track-specific TODOs: [ordered-plan](x/ordered_plan/TODO.md), [effects](effects/TODO.md), [translation](translation/PLAN.md).

- **Deferred async functions and methods.** Revisit hoisting, captured bindings, calls and promise outcomes after the basic CoreJS splitter handles useful synchronous regions. Stack and callable-source inspection need their own later contract.

- **Production resolver-to-Lean handoff.** The [historical editor replay](integration/excalidraw/README.md#browser-deployment-replay) used Rust's resolved placement, as does the [single-input corpus adapter](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md#1-use-rust-selector-resolution-in-the-corpus-adapter). Inventory which Rust checks are useful extraction diagnostics and which Lean establishes for the emitted graph. Keep the Rust verifier until the [production acceptance contract](SPEC.md#acceptance) is met.

- **Lean formatter and optional linter.** Evaluate [`lean-fmt`](https://github.com/jcreinhold/lean-fmt), pinned to the project's Lean toolchain (`v4.35.0` has a matching release). As of 2026-11-21, nixpkgs code search finds no package and our pinned nixpkgs lacks `pkgs/by-name/le/lean-fmt/package.nix`; package it through the shared Nix tool environment if still absent. Check idempotence and compile the formatted corpus before adding pre-commit hooks; land the reformat separately from proof changes. Assess lint rules individually. Keep compilation and axiom audits in Bazel/CI. Existing hooks already check trailing whitespace and final newlines.
- **Incomplete remote proof-build logs.** On 2026-11-21, `bbr` exited 1 with its streamed log ending during runner cleanup of the checkout, while [invocation c308531d](https://app.buildbuddy.io/invocation/c308531d-d73d-4f83-9b7b-16dc12991c4b) had completed with Lean errors. BuildBuddy's `GetInvocation` and `GetLog` recovered the diagnostics. A later run also lost its execution-tool websocket; the failing layer is not established. Investigate the execution transport and CLI stream; until then, check authoritative invocation logs before classifying a silent exit as a runner failure.

- **Generator construction.** The current constructor does not promise generator or async-generator suspension and iteration. Define the desired supported cases and their behavior before adding construction rules; keep reached generator behavior unknown or refused.

## Lean build and runtime wiring

- **Typed frontend conformance tests.** Evaluate moving existing Node.js conformance and differential tests to the typed Lean entry point. Compare typed parser results in memory and use Node.js for reference behavior. Keep ESTree JSON coverage for the supported interchange paths.

- **Test262 conformance coverage.** Use a pinned revision of [Test262](https://github.com/tc39/test262) as an independent oracle for the native JavaScript frontend and, separately, modeled module behavior. Adopt it in pieces: start with a reported parser census, then gate reviewed subsets as support lands. Respect module and strict-mode flags, feature metadata, and parse versus resolution versus runtime negative phases. Report supported passes, expected refusals or unsupported features, and unexpected mismatches separately; turn mismatches into minimal regression cases. Keep the existing Acorn differential and emitted-JavaScript tests. A passing subset does not establish full ECMAScript conformance.

- **Remove the [rules_lean patch](../../../../patches/martianoff_rules_lean_proof_gates.patch) one hunk at a time.** When upstream can pass `--error=hasSorry` to each Lean compile, configure it there and drop the compiler hunk. Drop the audit hunks when upstream can check the transitive axioms of each named declaration (including imported definitions) and reject missing names and empty import-only audits. Verify those cases with the unpatched rules before removing the patch from [MODULE.bazel](../../../../MODULE.bazel). These checks still apply to proofs compiled at build time.

## Cryptographic dependency integration

- **Revisit the maintained SHA-256 package after Lean core module-data wiring is covered.** In
  `pure-algebra/lean4-hash` commit
  [`ab7eda4`](https://github.com/pure-algebra/lean4-hash/tree/ab7eda433f0390fde7aa240189761540c9744c79),
  the `Fast` SHA implementation compiled under our Lean 4.36.0 Bazel toolchain, but adding its
  formal `Api`/`Bridge` failed with `missing data file for module Init.Data.List.ToArrayImpl`.
  `Hash/Sha256/Bridge.lean` uses `import all Init.Data.Vector.Basic` and
  `import all Init.Data.Array.*`; the failed probe was
  `//devinfra/js/debundle/lean/native_js:sha256_upstream_probe_test` (BuildBuddy invocation
  `82d62c15-a92c-4311-8f56-058c879a192e`). Trace how `rules_lean` supplies Lean-core module data
  for these imports, add focused coverage, then retry the upstream bridge before replacing the
  local exact-byte implementation. Until then, keep its independent CAVP known-answer tests.
