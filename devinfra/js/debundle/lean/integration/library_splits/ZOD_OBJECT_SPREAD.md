# Object spread and overrides

[Operations moves both functions](zod_object_spread_test.mjs) in a
[small module](object_spread.mjs) and the test calls them through the original
and emitted entry points. An index getter deletes a later property and adds
a new one. The spread skips both, copies an enumerable symbol and stops if a
getter throws. When the override follows the spread, its closure reads the
current error. Reversing the fields copies the original error value instead.

The [Zod API check](smoke.mjs) exercises a custom string error on the full
bundle and its emitted entry.

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:{zod_object_spread_test,zod_split_test}
```
