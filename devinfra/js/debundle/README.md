# Debundle

`debundle` is a reverse-engineering tool for maintaining a repeatable mapping from
minified JavaScript bundles to readable, source-like modular code with equivalent
behavior.

Aim for the tree a maintainer might have written before bundling. A checked split proves that
the rewrite behaves the same. It does not say where the original author put a file boundary, so
judge that [by the code](docs/module_shape.md).

Start with the application logic you need to understand. Recovering 5% of a bundle can answer a
question if it includes the data model and its callers. Leave the rest in the entry, and expand in
order of importance. Anchor selectors in behavior and stable structure, never in minified names, so
that the spec survives the next build. Recheck each new input: a verdict covers only that bundle and
spec.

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

```sh
debundle --equivalence-only --spec-config spec/spec_config.yaml --modules-root spec/modules main.js OUT
```

The binary is `//devinfra/js/debundle`, the Bazel rule `lean_debundle` (<cli/materialize.bzl>). To try
a checked-in example:

```sh
fixture="$PWD/devinfra/js/debundle/cli/fixtures/simple_move"
bb run //devinfra/js/debundle -- --equivalence-only "$fixture/entry.mjs" "$fixture/operations.json" "$PWD/split-output"
```

For real bundles, use [`--equivalence-only`](cli/README.md#equivalence-without-a-startup-witness). It
checks that every modeled outcome of the split equals that of the original, throws and stops
included. Run the emitted entry in its real host as well: two equivalent programs can both fail to
start. Without the flag the CLI also requires a [certified startup](cli/STARTUP.md). A
`--placement-only` preview is not a verified split.

If a move is refused, leave that code in its original file and reduce the refusal to a
[minimal example](docs/bug_reproductions.md). Before you change modes, write down the behavior you
need, what could not be proved, and what the alternative would still guarantee.

## What is guaranteed

- [Acceptance](cli/SPEC.md#acceptance): what an accepted split preserves. It is a statement about the
  CoreJS model, and [relies](cli/SPEC.md#trusted-and-tested) on the parser, the lowering and the model.
- [Spec contract](SPEC.md): how selectors resolve and who owns what.
- [Clients and deployment](docs/import_guarantees.md): what the checker does not prove.
- [Input requirements](SUPPORT.md): the JavaScript that real bundles use.

## Layout

[Architecture](ARCHITECTURE.md) follows a request from decoding through replay and publication, with module ownership and dependency checks.

| Path                                                                      | What                                                                                                                                                                                   |
| ------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [`cli/`](cli/)                                                            | The `debundle` command: [flags, runs and reports](cli/Cli/), the [Bazel rule](cli/materialize.bzl), docs, [tests](cli/tests/), [fixtures](cli/fixtures/) and [examples](cli/examples/) |
| [`native_js/`](native_js/README.md)                                       | The Lean JavaScript parser                                                                                                                                                             |
| [`EsmSplit/ESTree/`](EsmSplit/ESTree/)                                    | The typed syntax tree                                                                                                                                                                  |
| [`EsmSplit/`](EsmSplit/)                                                  | Statement scan, split planning and module paths                                                                                                                                        |
| [`request/`](request/Request/)                                            | Operation logs: decoding and validation of moves, renames and batches                                                                                                                  |
| [`selectors/`](selectors/Selector/), [`selector_regex/`](selector_regex/) | Selector matching, independent of the checker                                                                                                                                          |
| [`checker/`](checker/Checker/)                                            | Resolves a spec, plans the moves, compares the statement orders and checks the output                                                                                                  |
| [`EsmSplit/CoreJS/`](EsmSplit/CoreJS/)                                    | CoreJS: the JavaScript model, its linker and evaluator, and the proofs the checker uses                                                                                                |
| [`intrinsics/`](intrinsics/README.md)                                     | The ECMA-262 realm table, generated from the spec text and checked against Node                                                                                                        |
| [`EsmSplitTest/`](EsmSplitTest/)                                          | Lean tests of the model and the split planner                                                                                                                                          |
| [`model/`](model/README.md)                                               | Differential tests of CoreJS against Node                                                                                                                                              |
| [`integration/`](integration/)                                            | Kanban and public-library splits, page startup model, browser module checks                                                                                                            |
| [`frontend/`](frontend/README.md)                                         | Node tools for differential tests and standalone ESTree inspection                                                                                                                     |
| [`module_system_test/`](module_system_test/)                              | Tests of the Lean build rules                                                                                                                                                          |
| [`test_support/`](test_support/)                                          | JavaScript helpers that several test packages share                                                                                                                                    |
| [`docs/`](docs/), [`plans/`](plans/), [`debug/`](debug/)                  | Reference docs, open plans, and investigations with their tools                                                                                                                        |
| [`x/`](x/)                                                                | Experiments                                                                                                                                                                            |

New language or builtin behavior follows the [modeling rules](docs/modeling.md).

## Checks

From the repository root, run the same checks as CI:

```sh
p=//devinfra/js/debundle
bbr test "$p/..." --config=ci
```

For focused checks, with the same `p`:

| Task                                              | Command                                                                      |
| ------------------------------------------------- | ---------------------------------------------------------------------------- |
| Debundle CLI tests                                | `bbr test "$p/cli/..."`                                                      |
| Audit the shared proofs                           | `bbr test "$p:axioms_test" "$p:corejs_axioms_test" "$p:checker_axioms_test"` |
| Compare module evaluation order across 500 graphs | `bbr test "$p/x/es_order:es_order_sweep_test"`                               |
| Run the broad CoreJS comparison                   | `bbr test "$p/model:corejs_differential_sweep_test"`                         |

## Further reading

- [How the checker compares two statement orders](cli/ALGORITHM.md)
- [Checker steps not built yet](plans/checker_steps.md)
- [Glossary](docs/glossary.md)
- [Results of earlier experiments](x/experiments/README.md)
- [Lessons from earlier checkers](docs/lessons_learned.md)
- [Lean CI speed: where RBE time goes and options](docs/lean_ci_speed.md)
- [Kanban split by source file](integration/kanban/README.md)
