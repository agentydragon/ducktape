# Object spread from Zod #52

The test pins the full Zod bundle and extracts the exact `normalizeParams`
function at original ordinal #52. It runs the function and a projection of
the spread branch in Node. Both skip nonenumerable properties, include symbols,
preserve each getter's receiver, and stop on the first thrown value. The
returned `error` closure reads the current value from the original object.

Reversing the spread and override fields replaces the closure with the
original error field. The test records the full source-classification result
separately.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:zod_object_spread_test --test_output=all
```
