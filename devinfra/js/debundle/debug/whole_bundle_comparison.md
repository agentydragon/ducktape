# Whole-library split comparison

All four unchanged inputs and specs gave all-outcomes equivalence splits
at both 4de26da28e07ef2c093faf4adf960caa4a343757 and
6f0f5cb1de626d229be5a2fb28b437b7c5ed6ece. Node loaded the published
entry and exercised its public API against the original. The counts include
the entry and only its reachable modules. They do not measure recovered
source files.

| Library | Modules | Equivalence ms, old → new | Startup ms, old → new | Startup outcome on both |
| ------- | ------: | ------------------------: | --------------------: | ----------------------- |
| SemVer  |      49 |               1333 → 1035 |             896 → 739 | certified               |
| Acorn   |      26 |               1442 → 1525 |           1087 → 1364 | certified               |
| Zod     |      98 |               2392 → 4071 |           3846 → 4033 | certified               |
| Lodash  |     104 |               1565 → 1299 |           1132 → 1353 | refused                 |

Run with the same test driver on each checkout. Omit the last flag to
exercise the startup checks. Look for `REAL_SPLIT` in each test log.

```bash
bbr test -c opt --test_output=all --nocache_test_results --keep_going \
  //devinfra/js/debundle/integration/library_splits:{semver,acorn,zod,lodash}_split_test \
  --test_arg=--equivalence-only
```

The driver times one CLI run through verdict parsing, including process
startup, checking and any publication. Compilation, Node comparisons and
the separate Lodash placement preview are outside this interval. These are
single samples on shared workers. The revisions also span publication
receipts (#28451) and linked inputs (#28461). Neither the Zod delta nor the
other timings isolate a checker change.

| Run         | Old                                                                               | New                                                                               |
| ----------- | --------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| Equivalence | [test](https://app.buildbuddy.io/invocation/4ae4e50c-c08b-43ef-bb4b-fef188eb4f7d) | [test](https://app.buildbuddy.io/invocation/7be70667-b709-49f2-829e-e925a8cd67d3) |
| Startup     | [test](https://app.buildbuddy.io/invocation/eecf43fa-9f23-4b6b-b1ac-e785283d4671) | [test](https://app.buildbuddy.io/invocation/d2fcbf52-1de8-4449-9f27-0c7f8b262537) |

The old runs used a detached checkout. The remote runner fetched the newer
base and applied the patch back to the older tree with the test driver.
The commit displayed by the test invocation alone misses that distinction.
See the runner logs for [equivalence](https://app.buildbuddy.io/invocation/77737b49-3173-45af-a416-e2f97aab8609)
and [startup](https://app.buildbuddy.io/invocation/6991a38b-0a74-4c51-b768-2968775029cc).

Lodash startup stops at position 90 on both revisions. The reference
world cannot answer `Function.prototype.toString` for
`Object.prototype.hasOwnProperty`. No files or startup certificate come
from that run. The test's placement preview is a separate smoke check.
Only the equivalence run contributes the 104 modules above.

## Adjacent import requests

The [old](https://app.buildbuddy.io/invocation/096abe82-6d16-403b-9bda-542089912a34)
and [new](https://app.buildbuddy.io/invocation/1e330da8-10bd-4a4f-8d9d-fd9fb0c7eebe)
`{acorn,lodash,semver,zod}_refusals` targets each tried 195 swaps.
189 published and passed public surface and API comparisons: 146 changed
module evaluation order and 43 kept it. Both revisions refused the same six.

The six reports cite `RegExp` or `Error` even though both specs already
declare `ecmascript`. These names come from `stopAt` running one statement
in the probe world without host promises. They do not identify a missing
spec line. For Acorn the two orders had already run the same set of
statements and disagreed on an object. The old message left the list in
"Cannot prove that may move past" blank.

A [Node comparison](https://app.buildbuddy.io/invocation/a8bf6744-8bac-469b-9a9a-0080a0e25050)
used the baseline equivalence output. In a fresh process a driver imported
the entry's dependencies in the proposed order, then re-exported the
unchanged entry. This diagnostic never published a refused layout. In all
five Acorn cases the first changed row of the public surface was a key on
`Parser.prototype`. Moving the assignments changes observable insertion order.

| Swap | Original key   | Key at the same index after swap |
| ---- | -------------- | -------------------------------- |
| 14   | parseTopLevel  | toAssignable                     |
| 15   | toAssignable   | initialContext                   |
| 17   | checkPropClash | raise                            |
| 18   | raise          | enterScope                       |
| 19   | enterScope     | startNode                        |

Zod swap 1 matched the sampled public surface. Statements 41 and 104
inspect the presence or value of `Error.captureStackTrace`. ECMAScript
does not guarantee that nonstandard property's descriptor. In the
[standalone test](../cli/tests/selectors/host_section_test.mjs), a
self-deleting getter makes the order of a read and an `in` check observable.
This adversarial setup illustrates the missing evidence; it is not the
unmodified Node host. To justify the move, first establish a stable
descriptor in the equivalence world and check that earlier code preserves
it. A startup-only Node snapshot cannot justify an all-outcomes move.
