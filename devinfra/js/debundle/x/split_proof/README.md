# Splitting a bundle into ES modules, with a Lean proof

A spec assigns source units to modules and gives their import priority.
A separate certificate names the proof rule that justifies the placement. The
splitter checks its premises and emits the modules covered by that rule. The [target theorem](PLAN.md#target) covers every input and spec accepted by the constructor, with its proof checked when building the splitter. [Certification commands and guarantees](#request-a-corejs-guarantee)

The [import guarantees specification](docs/import_guarantees.md) separates the
resolved CoreJS graph comparison, the public-client contract, and
deployment realization. A graph proof does not by itself establish that a
runtime loads those graphs or that arbitrary clients satisfy the stated
boundary. The [receipt audit](docs/publication_receipt_boundary.md) records
current route coverage and a measured Node package-format gap.

[`SUPPORT.md`](SUPPORT.md) inventories the syntax, standard library and host
features the intended inputs require. [CoreJS coverage](model/README.md) tracks
the fragment exercised by the model tests.

From the repository root, run the same checks as CI:

```sh
p=//devinfra/js/debundle/x/split_proof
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
| Run the extended CoreJS comparison                  | `bbr test "$p/model:corejs_differential_sweep_test"`                                  |
| Run the debundle case corpus                        | [Corpus commands](debundle_cases/README.md#run-it)                                    |
| Lower public library bundles and check their splits | [Bundle commands](experiments/README.md#6-lower-the-ast-into-lean)                    |

## Request a CoreJS guarantee

```sh
bb run //devinfra/js/debundle/x/split_proof:lowersplit -- deployment.json out --certificate certificate.json
bb run //devinfra/js/debundle/x/split_proof:lowersplit -- deployment.json out --certificate certificate.json --check-output
```

Use a single source chunk with an authored, sequential placement. For example, for
`const seed = 7; export const result = seed;`, write the deployment and placement beside the source:

```json
{ "entry": "entry.mjs", "chunks": [{ "path": "entry.mjs", "source": "source.mjs", "spec": "placement.json" }] }
```

```json
{
  "entry": "entry.mjs",
  "modules": { "worker.mjs": ["#0"], "entry.mjs": ["#1"] },
  "order": ["worker.mjs"],
  "sequential": true
}
```

For this example, the complete `certificate.json` is:

```json
{ "rule": "named-declarations" }
```

For `named-declarations`, the verifier checks the initializers, ownership and
linked execution order. The `literal-reorder` rule justifies a specific adjacent
exchange of independent literal declarations. Both use the same [Lean result
type](EsmSplit/CoreJS/Declaration/Check.lean): success carries the constructed
program, a proof that it realizes the requested owners, the same public live
exports, and equal CoreJS outcomes in every world at every fuel. Choosing the
wrong rule rejects the request even if another rule would succeed.

To search the current compiled rules, run the following command with a fresh
certificate path. It tries candidates in temporary storage and writes the rule
of the first successful construction. Both publication and disk verification
take the resulting file exactly as they would a handwritten certificate.

```sh
bb run //devinfra/js/debundle/x/split_proof:lowersplit -- --find-certificate deployment.json certificate.json
```

Lean constructs the modules from the source, placement and certificate. Supported rules cover
ordered named declarations and indexed local exports. A success reports
`compiled-constructor` and `all-outcomes`, including when the caller requests
only normal completion. The CLI stages and reparses output before publication.
An unsupported request exits nonzero without creating or replacing the destination.
The same constructor must accept before `--check-output` can verify an existing tree.

For a flat owned Node package, the
[callable provider example](integration/library_splits/LODASH_SORTED_UNIQ.md#ordinary-cli)
shows how to declare the package root, provider and a caller that only
snapshots the imported entry default. This route requires an explicit
`--require all-outcomes` and a fresh destination for publication. The
verdict's `proof_scope` is the linked entry and provider, not general
package behavior.

A finite static graph can declare three or more original `.mjs` files in one
tree. Only the public entry has an authored placement, with one new helper;
the other declared modules are fixed. Every file must be reachable through
named relative imports. The constructor rejects cycles and any change to the
order of original executable units. It currently accepts only primitive
synchronous `const` initializers. Publication and `--check-output` parse the
complete graph on disk, including the fixed files. The receipt covers the
public entry's live cells and complete modeled outcomes. Its client coverage
is unchecked and it makes no deployment claim.

Host-dependent and structural checks, and other multi-chunk deployments, cannot
publish output. The [receipt audit](docs/publication_receipt_boundary.md)
describes the route boundaries and deployment premises.
The [construction roadmap](CONSTRUCTION_ROADMAP.md) tracks coverage. For the
scope of earlier artifact certificates, see the
[historical checker guide](https://github.com/agentydragon/ducktape/blob/b88098ac2a1cbaa970a7019f50ec78df94054629/devinfra/js/debundle/x/split_proof/README.md).
Use `--diagnostic` for plan or conflict reports; it does not write modules.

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
- [Excalidraw: certified placement, upstream ownership, and browser replay](integration/excalidraw/README.md#certified-placement)
