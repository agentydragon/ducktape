# Splitting a bundle into ES modules, with a Lean proof

Give the splitter a deployment manifest. The manifest names the source chunks, the placement request, and the certificate. The placement says where each source unit belongs. The certificate supplies a concrete module plan with the imports, exports, and statement order that realize those placements, together with the proof rule used to check it. Lean checks that plan against the decoded source before the CLI publishes any files. [Certificate format and example](#request-a-corejs-guarantee)

The [import guarantees specification](docs/import_guarantees.md) describes the additional obligations for claims about external clients and deployment in a JavaScript runtime.

[`SUPPORT.md`](SUPPORT.md) inventories the syntax, standard library and host
features the intended inputs require. [CoreJS coverage](model/README.md) tracks
the fragment exercised by the model tests.

Approach-specific code lives under [`approaches/`](approaches/). The current
explicit placement and certificate workflow is documented in
[`approaches/ordered_plan`](approaches/ordered_plan/README.md); the planned
operation-driven workflow is described in
[`approaches/operations`](approaches/operations/README.md). The retired
linked-certificate approach is kept as evidence in
[`approaches/linked_certificate`](approaches/linked_certificate/README.md).

From the repository root, run the same checks as CI:

```sh
p=//devinfra/js/debundle/lean
bbr test "$p/..." --config=ci
```

Bazel supplies Lean, Node, Python, and the JavaScript dependencies. For focused checks and longer experiments, use the following commands with the same `p` (`out` is an absolute output path):

| Task                                                | Command                                                                               |
| --------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Audit the shared proofs                             | `bbr test "$p:axioms_test" "$p:corejs_axioms_test"`                                   |
| Compile the extra Lean proofs                       | `bbr test "$p:experiments_test"`                                                      |
| Compare module evaluation order across 500 graphs   | `bbr test "$p/es_order:es_order_sweep_test"`                                          |
| Check translation fixtures and effect cases         | `bbr test "$p/translation:fixtures_test" "$p/effects:effects_cases_test"`             |
| Run a larger translation fuzz sample                | `bb run "$p/translation:translation_fuzz" -- --count 150 --seed 1 --require-accepted` |
| Run the broad CoreJS comparison                     | `bbr test "$p/model:corejs_differential_sweep_test"`                                  |
| Run the debundle case corpus                        | [Corpus commands](debundle_cases/README.md#run-it)                                    |
| Lower public library bundles and check their splits | [Bundle commands](experiments/README.md#6-lower-the-ast-into-lean)                    |

`operations` and `lowersplit` use the [native Lean parser](native_js/README.md) for
JavaScript source. Bazel's `operations` target ships the Lean launcher and core.
Use `//devinfra/js/debundle/lean:operations_with_node` for Operations runs that
explicitly select Acorn, Node printing, or the Acorn output audit. Set
`SPLIT_PROOF_JS_FRONTEND=acorn` to select the Acorn parser.
Both modes accept the existing ESTree JSON inputs.
Native JavaScript source loading also selects Lean output verification by default.
Acorn source loading and annotated ESTree inputs use Acorn output verification by default.
Set `SPLIT_PROOF_OUTPUT_AUDIT=1` to compare Acorn and Lean verdicts on staged
output before publication or during `--check-output`.
Set `SPLIT_PROOF_OUTPUT_FRONTEND=acorn` to select Acorn output verification explicitly.
Set `SPLIT_PROOF_OUTPUT_FRONTEND=native` to select Lean alone, including when the audit is enabled.

## Request a CoreJS guarantee

```sh
bb run //devinfra/js/debundle/lean:lowersplit -- deployment.json out
bb run //devinfra/js/debundle/lean:lowersplit -- deployment.json out --check-output
```

Both commands read the placement and certificate paths from the deployment manifest. A certificate that fails verification returns a rejection (exit 1). Success returns a JSON verdict with `scope: ordered-plan` and `guarantee: all-outcomes` (exit 0).

To run the committed example from the repository root, pass absolute input and output paths to the Bazel launcher.

```sh
fixture="$PWD/devinfra/js/debundle/lean/approaches/ordered_plan/linked/fixtures/ordered_plan"
bb run //devinfra/js/debundle/lean:lowersplit -- "$fixture/deployment.json" "$PWD/out"
```

For the source `const seed = 7; export const result = seed;`, put the following files beside `source.mjs`. The deployment names the source and placement files relative to the manifest.

**deployment.json**

```json
{
  "entry": "entry.mjs",
  "chunks": [{ "logical_path": "entry.mjs", "source_file": "source.mjs" }],
  "placement": "placement.json",
  "certificate": "certificate.json"
}
```

**placement.json**

```json
{
  "entry": "entry.mjs",
  "modules": { "part.mjs": ["#0"], "entry.mjs": ["#1"] },
  "order": ["part.mjs"],
  "sequential": true
}
```

**certificate.json**

```json
{
  "format": 1,
  "plan": {
    "entry": "entry.mjs",
    "modules": [
      { "name": "entry.mjs", "stmts": [1], "imports": [["part.mjs", ["seed"]]], "exports": [] },
      { "name": "part.mjs", "stmts": [0], "imports": [], "exports": [["seed", "seed"]] }
    ]
  },
  "proof": { "kind": "ordered-plan" }
}
```

List modules in the spec decoder’s module-name order (lexicographic). Within each module, `stmts` lists zero-based source ordinals in execution order. An import gives the target module and the names it supplies. An empty names list requests evaluation for side effects. A glue export pairs its public name with its local binding. Source-level inline exports stay on their declarations. The [committed fixtures](approaches/ordered_plan/linked/fixtures/ordered_plan) give further examples.

The checker accepts one import-free source chunk, a sequential placement spec, and `.mjs` output paths. Helpers may extract a prefix of variable declarations. The entry can keep the remaining declarations and modeled top-level statements, including calls, writes to its own bindings, and throws. For example, a helper can own `const seed = 7;` while the entry keeps `export const result = seed;` and `console.log(result);`. The statement lists and imports in the certificate already specify the boundary. [Worked example](approaches/ordered_plan/linked/fixtures/retained_remainder/basic)

Every source unit must occur once with its requested owner. Lean checks the linked execution order and the cells used by each statement and public export. Reads of recognized host names such as `console` consult the modeled world on both sides. Unsupported source units, standalone export lists, top-level function hoists, and changes to execution order still prevent acceptance.

A successful [Lean construction](EsmSplit/CoreJS/IndexedInlineConstructor.lean) carries the placement proof, the equality of public export names and live bindings, and equality of `runProgram` on the original and constructed CoreJS programs for every modeled world and fuel. The CLI prints the files to a staging directory, reparses them, and checks that their CoreJS representation matches that construction before publication. `--check-output` runs the same checks against an existing tree. The JavaScript claim relies on parsing, scope annotations, lowering, and the fidelity of the CoreJS model. External callers and runtime resolution need separate arguments.

For placement and conflict reports, run the separate `:split_diagnostic` command. It can write report sidecars.

## What is proved

The abstract theorem below applies to a plan and its stated footprints. The planner uses its `Valid` checks. For the artifact guarantee of
the normal splitter, see [CoreJS certification](#request-a-corejs-guarantee).

[`EsmSplit/Correct.lean`](EsmSplit/Correct.lean):

```lean
def Correct (B : Bundle) (P : Plan) : Prop :=
  (P.execOrder.Nodup ∧ ∀ x, x ∈ P.execOrder ↔ x < B.length)      -- every statement runs exactly once
  ∧ Hygienic B P                                                   -- every name means what it meant
  ∧ ∀ (V W : Type) (M : Meaning V W) (s0 : St V W),                -- whatever the statements mean:
      B.exec M s0 P.execOrder = B.exec M s0 (List.range B.length)  -- same values, same world

theorem split_correct {B : Bundle} {S : Spec} {P : Plan} (h : Valid B S P) : Correct B P
```

For any statement semantics satisfying `Meaning`, an accepted plan executes
each statement once, preserves binding resolution, and leaves the same
top-level values and world state.

`Valid` is a conjunction of decidable checks ([`Plan.lean`](EsmSplit/Plan.lean)):

| Check                       | Says                                                                                                                  |
| --------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `Faithful`                  | each statement sits in exactly the module the spec names; no selector is dangling                                     |
| `Linkable`                  | each import names a binding another module declares and exports; no name is bound twice; each glue export is declared |
| `ExportsUnique`             | no module exports a name twice: its glue keeps clear of the names its own `export` statements publish                 |
| `Hygienic`                  | each name a statement mentions resolves, through imports, to the declaration it had in the bundle                     |
| `AssignsHome`               | code that assigns a name sits in the module that declares it (ES imports are read-only)                               |
| `Permutes`                  | the split runs every statement exactly once                                                                           |
| `OrderOk`                   | in the order the split runs them, conflicting statements keep their bundle order                                      |
| `UniqueDefs`, `ReadsClosed` | side conditions: one flat scope; read sets are closed under calls                                                     |

A statement **binds** the names it declares and the names it may assign (`writes`: reassigned variables, objects whose contents it changes,
including what the functions it calls change; unknown code lists them all). These named mutable things are _cells_.
A statement may also read names it does not mention, through a function it calls that it reached through an object (`deps`); they order it like `eager` names do.
Two statements **conflict** ([`Bundle.lean`](EsmSplit/Bundle.lean)) if both have effects,
or one reads a name the other binds (either direction), or both bind the same name.
A hoisted `function` declaration never conflicts: it exists before any code runs.
Everything else may be reshuffled freely. `assigns` is a different list: where the code that assigns a name physically sits, which decides where it must live (`AssignsHome`).

The order the split runs in is computed by `Plan.visit`: a model of ES module evaluation.
It goes depth first over `import`s in source order, runs each module once, and skips a module that is already being entered.
That last rule cuts import cycles.

[`Semantics.lean`](EsmSplit/Semantics.lean) proves pairwise commutation of
nonconflicting statements (`step_comm`) and lifts it to the plan's execution
order (`exec_reorder`).
`lean:axioms_test` checks axiom dependencies;
`leanchecker` replays the declarations.

## What is not proved

The abstract theorem assumes footprint soundness for the supplied program.
[`Lower.lean`](EsmSplit/Lower.lean) scans declarations, eager and deferred
names, and assignment sites. [The Effects analysis](effects/README.md) supplies
writes, indirect reads and world effects under its printed premises.

`Meaning` models one flat environment. Using that theorem for JavaScript assumes
that `Hygienic` justifies flattening and that `Plan.visit` agrees with module
evaluation. The [module-order experiment](experiments/README.md#10-does-the-models-module-order-match-node)
compares that order with Node. In a structural preview, external imports count as
preexisting bindings. The diagnostic admission check keeps source imports and
exports in the entry. The emitter writes source imports before generated imports. Preserving external initialization order assumes synchronous dependencies
and unchanged resolution of relative specifiers. Diagnostic glue exports may widen
the entry's public surface.

For the normal splitter, the [CoreJS artifact guarantee](#request-a-corejs-guarantee)
states the parser, binding annotation, lowering, printer, model and compiler premises. The
[footprint proof inventory](docs/footprint_soundness.md#current-proof-inventory)
lists the Effects summaries already covered by separate CoreJS certificates.
For validation of a separately authored tree, see the
[translation validator's renaming premise](translation/README.md#trusted).

## Further reading

- [Production acceptance and proof work](PLAN.md)
- [Unchanged deferred functions and opaque calls](docs/deferred_call_equivalence.md)
- [Structural checker experiments and Node comparisons](experiments/README.md)
- [Historical scale measurements](experiments/TIMINGS.md)
- [Lessons from the experiment](docs/lessons_learned.md)
- [Lean CI speed: where RBE time goes and options](docs/lean_ci_speed.md)
- [Excalidraw placement and browser experiments](integration/excalidraw/README.md)
