# Acorn reference parser

The [Lean parser](../../native_js/README.md) runs inside Debundle. The
[parser comparison](../../native_js/differential_test.mjs) uses Acorn
and ESLint scope analysis here as an independent reference. The
[round-trip test](estree_round_trip_test.mjs) checks that Lean reads
and writes the annotated ESTree produced by this adapter.

Inspect a module from the repository root:

```sh
bb run //devinfra/js/debundle/estree/acorn:dump_ast -- /path/to/bundle.mjs
```

For direct Node invocation, run the following from `devinfra/js/debundle/`.
The [inventory tools](../../debug/inventory/) share these dependencies.

```sh
cp package.json.in package.json
npm ci --no-audit --no-fund
```
