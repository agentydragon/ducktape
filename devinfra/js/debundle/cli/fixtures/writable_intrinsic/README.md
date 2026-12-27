# Moving a snapshot across a write to Object.defineProperty

These fixtures run the Debundle CLI with `builtins: [ecmascript]` in the [`host` section](../../README.md#host-section).
Each module replaces `Object.defineProperty` with a function returning 7.
The driver imports the original and emitted entries in separate Node processes.

- [Snapshot](snapshot/entry.mjs): moving the read of `Object.defineProperty` into an imported module would run it before the
  assignment. The original exports `7`; the wrong split exports `{}`.
- [Direct call](direct/entry.mjs): an independent constant may move while the call stays after the write. Both export `7`.

The reference realm records the write. A fresh lookup now returns the replacement, while a saved function keeps its identity.

Run both CI regressions with

```sh
bbr test //devinfra/js/debundle/cli:writable_intrinsic_direct_test --test_output=all
bbr test //devinfra/js/debundle/cli:writable_intrinsic_snapshot_test --test_output=all
```

Both tests require either a refusal with no published tree or an emitted export matching the original. The checker cannot follow the assignment, and no host promise survives a statement it cannot follow. The [opaque fixture](opaque/entry.mjs) moves an alias and its snapshot across a call that replaces the property.
