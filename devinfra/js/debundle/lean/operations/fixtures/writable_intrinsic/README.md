# Moving a snapshot across a write to Object.defineProperty

The stock Operations CLI accepts both fixtures with `--host-promise ecmascript`.
Each module replaces `Object.defineProperty` with a function returning 7.
The driver imports the original and emitted entries in separate Node processes.

| Fixture and requested move                                                                     | Reference verdict on `f49508d3`     | Original → emitted export (JSON) |
| ---------------------------------------------------------------------------------------------- | ----------------------------------- | -------------------------------- |
| [Snapshot](snapshot/entry.mjs): move the read of `Object.defineProperty` to an imported module | accepted, up-to-stop, after-stop    | `7` → `{}`                       |
| [Direct call](direct/entry.mjs): move an independent constant, leave the call after the write  | accepted, all-outcomes, before-stop | `7` → `7`                        |

In both cases reference execution stops at the assignment. In the snapshot case the emitted module initializes `saved` **before** the assignment. The call now invokes the native method and returns its target object (`x` is non-enumerable), not 7. The direct-call control shows why the stop alone does not diagnose a changed export. This is a publication gap: the up-to-stop proof does not claim equivalence beyond the stop.

Run the control and the known failing regression explicitly:

```sh
bbr test //devinfra/js/debundle/lean/operations:writable_intrinsic_direct_test --test_output=all
bbr test //devinfra/js/debundle/lean/operations:writable_intrinsic_snapshot_test --test_output=all
```

Both tests require either a refusal with no published tree or an emitted export matching the original. The snapshot target is tagged `manual` until it passes that contract; it should fail today on the export comparison. See the [publication-gate milestone](../../PLAN.md#publication-gates).
