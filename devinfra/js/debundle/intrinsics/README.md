# ECMA-262 realm table

[`extract.mjs`](extract.mjs) reads the built-in object clauses of a pinned ECMA-262 `spec.html` (`@ecma262_spec`, ES2025):
every intrinsic's [[Prototype]], kind, own properties with attributes, function `name`/`length`, and the global
object's § 19 properties. It throws on any clause it cannot read.

[`lean.mjs`](lean.mjs) prints the result as rows. The types live in the committed
[`SpecRealm/Basic.lean`](../corejs/Runtime/ECMAScript/SpecRealm/Basic.lean). Bazel generates the rows,
`SpecRealm/Table.lean`, at build time (`//devinfra/js/debundle/corejs:runtime_ecmascript_spec_realm_table_source`). They are not committed.

The same extractor generates `Value/IntrinsicCatalog.lean` (`corejs:value_intrinsic_catalog_source`).
It gives each object row a Lean name, such as `IntrinsicIdentity.«%Object.create%»`. Misspelling one in a dispatch
pattern is a compile error. Row numbers are local to the build; recordings use the spec spellings.
[`HeapTest.lean`](../corejs/Runtime/ECMAScript/SpecRealm/HeapTest.lean) checks the two tables agree.

`intrinsics:extract_test` compares the table with Node 22's realm ([`reflect.mjs`](reflect.mjs)). The test lists the
expected differences: ES2025 features Node 22 lacks, later proposals and V8 extensions, and one V8 deviation.

## Globals of a page

[`window.mjs`](window.mjs) prints the globals that `window` in the
[`host` section](../cli/README.md#host-section) promises. Web IDL (`@webref/idl`) says what a page's Window exposes and
[web-features](https://web-platform-dx.github.io/web-features/) which of it is Baseline "widely available". It leaves out
globals that need a secure context, values that differ between pages, and `localStorage` and `sessionStorage`, whose
getters throw if the page may not use storage. The package versions in `package.json` are exact, because an update can
add globals and so change verdicts.

`integration/browser_modules:standard_window_test` checks the names and types in Chromium.
