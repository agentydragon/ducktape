# Moving primitive expressions across a marker

Run `bbr test //devinfra/js/debundle/operations:corpus_arithmetic_test`.
The [test](../../../tests/corpus/corpus_arithmetic_test.mjs) requests the same owners
for each input: `marker` stays in the entry and `local` and `moved` go
to [values](modules/main/values.yaml). The entry must retain both exports.

| Input                                                           | Expected exports `[marker, moved]` |
| --------------------------------------------------------------- | ---------------------------------- |
| [Unary minus](negative_zero.mjs)                                | `[-0, 11]`                         |
| [Addition assigned to a string variable](string_assignment.mjs) | `[42, "11"]`                       |
| [NaN passed to an identity function](nan_argument.mjs)          | `[13, NaN]`                        |
| [String passed to a doubling function](string_argument.mjs)     | `[13, "88"]`                       |

The [baseline](https://app.buildbuddy.io/invocation/14bdcafd-a202-4429-abf3-fad38a1c737f)
refused all four. Compare the actual values with strict assertions in Node.
JSON would lose the sign of zero and turn NaN into null.

With [a snapshot](snapshot.mjs) the same move would change the marker
from `"1"` to `"11"`. The other controls [request the entry](modules/backedge/values.yaml)
because they read its marker. Moving the [negation](early_negation.mjs),
[argument](early_argument.mjs) or [call with a capture](early_capture.mjs)
ahead of the marker would throw a ReferenceError.
