# Strict lodash-es startup boundary

`//devinfra/js/debundle/integration/library_splits:lodash_split_test`
applies the [hand-written spec](config.yaml) to the complete minified bundle.
The **strict run** currently checks a refusal. The move proves all outcomes, but the
reference world stops at `Function.prototype.toString`. Builtin source text
is implementation-defined. The strict run produces no startup certificate or files.

The strict run selects `ecmascript`, `ecmascript_global` and permission to compile
strings, so a Function constructor can recover the isolated global object.
It explicitly requires `global`, `self` and the `__core-js_shared__` property
to be absent. A fresh VM runs the original entry and checks these conditions
at entry and exit, then compares public API results with the ordinary import.
These samples do not establish continued absence or supply source text to
the checker.

The separate `--equivalence-only` run checks all modeled outcomes before
publishing the same layout. The test loads its entry, requires multiple
modules in the graph and compares `chunk` and `groupBy` results with the
original in Node. This run has no startup certificate because the reference
host still stops at `Function.prototype.toString`.

The equivalence-checked output recovers 103 of 470 named functions. A separate comparison
against the [source map](https://app.buildbuddy.io/invocation/566bb557-b9db-4731-8b55-67fbd267c64d)
matched all 103 to their upstream root files, including the leading underscores
on private helpers. Emitted paths use lowercase names. This is partial recovery:
the bundle draws on 602 sources. Eager initialization, aliases, prototype
assignments and closures that need private entry bindings remain in the entry.

A normal run requires support for the source inspection in that same
realm. Later obstacles, including clock reads, remain untested on this
path.
