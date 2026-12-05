# Native JavaScript frontend

The frontend reads JavaScript module source into lean-debundle's existing typed
syntax. The lexer tracks UTF-8 byte positions for diagnostics and UTF-16
ranges where the checker or printer indexes the original source. Recursive
descent handles statements and declarations, and precedence parsing handles
expressions. The parser requests a regular-expression lexical goal at an
expression head and a template goal after each interpolation.

The resolver collects declarations before visiting references. It reports
module and local binding identities, imported bindings, writes to imports and
captures in callable bodies. It refuses direct `eval` because name resolution
through evaluated code requires information beyond the parsed module.

The standalone executable runs the native frontend. Its JSON output is an
inspection and test interface using the checker's annotated AST encoding.
In-process Lean callers can use `NativeJs.parse` followed by `NativeJs.resolve`.

```sh
bb run //devinfra/js/debundle/lean/native_js:native_js -- parse /path/to/entry.mjs
bb run //devinfra/js/debundle/lean/native_js:native_js -- parse-with-import-writes /path/to/entry.mjs
bbr test //devinfra/js/debundle/lean/native_js:differential_test
```

The differential test compares the annotated nodes, source ranges, bindings
and captures against the pinned Acorn and ESLint frontend. It uses the
existing minified Excalidraw build, the bundled Acorn and SemVer libraries,
operations fixtures, and targeted positive and negative cases. Binder numbers are compared modulo renumbering.
The reference scope traversal also visits dynamic import options so references
in those expressions participate in comparison.

Set `SPLIT_PROOF_JS_FRONTEND=native` when running `operations` or `lowersplit` to
load JavaScript source directly into the checker’s typed syntax. This covers
entry modules and full dependency reads. Resolved placements still check the
SHA-256 of the bytes being parsed. Acorn remains the default and can be selected
explicitly with `SPLIT_PROOF_JS_FRONTEND=acorn`.

Both modes accept annotated ESTree JSON snapshots where the splitter accepts
them today. The Node frontend also handles printing, output checks, and
opaque stand-in summaries. The native parser targets the project's module
inputs and has partial coverage of ECMAScript early errors.
