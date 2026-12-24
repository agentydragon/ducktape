# Which schedule rules still decide something

Measured on `60b04602a` for the move to
[one two-run check](../../cli/ALGORITHM.md#design-updates). A temporary build
recorded the first rule to accept each statement or move, and could switch
rules off by name. It covers 48 places where the checker tries a rule. Four are
general: statement summaries, the two moves built on them, and the same-order
check. The other 44 are older, more specific rules.

## Real splits

| Split                                   | Guarantee      | Older rules that fired   |
| --------------------------------------- | -------------- | ------------------------ |
| Tana web and desktop (private)          | `all-outcomes` | None                     |
| Excalidraw, 141 owners                  | `all-outcomes` | None                     |
| Excalidraw, 392 owners, 2 host promises | `up-to-stop`   | 4, for 13 of 2,002 moves |

The first two rows keep every statement in source order (`proofRoute: ordered`),
so no move is checked. Tana web is still accepted with all 48 places switched off.
These splits show no regression risk for `all-outcomes`, but they also give the
new algorithm no `all-outcomes` moves to test against.

In the large Excalidraw split, summaries handle 1,989 moves. The other 13 are
declarations with no summary: nine `new` expressions, a property read, a binary
expression, a method call and an object literal. Two older rules are enough for
the same verdict: `MachineCollection.check?` and `localWindow?`. Switching off
`MachineCollection.check?` alone makes the checker refuse the split.

## Tests

187 tests under `cli` and `integration/library_splits`, without lint and axiom
tests:

- 23 of the 44 older rules never fire. With all 23 off, every test passes.
- With all 44 off, 21 tests fail.

Each rule that fired was then switched off alone, on those 21 tests:

| Rule                                                             | Tests that fail |
| ---------------------------------------------------------------- | --------------- |
| Private reset (`LinkedExchange.reset?`)                          | 3               |
| Array spread (`MachineDenseSpread.arrayBudget?`)                 | 2               |
| Regular expression (`MachineRegExp.row?`)                        | 1               |
| `HostRotation.class?`                                            | 1               |
| `MachineClosedExpression.check?`                                 | 1               |
| `MachineCollection.check?`                                       | 1               |
| `MachineCollection.complete?`                                    | 2               |
| `MachineFreeze.check?`                                           | 1               |
| `MachineSymbol.check?`                                           | 2               |
| `advance?` for one call                                          | 2               |
| `dependentWrite?`                                                | 1               |
| Enum window (`OrdinaryEnum.site?`)                               | 1               |
| `insert?`                                                        | 2               |
| `frameLaw?` after a completed prefix                             | 1               |
| `interval?`, `HostFree.budget?`, `MachineDeclaration.scalar?`    | 0               |
| `allocation?`, `localWindow?`, `outsideRegion`, `suppliedReads?` | 0               |

A zero means that another rule takes over, not that the whole group can go.

**Only the first three rules keep `all-outcomes` in any test.** Without one of
them, its tests drop to `up-to-stop`. The new algorithm must cover these three
cases before the old rules can go:

1. a private reset next to a call that may reach the host,
2. an array spread under `native-array-iteration`,
3. a regular expression literal.

## Rules that never fire

- **Statements:** `MachineDeclaration.{function?,literalObject?,baseClass?,derivedClass?}`,
  `MachineObject.check?`, `MachineOwnWrite.check?`, `MachineLiteralBudget.check?`,
  `MachineDenseSpread.sparseBudget?`, `MachineStringAppendPlacement.retained?`,
  `ArithmeticPlacement.row?`, `DenseDecision.record?`, `Statement.capture?`,
  `MachinePrefix.hoisted?`, and `MachineNestedArray.plan?`, `MachineFactory.plan?`
  and `MachineDerived.plan?` in `completionStep?`.
- **Moves:** `DenseDecision.aligned?`, `propertyInterval?`, `regionPair?`,
  `acrossReading?`, `computed?`, `privateStep?`, `acrossSharedReads?`.

Another caller may still use the same function: `MachineNestedArray` also
serves `prepareAllocation?`. Checker unit tests that call a rule directly are
not counted. Before deleting a rule, check its callers and compare running time.
