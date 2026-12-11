# Debundle Node frontend

The Node frontend parses JavaScript with Acorn, annotates scope and binding
information, and prints or checks staged modules for `operations_with_node`.
`module_io` is the launcher-facing tool. `dump_ast` writes annotated ESTree for
inspection and tests.

Run the tools through Bazel, for example
`bb run //devinfra/js/debundle/lean/frontend:dump_ast -- /path/to/bundle.mjs`.
For direct Node invocation, run the following from this directory.

```sh
cp package.json.in package.json
npm ci --no-audit --no-fund
```
