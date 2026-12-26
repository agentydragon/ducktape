# Debundle experiments and proof history

Most results here describe prototypes that predate the current Debundle CLI.
They are evidence about those experiments, not guarantees of the current tool.
The current [CLI contract](../../cli/SPEC.md), [proof outline](../../cli/ALGORITHM.md)
and [CoreJS tests](../../model/README.md) are the maintained references.
The [translation validator](https://github.com/agentydragon/ducktape/tree/9495228163/devinfra/js/debundle/translation) and its [footprint analysis](https://github.com/agentydragon/ducktape/tree/9495228163/devinfra/js/debundle/effects)
were removed; the links lead to their last revision.
[`lowersplit`, `split_diagnostic` and `ordered_plan_move_census` were retired](https://github.com/agentydragon/ducktape/pull/22924).

## Historical checker scale

The old whole-plan checker replaced repeated list scans and closure recomputation
with indexed tables, then proved those algorithms equivalent to their simple
specifications. Its measurements are archived in [the experiment results at
commit `cc87e42`](https://github.com/agentydragon/ducktape/tree/cc87e424504d47d294eebf0541f431171deac525/devinfra/js/debundle/lean/experiments).
They do not measure the current CLI. Current scaling work belongs in the
[Debundle plan](../../plans/checker_steps.md).

## Library placement sweep

The retired placement sweep checked 2,892 splits of six public bundles. It found
cross-module assignments, observable initialization reordering, and an omitted
entry export. Regression coverage remains in current suites. The
[per-bundle results](https://github.com/agentydragon/ducktape/tree/cc87e424504d47d294eebf0541f431171deac525/devinfra/js/debundle/lean/integration/library_splits/results)
are historical.

## Historical Debundle end-to-end comparison

The old Rust debundler corpus paired bundles and specs with expected verdicts.
The experiment compared its diagnostic previews with Node; it did not validate
the current CLI.

| Historical outcome                                                | Cases |
| ----------------------------------------------------------------- | ----: |
| Both tools accepted and printed the same output                   |    69 |
| Both rejected: 8 atomic conflicts, 7 cycles                       |    15 |
| The old checker rejected; Rust accepted (6 ran, 1 failed to load) |     7 |
| The old checker accepted output that differed                     |     0 |
| Refusal-message cases                                             |     7 |
| Not run because the adapter could not translate the spec          |   103 |
| Direct `eval` or top-level `await`, refused by both               |     6 |

The comparison found two soundness gaps in the old front end, both fixed: a
`var` nested in a top-level block, and an entry export colliding with a glue
export. Current checks cover [block bindings](../../cli/tests/bindings/lexical_block_test.mjs)
and [entry export identity](../../cli/tests/corpus/corpus_emission_test.mjs).
The original corpus and adapter are in [Git history](https://github.com/agentydragon/ducktape/tree/606c71be8a/devinfra/js/debundle/cases).

## Historical ESTree and footprint measurements

An earlier Lean scan compared free names with `eslint-scope` on 3,767 real
statements. It missed no free names and misclassified no eager reads. All six
injected unsound mutants were caught; one conservative mutant was correctly
left unflagged. No real bundle exercised its unknown-node fallback; a
synthetic unknown node checked that it collected nested identifiers. The oracle
was only as strong as this corpus, and this did not prove the parser or current
analysis.

The old JavaScript front end also measured how many bundle units its CoreJS
lowering could represent. A unit was a top-level statement or one declarator
from a declaration list.

| Historical bundle                   |  Units |  CoreJS syntax |         Opaque |    Refused |
| ----------------------------------- | -----: | -------------: | -------------: | ---------: |
| Large web application, one chunk    |  9,707 |  4,071 (41.9%) |  5,595 (57.6%) |  41 (0.4%) |
| Second web application, 62 chunks   | 45,615 | 19,388 (42.5%) | 26,046 (57.1%) | 181 (0.4%) |
| Command-line application, 75 chunks | 35,009 | 11,929 (34.1%) | 22,702 (64.8%) | 378 (1.1%) |

Those runs represented 98.9–99.6% of units as modeled or opaque. The refusals
were `import()` (41, 179, 183) and `import.meta` (0, 2, 195). These counts came
from an older frontend and do not describe current linked lowering; see the
[current model coverage](../../model/README.md).

A separate retired `corejs --footprints` check passed on 9,708 statements
after blanking the bundle's import line. Its 41 opaque `import()` units were
faithful only if every split module stayed in the original chunk's directory,
so each relative specifier resolved to the same file.

## Historical translation-validator evidence

On one private 9,707-unit bundle, the old validator measured these effect and
ordering counts. The last row used an unreviewed table of 40 imports and was an
illustration, not a justified premise.

| Assumptions                            | Effect units | Ordering obligations | Analysis | Whole run |
| -------------------------------------- | -----------: | -------------------: | -------: | --------: |
| No optional premises                   |        2,059 |              865,930 |    114 s |     324 s |
| P3: no world-installed hooks           |        1,583 |              669,532 |    114 s |     288 s |
| P3 plus the unreviewed 40-import table |          730 |              344,781 |    132 s |     219 s |

An obligation was an effect-effect pair that ran in the opposite order. Under
P3, 1,583 effect units produced about 1.25 million pairs; 1,527 units ran
unknown code. One vendor import was reached by 511 units; 451 units read or
assigned a property on a value returned by the world, and 527 applied
decorators to a class or prototype.
These counts motivated the vendor-table and decorator plans of that validator,
but they do not justify assuming those helpers commute.

## CoreJS proof boundary

The historical order-preserving proof required a structurally valid plan and
footprints matching each statement's declarations and names. It showed that
the original and split models reached the same ending state for every world
when they ran the same statements in the same order. Scope agreement was the
substantive step: each import had to reach the binding for the declaration it
named, and a linked export had to be declared by its exporting module. The
proof did not establish that the parser or scope annotations described the
JavaScript source. The old [split proof](https://github.com/agentydragon/ducktape/tree/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS)
records the definitions and assumptions. Neither it nor the later structural proof
showed that extraction or parsing matches source.

A separate historical move theorem allowed inert declarations and certain
allocation-only statements to pass one another when neither read a name the
other declared. It covered normal endings only; it said nothing about throws
or unknown-code outcomes. Its allocation-only rule excluded static blocks,
effectful initializers, and class heritage.

The retired `ordered_plan_move_census` classified 3,136 of the large bundle's
9,707 units as inert and 3,606 as allocation-only: 6,742 units, or 69%. The
other 2,579 opaque units ran code. This measured the old syntax rule, not moves
proved by the current CLI.

Unsupported statements could be represented as opaque code run by a host
world. That proof trusted the scope analysis to list every name opaque code
could access. Node comparisons used hand-written scripts for the world, not
recordings of Node. Conditional frame lemmas did not derive their per-request
condition from JavaScript footprints, so they certified no extra real-bundle
moves: a callback reachable through an escaped object can still touch a
protected binding. The source-only diagnostic also did not prove that emitted
files matched the plan it checked. The current CLI's stronger guarantee and
its trust boundary are in the [maintained proof outline](../../cli/ALGORITHM.md#what-an-accepted-split-guarantees).

## Related work

The [ESMeta probe](esmeta.md) records a failed attempt to evaluate an emitted
module graph at ESMeta 0.8.2; its module loader was a no-op at the tested
revision. Earlier survey notes named ES5-era work (JSCert, KJS, λJS/S5, and
JaVerT) but did not find module semantics; that survey was not rechecked.
[`autoform`](https://github.com/mbhatt1/autoform) mapped code through Joern's
code property graph, a different goal. The [CompCert validator paper](https://xavierleroy.org/bibrefs/Tristan-Leroy-scheduling.html)
and [verified hash-consing work](https://hal.archives-ouvertes.fr/hal-03200774)
were references for the checker architecture. Current ECMAScript test coverage
is described in [CoreJS differential coverage](../../model/README.md#test262-execution).
