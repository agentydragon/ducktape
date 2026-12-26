@README.md

# Debundler Implementation Constraints

## Real bundles

Follow the [current workflow](README.md#getting-started): use
`--equivalence-only` and exercise the emitted entry. On refusal, isolate
the blocker instead of counting a preview as success. Name a host promise only
for something the bundle cannot decide, or record the missing proof it stands
in for in `TODO.md`.
Keep existing startup checks as separate coverage.

## Spec authoring

- Follow the [feature workflow](docs/feature_workflow.md). Prioritize the
  requested behavior, use semantic selectors independent of generated names,
  and record timings for authoring, grouped checks, retries and publication.

- When delegating spec work, use the [round brief and integration checks](docs/feature_workflow.md#run-a-recovery-round-with-several-authors).
  Assign an operation and its likely owners. Allow edits to existing owners.
  Keep selectors independently testable without giving each one a file.
  Review the combined tree and account for provisional helpers every round.

- Use `debundle --repl ENTRY.js` for adaptive selector edits when each next
  proposal depends on the previous verdict. A REPL session pins the entry and
  transitive dependency graph; restart it after any graph change. When all
  proposals are known in advance, use `--trial-batch` instead. Neither kind of
  provisional trial publishes files or counts as a completed recovery. Run the
  full `--equivalence-only` command with an output directory and exercise the
  emitted entry before crediting the result.

- Invest in tools and side-output analyses that make spec authoring cheap.
- Record encountered tooling friction in this project's `TODO.md` or `debug/`
  and commit it: confusing or insufficient output, unproductive investigation
  paths, and missing guidance. Fix small issues directly; preserve larger
  follow-ups with the observed behavior and a concrete next action.
- Treat each spec as the exact contract for one configured input program
  (<SPEC.md> § Input and spec scope). Do not add cross-version reasoning,
  multi-spec comparison, or automatic promotion or migration commands. For a new
  upstream snapshot, follow the task table in <README.md>: inspect that source,
  apply only justified selector edits, check the exact source/spec pair with
  Debundle, and report remaining mismatches.
- Heuristics produce diagnostics and candidate sets only; the spec author decides.
- When a new bundle shape exposes a missing capability, extend the debundler,
  reproducing the failure minimally first. When debundle tooling blocks a task,
  follow <docs/bug_reproductions.md> before working around it. Keep private source
  out of public bug reports and fixtures.

## Parallel workers

Dispatch with the Agent tool's `isolation: "worktree"`. On signs of missed isolation
(another agent's files in your diff, vanished work, foreign branch files in
`git status`), bail and re-dispatch isolated; don't recover from contamination. The
orchestrator keeps the main worktree and never disturbs in-flight worker trees.

**Signing (web sessions)**: `/tmp/code-sign` (`gpg.ssh.program`) works only with cwd
`/home/user/ducktape`; in a worktree it fails `status 400: missing source`. Ratified
narrow exception: ephemeral worker worktrees commit `--no-gpg-sign` and push unsigned
(squash/merge signs on `devel`); the orchestrator in the canonical path signs
normally.

## Selector resolution

Read <docs/selector_resolution.md> before touching
[`selector/`](selector) or [`checker/Ownership/`](checker/Ownership/).
§ Rejected: tree matching as solver constraints and § Rejected: joint assignment
are measured dead ends — reopen only with a new measurement.

## Testing

- Use either a complete, unchanged entry workload or a minimal, standalone synthetic
  fixture in every test, including `manual` targets. Never test a package subgraph in
  isolation or extract, copy, transcribe or inline package code as a fixture.
- Whole libraries and apps are rungs on the [E2E complexity ladder](integration/library_splits/COMPLEXITY_LADDER.md).
  Follow the [library standard](integration/library_splits/COMPLEXITY_LADDER.md#library-standard):
  one minified workload per library, hand-authored YAML in Git with compact structural
  selectors, and a layout that follows the upstream JS or TS module tree.
  Run the real workload, require a genuine split, load the emitted entry and exercise a small
  public behavior (parse a snippet, draw a rectangle without browser errors). Keep recovery
  counts and placement inventories in separate diagnostic reports. A different valid layout should pass.
- Give every bug or missing feature exposed by a rung its own unit test with a
  minimal, package-independent fixture. Keep the ladder for E2E tests and evaluations. Test
  rejection of an unsafe move in its own fixture through the actual checker, with a safe
  control where useful. Never mine a library for a convenient expression or mutate its
  output to test an individual rule.
- For synthetic Debundle regressions, keep a shared source and its
  handwritten specs in `cli/fixtures/<group>_<case>/`.
  Use `entry.mjs`, `js-files.txt`, `config.yaml` and `modules/<owner>.yaml`.
  Vary the config or flags on that source for nearby successes and refusals.
  Keep intentionally invalid parser inputs as `.mjs.txt` or `.js.txt`.
- Use [runSpec](cli/cli_fixture.mjs) in `cli/tests/corpus/corpus_<group>_test.mjs`.
  Each call gets a fresh output path. Check the relevant behavior with
  `importOutput()`, inspect placements with `ast(relative)`, or require a
  specific refusal with `expected: 1` and an assertion on the verdict.
  For `expected: 2` check exactly which requests survived. Keep tests for
  internal proof invariants in Lean.
- Keep source inspection, private framework state, unit numbers, exact diagnostics and startup
  trace replay out of smoke assertions. Use traces for diagnosis. Label placement previews
  explicitly; running one successfully does not establish certified publication.
- Observe synthetic effects through local state or generic host interactions.
  Add host semantics only for a demonstrated need (e.g. the unchanged ladder or
  Kanban), never for incidental fixture APIs such as console logging.
- Delete checks with no independent correctness claim. Avoid hashes of entire parser dumps:
  test the relevant syntax on a small input. An input digest can guard a workload whose
  move requests rely on a particular release.
- Remove orphaned production helpers with their callers.
- Synthetic fixtures use neutral descriptive names (`factory`, `lazyLoader`) or
  simple placeholders (`a`, `b`, `foo`, `bar`). Never carry arbitrary minified
  identifiers from the source being reproduced into a fixture.

## Spec

- Spec layout: <docs/spec_editing.md>.
- Owned JSON gets no compatibility envelopes (`kind`, `schema_version`, stage lists)
  without a real external consumer. Specs carry inputs and author decisions
  only; analysis provenance (`evidence`, `confidence`, `export_shape`) goes in docs
  or diagnostic side outputs.
- **Deviation** from STYLE.md (every field needs a reader): spec `note:` fields are a
  ratified exemption: authoring notes for humans, not read by tools.

## Enum names

All Debundle-owned enum identifiers in specs, CLI values, and serialized
reports use `snake_case`. Do not maintain per-variant aliases. Human explanations and
external JavaScript module specifiers may use their natural syntax; convert at
the boundary. Update downstream consumers when changing enum names.

## Checker and proofs

Read [the algorithm](cli/ALGORITHM.md) before changing the checker and the
[plan](plans/checker_steps.md) before extending it. [SPEC.md](cli/SPEC.md) holds the contract.
No rule may look at the form of a statement: extend the summary interpreter
instead. Pair each new fact with a fixture and a nearby unsafe control.

When the algorithm, a refusal or an assumption changes, update
[cli/ALGORITHM.md](cli/ALGORITHM.md) in the same PR. When a step of the plan lands,
remove it from [plans/checker_steps.md](plans/checker_steps.md).

For a JavaScript regression, identify the underlying [ECMAScript operation](docs/modeling.md#modeling-an-ecmascript-algorithm)
and the other callers that share its law. Use the spec's vocabulary. Keep
realm setup separate from evaluation. Justify any object-specific rule by
its spec or host contract and test the boundary where it stops applying.

## Testing debundle

For a checker regression,
run the relevant checker or emitter on a minimal fixture and assert the behavior or refusal.
Do not add parser modes to extract fixtures from pinned applications.

## Lean proof output

Do not commit `#print axioms` commands in split-proof Lean sources. Lean emits each
result as an info message whenever Bazel compiles that module, which pollutes routine
build output. When an axiom restriction is worth enforcing, use `lean_proof_test`
targets in `BUILD.bazel` with `modules` and `required_theorems` instead of printing
axioms; the test fails when declarations depend on disallowed axioms.

## Directory layout

- Each Bazel package is `snake_case`. Lean directories and files below it are `CamelCase`. Don't repeat the package
  name inside it: `checker/Graph/Plan.lean` is module `Checker.Graph.Plan` through `import_prefix`. Keep acronyms upper case (`ESTree`, `CoreJS`).
- Plans go in `plans/` and investigations in `debug/`, both at the top of this project. Subdirectories have none.
- A new top-level directory gets a row in the [README layout](README.md#layout).

## Lean targets

One `lean_library` per module in `BUILD.bazel`, `deps` = owners of the modules it imports. `rules_lean` compiles
a multi-module library in `srcs` order and feeds each compile every earlier module, so grouping serializes independent
modules: splitting cut one edit's critical path 502 s → 144 s (#20549). Group only what cannot stand alone (e.g. a
generated source). Missing deps fail the compile; extra deps only delay scheduling.

Put the owner of a module imported only with a plain `import` in `private_deps`, and owners of `public import`s in
`deps`. Lean never opens a dependency's private imports, so a changed private dependency rebuilds your importers only if
it changes your own public `.olean`. Prefer a private import when only proofs need the module. A public import listed in
`private_deps` fails importers' compiles; a private import left in `deps` compiles but rebuilds them needlessly.

Name a target after its path in the package, in snake case: `corejs/Runtime/ECMAScript/Array/Slice.lean` is
`corejs:runtime_ecmascript_array_slice`. A module's name is its target's `import_prefix` plus the file's path in the
package, so that file is module `CoreJS.Runtime.ECMAScript.Array.Slice` and moving a file renames its module. Give every
Lean target in a package the same prefix.

Put a module's tests in `FooTest.lean` beside `Foo.lean`. Don't put `Foo.lean` beside a directory `Foo/`: name it
`Foo/Basic.lean`, whose target is still `foo`.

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
