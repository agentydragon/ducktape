# Splitting a bundle into ES modules, with a Lean proof

The product here is the **operations CLI**, `//devinfra/js/debundle/lean:operations`. You give it a JavaScript bundle and a log of operations: move these source units into that module, rename this binding. Lean checks each operation against the original program before the CLI publishes any files. An accepted operation preserves normal completion and uncaught exceptions in every modeled host, and it keeps the same public exports and live bindings. Runs that reach code the model does not define stop there, and nothing after a stop is claimed; the verdict reports the level each check proved and where a reference run of the original stops ([SPEC § Acceptance](SPEC.md#acceptance)). A refused operation names the reason and changes nothing. [Operations CLI](operations/README.md)

```sh
p=devinfra/js/debundle/lean
fixture="$PWD/$p/operations/fixtures/simple_move"
bb run "//$p:operations" -- "$fixture/entry.mjs" "$fixture/operation.json" "$PWD/split-output"
```

The CLI can resolve an authored selector spec in Lean with `--spec-config` and `--modules-root`, or take the selector resolver's ownership export with `--placements`. See [Moves from resolved selector ownership](operations/README.md#moves-from-resolved-selector-ownership).

After printing, the CLI reparses the staged output and checks that it lowers to the program Lean constructed. The guarantee is about the CoreJS model of JavaScript. It relies on the parser, scope annotations, lowering and the model's fidelity. [Uncaught exceptions](operations/README.md#uncaught-exceptions) states the guarantee. [Host promises](operations/README.md#host-promises) lists the optional host promises. The [import guarantees specification](docs/import_guarantees.md) covers external clients and deployment.

Next work: [operations PLAN](operations/PLAN.md). Contract and acceptance: [SPEC.md](SPEC.md). Required inputs: [`SUPPORT.md`](SUPPORT.md). Fragment covered by the model tests: [CoreJS coverage](model/README.md).

## Layout

| Path                                                                        | What                                                                                                      |
| --------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| [`operations/Operations/`](operations/Operations/)                          | The CLI in Lean: operation log, moves, renames, resolver placements                                       |
| [`operations/`](operations/)                                                | CLI docs, plan, JavaScript tests and fixtures                                                             |
| [`EsmSplit/CoreJS/`](EsmSplit/CoreJS/)                                      | CoreJS: the JavaScript model, its linker and evaluator, and the schedule proofs the CLI checks moves with |
| [`EsmSplit/ESTree/`](EsmSplit/ESTree/), [`native_js/`](native_js/README.md) | Typed ESTree and the Lean JavaScript parser                                                               |
| [`translation/`](translation/README.md)                                     | Node/Acorn frontend (used by `operations_with_node`) and the translation validator                        |
| [`model/`](model/README.md)                                                 | Differential tests of CoreJS against Node                                                                 |
| [`integration/`](integration/)                                              | Excalidraw and public-library splits                                                                      |
| [`x/ordered_plan/`](x/ordered_plan/README.md)                               | **Legacy** `lowersplit` route (below)                                                                     |

`EsmSplit/CoreJS/` also holds constructors from the legacy route. Proof-only research modules, which no executable imports, live in [`x/corejs_research/`](x/corejs_research/README.md). Many files there named `Linked*` are the schedule checker the CLI uses. They are unrelated to the retired linked-certificate approach (kernel-evaluated certificates per split; deleted, see git history).

## Checks

From the repository root, run the same checks as CI:

```sh
p=//devinfra/js/debundle/lean
bbr test "$p/..." --config=ci
```

Bazel supplies Lean, Node, Python, and the JavaScript dependencies. For focused checks and longer experiments, use the following commands with the same `p`:

| Task                                                | Command                                                                               |
| --------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Operations CLI tests                                | `bbr test "$p/operations/..."`                                                        |
| Audit the shared proofs                             | `bbr test "$p:axioms_test" "$p:corejs_axioms_test" "$p:operations_axioms_test"`       |
| Compare module evaluation order across 500 graphs   | `bbr test "$p/es_order:es_order_sweep_test"`                                          |
| Check translation fixtures and effect cases         | `bbr test "$p/translation:fixtures_test" "$p/effects:effects_cases_test"`             |
| Run a larger translation fuzz sample                | `bb run "$p/translation:translation_fuzz" -- --count 150 --seed 1 --require-accepted` |
| Run the broad CoreJS comparison                     | `bbr test "$p/model:corejs_differential_sweep_test"`                                  |
| Run the debundle case corpus                        | [Corpus commands](debundle_cases/README.md#run-it)                                    |
| Lower public library bundles and check their splits | [Bundle commands](experiments/README.md#6-lower-the-ast-into-lean)                    |

The Lake manifest uses `hash-lakefile.toml` to compile the pinned `lean4-hash` dependency with Lean 4.36: upstream's Lake config makes deprecation warnings fatal. After `lake update`, restore the `hash` entry's `configFile` to `../../../hash-lakefile.toml` in `lake-manifest.json` and keep its revision in sync with `MODULE.bazel`. Remove this override when upstream supports our Lean version.

## Frontends and printer

`operations` parses JavaScript with the [native Lean parser](native_js/README.md), prints with the Lean printer and verifies output in Lean. The Bazel `operations` target ships only the Lean launcher and core. Use `//devinfra/js/debundle/lean:operations_with_node` to select Acorn, Node printing, or the Acorn output audit:

- `DEBUNDLE_LEAN_JS_FRONTEND=acorn`: Acorn parser. The default printer becomes `node`, and output verification becomes Acorn.
- `DEBUNDLE_LEAN_OUTPUT_PRINTER=node|native`: choose the printer explicitly.
- `DEBUNDLE_LEAN_OUTPUT_AUDIT=1`: compare Acorn and Lean verdicts on staged output before publication or during `--check-output`.
- `DEBUNDLE_LEAN_OUTPUT_FRONTEND=acorn|native`: choose output verification explicitly. `native` selects Lean alone, even with the audit enabled.

Both frontends accept the existing ESTree JSON inputs.

## Legacy route

- **Ordered plan (`lowersplit`, `split_diagnostic`). Legacy.** The caller supplies a deployment manifest, a placement and a certificate with the complete module plan, and Lean checks the whole plan at once. No live consumer uses it; only tests, censuses and the debundle case corpus run it. It lives in `x/ordered_plan/`; the CLI imports none of its modules. Delete it once the operations CLI covers what still runs it: the [debundle case corpus](debundle_cases/README.md) (`debundle_cases/`) and the Excalidraw `identity_baseline`, `lowering_census`, `excalidraw_authored_placements` and scroll-certificate replays in [`integration/excalidraw`](integration/excalidraw/README.md). Its commands, certificate format and abstract planner theorem are in [`x/ordered_plan/README.md`](x/ordered_plan/README.md).

## Further reading

- [Unchanged deferred functions and opaque calls](docs/deferred_call_equivalence.md)
- [Structural checker commands and Node comparisons](experiments/README.md)
- [Scale records and reproduction commands](experiments/README.md#5-how-far-does-the-check-scale)
- [Lessons from the experiment](docs/lessons_learned.md)
- [Lean CI speed: where RBE time goes and options](docs/lean_ci_speed.md)
- [Excalidraw placement and browser experiments](integration/excalidraw/README.md)
