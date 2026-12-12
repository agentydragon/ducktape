# Debundle Node frontend

These standalone tools use Acorn and ESLint scope analysis as a comparison
for the [Lean frontend](../native_js/README.md) and support translation
experiments. `dump_ast` writes annotated ESTree for inspection and tests.
The SemVer wrapper uses `module_io --print` to print generated modules.
The Operations CLI has no dependency on these tools.

`import_binding_readback_test` checks that Operations refuses writes to
imported bindings before publication. It also runs the Lean output checker
on a changed export and uses Node to show which live binding a consumer reads.

Run the tools through Bazel, for example
`bb run //devinfra/js/debundle/lean/frontend:dump_ast -- /path/to/bundle.mjs`.
For direct Node invocation, run the following from this directory.

```sh
cp package.json.in package.json
npm ci --no-audit --no-fund
```
