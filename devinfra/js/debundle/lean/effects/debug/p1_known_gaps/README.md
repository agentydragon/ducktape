# P1 regressions

The five original wrong accepts are checked in [the regular cases](../../cases.mjs):
a computed mutator, spread forwarding, a copied intrinsic in skipped code,
a definition on the global object and a read of `RegExp.$1` after a match.
The [generated cases](../../../translation/testing/gen/implicit_calls.mjs)
also exercise these families, requiring both the divergent reorder to be
refused and the independent literal swap to be accepted.

Run `bbr test //devinfra/js/debundle/lean/effects:effects_cases_test //devinfra/js/debundle/lean/effects:effects_generated_known_gaps_test`.
The [premise](../../README.md#premises) still applies beyond visible accesses.
