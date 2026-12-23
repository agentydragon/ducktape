# Debundle Node frontend

These standalone tools use Acorn and ESLint scope analysis as a comparison
for the [Lean frontend](../native_js/README.md) and support translation
experiments. `dump_ast` writes annotated ESTree for inspection and tests.
The Debundle CLI has no dependency on these tools.

`declaration_index` builds a scope-aware, source-unit index for worker analysis:

```sh
bb run //devinfra/js/debundle/frontend:declaration_index -- /path/to/bundle.mjs > index.json
```

The JSON includes each split unit's UTF-16 source range and UTF-8 byte range,
declared binding keys with declaration positions and scope types, resolved
reads and writes, binding users, and exports resolved through local binding
identity. A binding's `users` list counts source units with non-initializer
references and appears once at the binding's first declaration. Aliased
exports keep the same binding key; `exports[].live` distinguishes live aliases
from the snapshot value of `export default name`. `writes[].readsPrevious`
distinguishes a write-only assignment from an update such as `count += 1`. A
declaration and its source references use the same key even when another scope
shadows the name.

Workers can import `buildDeclarationIndex` from `declaration_index.mjs` when
they already hold the parser result, or call `declarationIndex(source)` to parse
and index a source string.

`import_binding_readback_test` checks that Debundle refuses writes to
imported bindings before publication. It also runs the Lean output checker
on a changed export and uses Node to show which live binding a consumer reads.

Run the tools through Bazel, for example
`bb run //devinfra/js/debundle/frontend:dump_ast -- /path/to/bundle.mjs`.
For direct Node invocation, run the following from this directory.

```sh
cp package.json.in package.json
npm ci --no-audit --no-fund
```
