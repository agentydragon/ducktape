# Debundle

`debundle` is a reverse-engineering tool for maintaining a repeatable mapping from
minified JavaScript bundles to readable, source-like modular code with equivalent
behavior.

## Choose a task

| Task                               | Start here                                                               | Result to review                           |
| ---------------------------------- | ------------------------------------------------------------------------ | ------------------------------------------ |
| Run a spec against captured source | [Getting started](#getting-started)                                      | Emitted modules and the Operations verdict |
| Check individual moves or renames  | [Individual operations](lean/operations/README.md#individual-operations) | Verdict for one operation log              |
| Lay out a spec tree                | [Spec layout](docs/spec_editing.md)                                      | Config, module YAML, declared imports      |
| Write or stabilize selectors       | [Portable selectors](docs/selectors.md)                                  | Selector outcomes, remaining selector debt |
| Judge module structure             | [Module shape](docs/module_shape.md)                                     | Seams, folds and directory shape           |
| Report a tooling bug               | [Bug reproductions](docs/bug_reproductions.md)                           | Minimal public reproduction                |

Spec edits are manual: edit the YAML, then check it. Authoring tools and reports retired
with the Rust implementation are tracked in <lean/TODO.md> § Retired Rust pipeline.

## Getting started

```sh
operations --spec-config spec/spec_config.yaml --modules-root spec/modules \
  --chunk main=main.js main.js OUT
```

The binary is `//devinfra/js/debundle/lean:operations`; the Bazel rule is
`lean_debundle` (<lean/operations/materialize.bzl>). See
[moves from authored selector ownership](lean/operations/README.md#moves-from-authored-selector-ownership)
for flags and [tree spec configuration](docs/spec_editing.md#tree-spec-configuration)
for the YAML layout.

## Reference

- [Spec contract](SPEC.md), <docs/selector_resolution.md>, and the
  [Operations contract](lean/SPEC.md).
- <TODO.md> work queue, `plans/` active plans, <lean/README.md>.
