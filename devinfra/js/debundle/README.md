# Debundle

`debundle` is a reverse-engineering tool for maintaining a repeatable mapping from
minified JavaScript bundles to readable, source-like modular code with equivalent
behavior.

Aim for the tree a maintainer might have written before bundling. Give
modules a coherent purpose, keep private helpers near their callers and
choose names that explain each role. A successful placement proves a
property of the rewrite; it cannot tell you where the original author
put a file boundary.

Start with the application logic you need to understand. Recovering 5% of a
bundle can answer a specific question if it includes the relevant data model
and its callers. For near-total recovery, expand from those features in
order of importance. You can leave unrelated code in the entry.

Aim for a spec that survives the next build. Anchor selectors in behavior
and stable structure, never in minified names. Recheck each new input:
equivalence applies to the exact bundle and spec you checked.

## Choose a task

| Task                               | Start here                                                   | Result to review                           |
| ---------------------------------- | ------------------------------------------------------------ | ------------------------------------------ |
| Recover a feature                  | [Feature workflow](docs/feature_workflow.md)                 | Scope, batch results and timings           |
| Run a spec against captured source | [Getting started](#getting-started)                          | Emitted modules and the Debundle verdict   |
| Check individual moves or renames  | [Individual operations](cli/README.md#individual-operations) | Verdict for one operation log              |
| Lay out a spec tree                | [Spec layout](docs/spec_editing.md)                          | Config, module YAML, declared imports      |
| Write or stabilize selectors       | [Portable selectors](docs/selectors.md)                      | Selector outcomes, remaining selector debt |
| Judge module structure             | [Module shape](docs/module_shape.md)                         | Seams, folds and directory shape           |
| Report a tooling bug               | [Bug reproductions](docs/bug_reproductions.md)               | Minimal public reproduction                |

Spec edits are manual: edit the YAML, then check it. Authoring tools and reports retired
with the Rust implementation are tracked in [the work queue](TODO.md#retired-rust-pipeline).

## Getting started

For real bundles, use [`--equivalence-only`](cli/README.md#equivalence-without-a-startup-witness)
for now. It checks that the emitted split preserves all modeled outcomes,
including throws and stops. Exercise the emitted entry in the target runtime
as well: equivalent programs can both fail to start.

The CLI still defaults to certified startup for existing callers. Use
`--placement-only` to develop a spec. A preview is not a verified split.

```sh
debundle --equivalence-only --spec-config spec/spec_config.yaml --modules-root spec/modules \
  --chunk main=main.js main.js OUT
```

The binary is `//devinfra/js/debundle`; the Bazel rule is
`lean_debundle` (<cli/materialize.bzl>). See
[moves from authored selector ownership](cli/README.md#moves-from-authored-selector-ownership)
for flags and [tree spec configuration](docs/spec_editing.md#tree-spec-configuration)
for the YAML layout.

If a move fails, keep the code in its original chunk and reduce the refusal
to a [minimal example](docs/bug_reproductions.md). Revisit this approach if
a concrete blocker prevents a useful split even after narrowing the moves.
Record the required behavior, the failed proof and what an alternative would
guarantee before changing modes.

## Checking a split

The **debundle CLI**, `//devinfra/js/debundle`, checks
an authored JavaScript split against the original program. The
[contract](cli/SPEC.md#acceptance) requires explicit ordered requests for
every owner and agreement on one suspending machine through startup.
The [held reader fixture](cli/PLAN.md#after-startup-a-stateful-caller)
also checks one client on the reinstalled output. Ordinary startup says
nothing about arbitrary later calls. See the [CLI guide](cli/README.md)
for current behavior and the [work queue](TODO.md#remaining-dispatch-order)
for priorities.

```sh
p=devinfra/js/debundle
fixture="$PWD/$p/cli/fixtures/simple_move"
bb run "//$p:debundle" -- --equivalence-only "$fixture/entry.mjs" "$fixture/operation.json" "$PWD/split-output"
```

After printing, the CLI reparses the staged output and checks that it lowers to the program Lean constructed. The guarantee is about the CoreJS model of JavaScript. It relies on the parser, scope annotations, lowering and the model's fidelity. [Uncaught exceptions](cli/README.md#uncaught-exceptions) states the guarantee. [Host promises](cli/README.md#host-promises) lists the optional host promises. The [import guarantees specification](docs/import_guarantees.md) covers external clients and deployment.

The [spec contract](SPEC.md) defines selector resolution and ownership. The [Debundle contract](cli/SPEC.md) defines acceptance. See the [implementation plan](cli/PLAN.md) for remaining gaps.

Required inputs: [`SUPPORT.md`](SUPPORT.md). Fragment covered by the model tests: [CoreJS coverage](model/README.md).

## Layout

[Architecture](ARCHITECTURE.md) follows a request from decoding through replay and publication, with module ownership and dependency checks.

| Path                                                                        | What                                                                                                      |
| --------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| [request/](request/Request/)                                                | Log decoding and validation for moves, renames and batches                                                |
| [checker/](checker/Checker/)                                                | Graph transitions, schedule checks, replay and proofs                                                     |
| [cli/Cli/](cli/Cli/)                                                        | Run an authored spec or operation log, publish checked output and report the verdict                      |
| [`cli/`](cli/)                                                              | CLI docs and plan, [JavaScript tests](cli/tests/) and [fixtures](cli/fixtures/)                           |
| [`EsmSplit/CoreJS/`](EsmSplit/CoreJS/)                                      | CoreJS: the JavaScript model, its linker and evaluator, and the schedule proofs the CLI checks moves with |
| [`EsmSplit/ESTree/`](EsmSplit/ESTree/), [`native_js/`](native_js/README.md) | Typed ESTree and the Lean JavaScript parser                                                               |
| [`frontend/`](frontend/README.md)                                           | Node tools for differential tests and standalone ESTree inspection                                        |
| [`translation/`](translation/README.md)                                     | Translation validator and its experiments                                                                 |
| [`model/`](model/README.md)                                                 | Differential tests of CoreJS against Node                                                                 |
| [`intrinsics/`](intrinsics/README.md)                                       | The ECMA-262 realm table, generated from the spec text and checked against Node                           |
| [`integration/`](integration/)                                              | Kanban, Excalidraw and public-library splits                                                              |

### Modeling an ECMAScript algorithm

Start with the operation that explains the example. Use the spec's names
for its inputs, records and internal slots. Share the operation and prove
its laws over those inputs. A built-in name can select an initial binding
or intrinsic implementation. After lookup, dispatch on the resolved value
and receiver. A special case needs a specific rule from the standard or
host contract. Check it through an alias and check a different value
under the original name.

For example, in `Math.max(1, (Math = other, 4))`, evaluate the reference
and perform [GetValue](https://tc39.es/ecma262/#sec-getvalue) once.
[EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) uses the function
already obtained and the original receiver. Evaluating the arguments can
redirect the _next_ lookup. If an argument throws, its writes persist and
the call does not happen. [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew)
also obtains the constructor before evaluating arguments. This ordering
applies to user functions too. Compare the [machine's](EsmSplit/CoreJS/Machine/Machine.lean) saved call frames with
the [standalone controls](cli/tests/runtime/standalone_builtins_test.mjs).

Document a semantic shortcut beside the Lean definition that implements it.

- **Algorithm.** Name the ECMA-262 abstract operation, internal method, or syntax-directed algorithm and link its stable section anchor. Use the specification's name when the Lean operation has the same contract.
- **Supported inputs.** State which values, receiver kinds, and realm assumptions the path accepts. Identify the guard or construction invariant that establishes each assumption.
- **Observable behavior.** Explain why combining, reordering, or omitting spec steps preserves the result, side effects, and abrupt completions on those inputs. Account for property lookups, user callbacks, and their order wherever they can run user code.

For example, CoreJS precomputes the module evaluation order for a synchronous graph. It visits requested modules in source order and runs each body after its dependencies. All bindings exist before evaluation, and imports point to the exporter’s cell, so a read in a cycle still sees the value or temporal dead zone at that point. An uncaught throw ends this run. These facts explain which parts of the spec’s cycle bookkeeping this evaluator can omit. [CoreJS linker](EsmSplit/CoreJS/Modules/ProgramLink.lean) · [ECMA-262 InnerModuleEvaluation](https://tc39.es/ecma262/#sec-innermoduleevaluation)

### Builtins and Web APIs

[CoreJS Runtime](EsmSplit/CoreJS/Runtime/) holds reusable models of builtins and Web APIs. Put ECMAScript builtin behavior in [`Runtime/ECMAScript/`](EsmSplit/CoreJS/Runtime/ECMAScript/) and Web API behavior in [`Runtime/Web/`](EsmSplit/CoreJS/Runtime/Web/), even when the API is also available outside a browser page. Group related modules by API family once there are several, as with `ECMAScript/Array/` and `ECMAScript/Function/`. Let the directory supply the family name, as in `Array/Push.lean`. The shared value, heap, evaluator, and `World` interfaces live in CoreJS.

[`World.respond`](EsmSplit/CoreJS/World.lean) dispatches each request to a handler with the expected reply type.
[`worldAnswer`](EsmSplit/CoreJS/Runtime/Host/Interaction.lean) installs the reply's private state before decoding it, including when a handler throws or declines.
If the handler has no answer, evaluation stops in the state that reached `worldAnswer`, after argument evaluation and handoff. An explicit `undefined` is a value.

- CoreJS keeps heap addresses in `Val`. Primitive calls pass a `Primitive` receiver and ordered arguments and return a `HostResult`.
- Direct observations return a `HostValue` (a host identity, Number bits or `undefined`). Only a property read can fall back to a represented `WVal`.
- Conversations pass `WVal` values and can request callbacks. An object crosses as an index into the evaluator's handed-object table. The evaluator checks that index on the way back, including when a callback throws.
- Property writes carry a `HostWrite`, either a primitive or a handle with its callability. Stored properties return the handle through the same `WVal` lookup.

[Web/EventTarget.lean](EsmSplit/CoreJS/Runtime/Web/EventTarget.lean) registers and removes listeners for a
synchronous startup, and each page classifies the receivers it exposes so the
default passive value comes from the DOM role rather than a page-specific name list.

Keep realm premises beside the APIs they describe. [`ECMAScript/Premises.lean`](EsmSplit/CoreJS/Runtime/ECMAScript/Premises.lean) records builtin binding identities and property observations. [`Web/WindowPremises.lean`](EsmSplit/CoreJS/Runtime/Web/Window/Premises.lean) records the corresponding Window startup observations. Keep the browser-page lookup catalog in [`Web/Window/Globals.lean`](EsmSplit/CoreJS/Runtime/Web/Window/Globals.lean). Other Web APIs, such as `MessageChannel`, can also run outside a Window realm. A premise about a method lookup establishes its identity. The evaluator still needs an implementation for the call. `HostProfile` selects realm observations, and `HostPromise` makes them obligations for checked moves.

[Web/DOM.lean](EsmSplit/CoreJS/Runtime/Web/DOM.lean) implements the allocations a modeled document makes: the div from `createElement`, its inline style object, detached canvases and images, text nodes, and AbortController construction. A deployment supplies `DOM.Features` for the Window, Document and inline-style members it observed. A member seen only through `in` supplies a presence result, while resolving both the ambient binding and the Window property to an interface object needs the interface observation. An unobserved member stays unanswered.

Keep captured values, feature observations, and startup world composition in the owning integration, such as [Excalidraw’s startup runner](integration/excalidraw/checks/EditorInit/). Put abstract call-effect summaries and generated member inventories with the effects analysis.

## Checks

From the repository root, run the same checks as CI:

```sh
p=//devinfra/js/debundle
bbr test "$p/..." --config=ci
```

Bazel supplies Lean, Node, Python, and the JavaScript dependencies. For focused checks and longer experiments, use the following commands with the same `p`:

| Task                                                | Command                                                                               |
| --------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Debundle CLI tests                                  | `bbr test "$p/cli/..."`                                                               |
| Audit the shared proofs                             | `bbr test "$p:axioms_test" "$p:corejs_axioms_test" "$p:checker_axioms_test"`          |
| Compare module evaluation order across 500 graphs   | `bbr test "$p/x/es_order:es_order_sweep_test"`                                        |
| Check translation fixtures and effect cases         | `bbr test "$p/translation:fixtures_test" "$p/effects:effects_cases_test"`             |
| Run a larger translation fuzz sample                | `bb run "$p/translation:translation_fuzz" -- --count 150 --seed 1 --require-accepted` |
| Run the broad CoreJS comparison                     | `bbr test "$p/model:corejs_differential_sweep_test"`                                  |
| Lower public library bundles and check their splits | [Bundle commands](x/experiments/README.md#6-lower-the-ast-into-lean)                  |

The Lake manifest uses `hash-lakefile.toml` to compile the pinned `lean4-hash` dependency with Lean 4.36: upstream's Lake config makes deprecation warnings fatal. After `lake update`, restore the `hash` entry's `configFile` to `../../../hash-lakefile.toml` in `lake-manifest.json` and keep its revision in sync with `MODULE.bazel`. Remove this override when upstream supports our Lean version.

## Frontend and printer

Debundle uses the [Lean parser and resolver](native_js/README.md) for JavaScript inputs,
including opaque stand-in summaries. It [prints the split](cli/README.md#output-printer)
and reparses the staged output in Lean before publication. The CLI needs no Node runtime.

## Further reading

- [Proof glossary: source IDs, linked schedules and frames](docs/proof_glossary.md)
- [Unchanged deferred functions and opaque calls](docs/deferred_call_equivalence.md)
- [Structural checker commands and Node comparisons](x/experiments/README.md)
- [Historical scale measurements](x/experiments/README.md#5-how-far-does-the-check-scale)
- [Lessons from the experiment](docs/lessons_learned.md)
- [Lean CI speed: where RBE time goes and options](docs/lean_ci_speed.md)
- [Kanban split by source file](integration/kanban/README.md)
- [Excalidraw placement and browser experiments](integration/excalidraw/checks/README.md)
