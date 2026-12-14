# ECMA-262 realm table

[`extract.mjs`](extract.mjs) reads the built-in object clauses of a pinned ECMA-262 `spec.html` (`@ecma262_spec`, ES2025):
every intrinsic's [[Prototype]], kind, own properties with attributes, function `name`/`length`, and the global
object's § 19 properties. It throws on any clause it cannot read.

[`lean.mjs`](lean.mjs) prints the result as rows only. The types live in the committed
[`SpecRealm.lean`](../EsmSplit/CoreJS/Runtime/ECMAScript/SpecRealm.lean). Bazel generates the rows,
`SpecRealm/Table.lean`, at build time (`:corejs_runtime_ecmascript_spec_realm_table_source`). They are not committed.
For a plain Lake build, generate them first:

```sh
node intrinsics/lean.mjs spec.html > EsmSplit/CoreJS/Runtime/ECMAScript/SpecRealm/Table.lean
```

with `spec.html` downloaded from the `ecma262_spec` URL in
[`artifacts.MODULE.bazel`](../../../../bazel/artifacts.MODULE.bazel).

`intrinsics:extract_test` compares the table with Node 22's realm ([`reflect.mjs`](reflect.mjs)). The test lists the
expected differences: ES2025 features Node 22 lacks, later proposals and V8 extensions, and one V8 deviation.
