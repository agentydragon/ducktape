@README.md

The operations CLI is the product: extend its checker with reusable, local proof obligations (one rule per move shape, checked against the actual linked schedule), and add a committed fixture plus a near-miss refusal for each. New work goes to [`approaches/operations/PLAN.md`](approaches/operations/PLAN.md). The ordered-plan route (`lowersplit`, supplied certificates) is legacy: keep its tests green, add no features. Contract: [PLAN.md](PLAN.md).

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

Name a target `corejs_<module>` for `EsmSplit/CoreJS/…`, else `<module>` (snake case). Module names follow file paths
(`rules_lean` and Lake), so moving a file renames its module.

**Module system.** A `lean_library` with `module_system = True` compiles files with header `module`; it imports only
dependencies' public `.olean`, so a proof edit upstream does not rebuild it. A `module` file can import only `module`
files (a non-module file can import either), so convert bottom-up. Recipe: `module`, `public import …`, body in
`@[expose] public section … end`; a `private def` used by an exposed body becomes public. `#eval`/`#guard`/`native_decide`
need `meta import`, which `rules_lean` does not wire yet: keep those files non-module.

## Agentplane worker handoff

Use the repository's canonical public ducktape worker handoff in the root `AGENTS.md` and
`cluster/cdk8s/agentplane/ducktape_pr_instructions.md`. Every split-proof round names an exact
base commit, a unique fork branch, an SSD or reviewed ducktape preset, and a concrete check. Push
the worker branch before reporting it. Split the concrete roadmap by evidence: recipe authoring
and deterministic generation should produce an inspectable authored representation, while
checking and realization should prove that the emitted layout matches it and reject meaningful
mismatches. A worker report includes the commit SHA, dirty state, test labels and BuildBuddy
invocation IDs so the orchestrator can review and combine durable artifacts.
