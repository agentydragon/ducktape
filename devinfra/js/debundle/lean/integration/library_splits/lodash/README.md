# Strict lodash-es startup boundary

`//devinfra/js/debundle/lean/integration/library_splits:lodash_split_test`
requests the `arrayMap` and `baseSlice` move on the entire pinned bundle.
The **strict run** currently checks a refusal. The move proves all outcomes, but the
reference world stops at `Function.prototype.toString`. Builtin source text
is implementation-defined. The strict run produces no startup certificate or files.

The strict run selects `ecmascript`, `ecmascript-global` and permission to compile
strings, so a Function constructor can recover the isolated global object.
It explicitly requires `global`, `self` and the `__core-js_shared__` property
to be absent. A fresh VM runs the original entry and checks these conditions
at entry and exit, then compares public API results with the ordinary import.
These samples do not establish continued absence or supply source text to
the checker.

A **placement-only preview** uses the same input and move in a separate
directory. The test loads its entry, requires multiple modules in the graph
and compares `chunk` and `groupBy` results with the original in Node.
It checks that the preview has no startup certificate.

A normal run requires support for the source inspection in that same
realm. Later obstacles, including clock reads, remain untested on this
path. See the [publication gates](../../../operations/PLAN.md#lodash-publication-gates).
