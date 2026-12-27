# Where import reordering stops

At `4a53791b`, all four minified [library specs](../integration/library_splits/)
passed `--equivalence-only`. The emitted entries passed the same public API checks
as their inputs. **No construct blocked these layouts.** Common statement runs
need no summaries.

To expose crossings on those same entries, [try](../integration/library_splits/refusals.mjs)
each adjacent swap in the entry's `imports` once. Keep the owners, selectors,
`import_order`, and host promises fixed. Dependencies can make a swap a no-op.
The diagnostic publishes each provisional layout with `--equivalence-only`
before running it, two at a time per library. It skips refusals and counts
unchanged module evaluation orders separately. Each [Node comparison](../integration/library_splits/public_surface.mjs)
checks ordered own keys and descriptors on the namespace, data exports and
their prototypes (including Acorn's `Parser.prototype`). It skips getter
results and [function name spellings](../cli/SPEC.md#acceptance).
For the original, baseline split and every published swap, a separate fresh
Node process [calls the public API](../integration/library_splits/smoke.mjs).
Each split must match the original's result. A caught error reports its
name and the first line of its message.

| Entry  | Provisional | Refused: memory | Refused: order |
| ------ | ----------: | --------------: | -------------: |
| Acorn  |          14 |               7 |              3 |
| Lodash |         102 |               0 |              0 |
| Semver |          47 |               0 |              0 |
| Zod    |          21 |               1 |              0 |

The 11 refusals in 195 trials named 13 distinct stops. Count both orders in
`refusal.scheduleFailure` once per source range and obstacle, across trials:

- Acorn: 9 `unsummarized` (6 prototype reads, 1 prototype method assignment,
  2 object literals with `new`); 2 host references (`RegExp`, `Object`).
- Zod: 1 `unsummarized` helper call; 1 host reference (`Error` in an `in` expression).

[Stop attribution](../checker/Compare/Refusal.lean) identifies a whole statement.
It cannot distinguish a missing summary rule from lost memory. For Acorn, first
trace which prototype reads still have known receivers. The two construction
sites are candidates for local `new` support; this count cannot predict how
many swaps it would unlock.

```bash
p=//devinfra/js/debundle
bbr test --test_output=all "$p/integration/library_splits:"{acorn,lodash,semver,zod}_refusals
bbr test "$p/cli:construct_crossings_test"
```

The [synthetic comparisons](../cli/tests/scheduling/construct_crossings_test.mjs)
run each order in a fresh Node process. They include a getter that throws after
an alias write and a queued reader that observes the last write. Agreement on
one run cannot establish equivalence for every host.

The CLI check requires publication and a matching emitted entry for all 15
independent moves. At `4a53791b` the checker refused all 15 despite matching
Node observations. The check also requires refusal of the 17 moves where
the Node observations differ.
