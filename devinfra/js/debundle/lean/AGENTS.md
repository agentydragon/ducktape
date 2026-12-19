@README.md

Use the [Operations plan](operations/PLAN.md#current-priorities) for dependencies
and [SPEC.md](SPEC.md) for the contract. Check reusable proof obligations
on the actual linked schedule. Pair each rule with a fixture and a nearby
unsafe control.

When changing a rule or assumption, refactoring the checker, or reporting
a counterexample or failed proof, update [operations/ALGORITHM.md](operations/ALGORITHM.md#design-updates) in the
same PR. Follow the [verification roadmap](operations/VERIFICATION_ROADMAP.md#recheck-after-a-change)
to record the affected proof, caller and evidence.

For a JavaScript regression, identify the underlying [ECMAScript operation](README.md#modeling-an-ecmascript-algorithm)
and the other callers that share its law. Use the spec's vocabulary. Keep
realm setup separate from evaluation. Justify any object-specific rule by
its spec or host contract and test the boundary where it stops applying.

## Testing debundle

Follow the [debundler testing policy](../AGENTS.md#testing). For a checker regression,
run the relevant checker or emitter on a minimal fixture and assert the behavior or refusal.
Do not add parser modes to extract fixtures from pinned applications.

## Lean proof output

Do not commit `#print axioms` commands in split-proof Lean sources. Lean emits each
result as an info message whenever Bazel compiles that module, which pollutes routine
build output. When an axiom restriction is worth enforcing, use `lean_proof_test`
targets in `BUILD.bazel` with `modules` and `required_theorems` instead of printing
axioms; the test fails when declarations depend on disallowed axioms.

## Lean targets

One `lean_library` per module in `BUILD.bazel`, `deps` = owners of the modules it imports. `rules_lean` compiles
a multi-module library in `srcs` order and feeds each compile every earlier module, so grouping serializes independent
modules: splitting cut one edit's critical path 502 s → 144 s (#20549). Group only what cannot stand alone (e.g. a
generated source). Missing deps fail the compile; extra deps only delay scheduling.

A Lean warning fails the compile (`rules_lean`'s `warnings_as_errors` defaults to `True` via
`patches/martianoff_rules_lean_warnings_as_errors.patch`). Fix the warning; set `warnings_as_errors = False` on
a target only with a comment saying why.

Name a target `corejs_<module>` for `EsmSplit/CoreJS/…`, else `<module>` (snake case). Under `CoreJS/Runtime/`,
include the API path, e.g. `corejs_runtime_ecmascript_array_slice` and `corejs_runtime_web_window_premises`. Module names follow file paths
(`rules_lean` and Lake), so moving a file renames its module.

**Module system.** Use the Lean module system for every module, with `module` in the source and
`module_system = True` on its `lean_library`. Ordinary imports use dependencies' public `.olean`, so a proof edit
upstream does not rebuild it. Migrate imports bottom-up: a `module` file can import only other `module` files.
Choose `public import` for exported dependencies and use `@[expose] public section … end` when clients need
definition bodies. A private definition used by an exposed body must be made accessible. For `#eval`, `#guard`,
or `native_decide` that executes imported code, add `meta import` and put the imported target in `meta_deps`.
Use `public_meta_deps` for `public meta import` when downstream modules also need the code. If a dependency
also has a separate `public import`, keep that edge in `deps`. Fix missing build-rule support rather than
introducing legacy modules. Keep the axiom audits and runtime behavior intact.

## Agentplane worker handoff

Use the repository's canonical public ducktape worker handoff in the root `AGENTS.md` and
`cluster/cdk8s/agentplane/ducktape_pr_instructions.md`. Every split-proof round names an exact
base commit, a unique fork branch, an SSD or reviewed ducktape preset, and a concrete check. Push
the worker branch before reporting it. Split the concrete roadmap by evidence: recipe authoring
and deterministic generation should produce an inspectable authored representation, while
checking and realization should prove that the emitted layout matches it and reject meaningful
mismatches. A worker report includes the commit SHA, dirty state, test labels and BuildBuddy
invocation IDs so the orchestrator can review and combine durable artifacts.
