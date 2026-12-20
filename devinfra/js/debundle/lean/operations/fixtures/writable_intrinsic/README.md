# Moving a snapshot across a write to Object.defineProperty

These fixtures run the Operations CLI with `--host-promise ecmascript`.
Each module replaces `Object.defineProperty` with a function returning 7.
The driver imports the original and emitted entries in separate Node processes.

| Fixture and requested move                                                                     | Reference verdict on `f49508d3`     | Original → emitted export (JSON) |
| ---------------------------------------------------------------------------------------------- | ----------------------------------- | -------------------------------- |
| [Snapshot](snapshot/entry.mjs): move the read of `Object.defineProperty` to an imported module | accepted, up-to-stop, after-stop    | `7` → `{}`                       |
| [Direct call](direct/entry.mjs): move an independent constant, leave the call after the write  | accepted, all-outcomes, before-stop | `7` → `7`                        |

In both cases reference execution stops at the assignment. In the snapshot case the emitted module initializes `saved` **before** the assignment. The call now invokes the native method and returns its target object (`x` is non-enumerable), not 7. The direct-call control shows why the stop alone does not diagnose a changed export. The up-to-stop proof did not claim equivalence beyond the stop. The linked checker now removes the observation for a visibly assigned property before constructing a schedule proof. The snapshot move loses its justification. The independent constant still has one.

Run both CI regressions with

```sh
bbr test //devinfra/js/debundle/lean/operations:writable_intrinsic_direct_test --test_output=all
bbr test //devinfra/js/debundle/lean/operations:writable_intrinsic_snapshot_test --test_output=all
```

Both tests require either a refusal with no published tree or an emitted export matching the original. The checker recognizes top-level stores and deletions through a resolved ambient binding or a copied lexical binding. The [opaque fixture](opaque/entry.mjs) moves an alias and its snapshot across a call that replaces the property. A direct or aliased capture of `Object.defineProperty` crossing a potentially effectful unit also requires an independent proof; an opaque call can replace the method without a visible assignment in the module. General mutable host-object replay remains in the [publication-gate milestone](../../PLAN.md#publication-gates).
