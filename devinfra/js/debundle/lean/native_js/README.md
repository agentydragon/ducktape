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

`native_js object-spread-sites FILE` reports UTF-16 ranges for brace expressions
with a spread and for each of their direct members. Ranges exclude separators
and use an exclusive end. This syntax-only query runs before resolution, so it
can include cover grammar later interpreted as a destructuring target.

The differential test compares the annotated nodes, source ranges, bindings
and captures against the pinned Acorn and ESLint frontend. It uses the
existing minified Excalidraw build, the bundled Acorn and SemVer libraries,
operations fixtures, and targeted positive and negative cases. Binder numbers are compared modulo renumbering.
The reference scope traversal also visits dynamic import options so references
in those expressions participate in comparison.

`operations` uses this frontend for entry modules, dependencies, stand-in
summaries and staged output. Resolved placements check the SHA-256 of the
bytes being parsed. The parser targets the project's module inputs and has
partial coverage of ECMAScript early errors.

The Unicode identifier ranges and regular-expression property aliases are
generated from the pinned Acorn. Regenerate and check both after changing the pin.

```sh
bb run //devinfra/js/debundle/lean/native_js:update_unicode_tables -- --write \
  "$PWD/devinfra/js/debundle/lean/native_js/NativeJs/Unicode.lean" \
  "$PWD/devinfra/js/debundle/lean/native_js/NativeJs/RegExp.lean"
bbr test //devinfra/js/debundle/lean/native_js:unicode_tables_test
```

`native_js constructor-sites FILE` reports the syntax positions of all constructor
expressions in a physical module. Each row has the file-local Operations unit
ordinal, the occurrence within that unit (both zero-based), the UTF-16 offset
of the `new` keyword, and its one-based line and UTF-16 column. Nested captures
appear in lexical order. Reading the original and emitted files separately
gives their physical presentations; the emitted unit ordinal is **not** an
original unit ID. A placement check still has to establish the correspondence,
and call dispatch has to establish whether the constructor is the realm's Error.
