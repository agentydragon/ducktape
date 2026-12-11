# Splitting a bundle into ES modules, with a Lean proof

The product here is the **operations CLI**, `//devinfra/js/debundle/lean:operations`. You give it a JavaScript bundle and a log of operations: move these source units into that module, rename this binding. Lean checks each operation against the original program before the CLI publishes any files. An accepted operation preserves normal completion and uncaught exceptions in every modeled host, and it keeps the same public exports and live bindings. Runs that reach code the model does not define stop there, and nothing after a stop is claimed; the verdict reports the level each check proved and where a reference run of the original stops ([SPEC § Acceptance](SPEC.md#acceptance)). A refused operation names the reason and changes nothing. [Operations CLI](operations/README.md)

```sh
p=devinfra/js/debundle/lean
fixture="$PWD/$p/operations/fixtures/simple_move"
bb run "//$p:operations" -- "$fixture/entry.mjs" "$fixture/operation.json" "$PWD/split-output"
```

The CLI resolves authored selector specs in Lean with `--spec-config` and `--modules-root`. See [Moves from authored selector ownership](operations/README.md#moves-from-authored-selector-ownership).

After printing, the CLI reparses the staged output and checks that it lowers to the program Lean constructed. The guarantee is about the CoreJS model of JavaScript. It relies on the parser, scope annotations, lowering and the model's fidelity. [Uncaught exceptions](operations/README.md#uncaught-exceptions) states the guarantee. [Host promises](operations/README.md#host-promises) lists the optional host promises. The [import guarantees specification](docs/import_guarantees.md) covers external clients and deployment.

Next work: [operations PLAN](operations/PLAN.md). Contract and acceptance: [SPEC.md](SPEC.md). Required inputs: [`SUPPORT.md`](SUPPORT.md). Fragment covered by the model tests: [CoreJS coverage](model/README.md).

## Layout

| Path                                                                        | What                                                                                                      |
| --------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| [`operations/Operations/`](operations/Operations/)                          | The CLI in Lean: operation log, authored selectors, moves and renames                                     |
| [`operations/`](operations/)                                                | CLI docs, plan, JavaScript tests and fixtures                                                             |
| [`EsmSplit/CoreJS/`](EsmSplit/CoreJS/)                                      | CoreJS: the JavaScript model, its linker and evaluator, and the schedule proofs the CLI checks moves with |
| [`EsmSplit/ESTree/`](EsmSplit/ESTree/), [`native_js/`](native_js/README.md) | Typed ESTree and the Lean JavaScript parser                                                               |
| [`frontend/`](frontend/README.md)                                           | Node/Acorn parser, scope annotations, printer and readback for `operations_with_node`                     |
| [`translation/`](translation/README.md)                                     | Translation validator and its experiments                                                                 |
| [`model/`](model/README.md)                                                 | Differential tests of CoreJS against Node                                                                 |
| [`integration/`](integration/)                                              | Excalidraw and public-library splits                                                                      |

The shared split constructors and schedule proofs live in `EsmSplit/CoreJS/`. Independent proof experiments live in [CoreJS research](x/corejs_research/README.md).

### Modeling an ECMAScript algorithm

Document a semantic shortcut beside the Lean definition that implements it.

- **Algorithm.** Name the ECMA-262 abstract operation, internal method, or syntax-directed algorithm and link its stable section anchor. Use the specification's name when the Lean operation has the same contract.
- **Supported inputs.** State which values, receiver kinds, and realm assumptions the path accepts. Identify the guard or construction invariant that establishes each assumption.
- **Observable behavior.** Explain why combining, reordering, or omitting spec steps preserves the result, side effects, and abrupt completions on those inputs. Account for property lookups, user callbacks, and their order wherever they can run user code.

For example, CoreJS precomputes the module evaluation order for a synchronous graph. It visits requested modules in source order and runs each body after its dependencies. All bindings exist before evaluation, and imports point to the exporter’s cell, so a read in a cycle still sees the value or temporal dead zone at that point. An uncaught throw ends this run. These facts explain which parts of the spec’s cycle bookkeeping this evaluator can omit. [CoreJS program evaluator](EsmSplit/CoreJS/Eval.lean) · [ECMA-262 InnerModuleEvaluation](https://tc39.es/ecma262/#sec-innermoduleevaluation)

### Builtins and Web APIs

[CoreJS Runtime](EsmSplit/CoreJS/Runtime/) holds reusable models of builtins and Web APIs. Put ECMAScript builtin behavior in [`Runtime/ECMAScript/`](EsmSplit/CoreJS/Runtime/ECMAScript/) and Web API behavior in [`Runtime/Web/`](EsmSplit/CoreJS/Runtime/Web/), even when the API is also available outside a browser page. Group related modules by API family once there are several, as with `ECMAScript/Array/` and `ECMAScript/Function/`. Let the directory supply the family name, as in `Array/Push.lean`. The shared value, heap, evaluator, and `World` interfaces live in CoreJS.

[Web/EventTarget.lean](EsmSplit/CoreJS/Runtime/Web/EventTarget.lean) registers and removes listeners for a
synchronous startup, and each page classifies the receivers it exposes so the
default passive value comes from the DOM role rather than a page-specific name list.

Keep realm premises beside the APIs they describe. [`ECMAScript/Premises.lean`](EsmSplit/CoreJS/Runtime/ECMAScript/Premises.lean) records builtin binding identities and property observations. [`Web/WindowPremises.lean`](EsmSplit/CoreJS/Runtime/Web/Window/Premises.lean) records the corresponding Window startup observations. Keep the browser-page lookup catalog in [`Web/Window/Globals.lean`](EsmSplit/CoreJS/Runtime/Web/Window/Globals.lean). Other Web APIs, such as `MessageChannel`, can also run outside a Window realm. A premise about a method lookup establishes its identity. The evaluator still needs an implementation for the call. `HostProfile` selects realm observations, and `HostPromise` makes them obligations for checked moves.

[Web/DOM.lean](EsmSplit/CoreJS/Runtime/Web/DOM.lean) implements the allocations a modeled document makes: the div from `createElement`, its inline style object, detached canvases and images, text nodes, and AbortController construction. A deployment supplies `DOM.Features` for the Window, Document and inline-style members it observed. A member seen only through `in` supplies a presence result, while resolving both the ambient binding and the Window property to an interface object needs the interface observation. An unobserved member stays unanswered.

Keep captured values, feature observations, and startup world composition in the owning integration, such as [Excalidraw’s startup runner](integration/excalidraw/EditorInit/). Put abstract call-effect summaries and generated member inventories with the effects analysis.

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
| Compare module evaluation order across 500 graphs   | `bbr test "$p/x/es_order:es_order_sweep_test"`                                        |
| Check translation fixtures and effect cases         | `bbr test "$p/translation:fixtures_test" "$p/effects:effects_cases_test"`             |
| Run a larger translation fuzz sample                | `bb run "$p/translation:translation_fuzz" -- --count 150 --seed 1 --require-accepted` |
| Run the broad CoreJS comparison                     | `bbr test "$p/model:corejs_differential_sweep_test"`                                  |
| Lower public library bundles and check their splits | [Bundle commands](experiments/README.md#6-lower-the-ast-into-lean)                    |

The Lake manifest uses `hash-lakefile.toml` to compile the pinned `lean4-hash` dependency with Lean 4.36: upstream's Lake config makes deprecation warnings fatal. After `lake update`, restore the `hash` entry's `configFile` to `../../../hash-lakefile.toml` in `lake-manifest.json` and keep its revision in sync with `MODULE.bazel`. Remove this override when upstream supports our Lean version.

## Frontends and printer

`operations` parses JavaScript with the [native Lean parser](native_js/README.md), prints with the Lean printer and verifies output in Lean. The Bazel `operations` target ships only the Lean launcher and core. Use `//devinfra/js/debundle/lean:operations_with_node` to select Acorn, Node printing, or the Acorn output audit:

- `DEBUNDLE_LEAN_JS_FRONTEND=acorn`: Acorn parser. The default printer becomes `node`, and output verification becomes Acorn.
- `DEBUNDLE_LEAN_OUTPUT_PRINTER=node|native`: choose the printer explicitly.
- `DEBUNDLE_LEAN_OUTPUT_AUDIT=1`: compare Acorn and Lean verdicts on staged output before publication.
- `DEBUNDLE_LEAN_OUTPUT_FRONTEND=acorn|native`: choose output verification explicitly. `native` selects Lean alone, even with the audit enabled.

Both frontends accept the existing ESTree JSON inputs.

## Further reading

- [Unchanged deferred functions and opaque calls](docs/deferred_call_equivalence.md)
- [Structural checker commands and Node comparisons](experiments/README.md)
- [Historical scale measurements](experiments/README.md#5-how-far-does-the-check-scale)
- [Lessons from the experiment](docs/lessons_learned.md)
- [Lean CI speed: where RBE time goes and options](docs/lean_ci_speed.md)
- [Excalidraw placement and browser experiments](integration/excalidraw/README.md)
