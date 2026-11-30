# Zod utility hoists in a two-file ESM cycle

The fixture pins the shipped `v4/core/util.js` and copies `joinValues` and
`stringifyPrimitive` from original ordinals #8 and #45. A two-file projection
keeps the original two dependency requests and supplies controlled witnesses
for the remaining bodies.

Node compares the original projection against a reference with both hoists in a
helper, re-exported at the original route. Both preserve the public namespace
and return the same callable result. Starting from the other cycle root
raises a `ReferenceError` before `globalConfig` initializes. Importing the
wrong cell also raises a `ReferenceError` through the previously successful root.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:zod_util_cycle_test --test_output=all
```
