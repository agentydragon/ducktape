# How the checker compares two statement orders

A split runs the same statements as the original program, in a different order. The checker runs both orders side by
side and proves that they do the same. There is one algorithm, one pass over each order, and one guarantee,
`all_outcomes`. No rule looks at the form of a statement. Terms: [glossary](../docs/glossary.md).

## What an accepted split guarantees

`P` is the original linked program and `Q` the split one. For every host world `w` that keeps the promises named in the
verdict, every display `d` and every step bound `n`:

```text
beforeJobs w d n P         = beforeJobs w d n Q
Machine.runProgram w d n P = Machine.runProgram w d n Q
```

The results include memory, output, pending jobs, throws, stops and running out of steps. Both entries export the same
cells. This is [`Certified`](../checker/Checker/Relational/Certify.lean). [SPEC](SPEC.md#acceptance) says what else must
hold before files are published.

## The comparison

1. **Line up.** [`certify`](../checker/Checker/Relational/Certify.lean) checks that both programs link to the same
   memory, export the same cells, and run the same statements in the same scopes.
2. **Follow.** Each order advances on its own through the statements the model can run without outside code. Each such
   statement gets a [summary](../checker/Checker/Machine/Footprint/Summary.lean): what it reads, what it writes,
   whether it throws, and how many steps it needs. Summaries in a row compose into one
   [`Effect`](../checker/Checker/Relational/Effect.lean).
3. **Synchronize.** A statement that the model cannot run, such as a call to an unknown function, stops both orders.
   Both must stop at the same statement, with equal memory and equal steps left. Then whatever it does, it does the same
   in both. [`Product.lean`](../checker/Checker/Relational/Product.lean) compares the composed effects there.
4. **Forget.** An unknown statement may change everything it can reach.
   [`Known`](../checker/Checker/Machine/Footprint/Known.lean) keeps memory that has not
   [escaped](../checker/Checker/Machine/Footprint/Visible.lean). A binding that may have changed gets a
   [symbol](../checker/Checker/Machine/Footprint/Symbol.lean), such as "`x` after statement 4". It can be copied but not
   inspected.
5. **Repeat** until both orders end or throw.

Statements between two synchronization points need not commute in pairs, because whole effects are compared. Nothing
searches for a sequence of swaps, so a refusal does not depend on search order.

### Example

```js
const a = {};
const b = [];
start(a);
const c = 1;
```

Both `b, a, start(a), c` and the original order reach `start(a)` with the same two objects, so the split passes even
though nobody knows what `start` does. Moving `c` ahead of `start(a)` is refused. If `start` throws, `c` is set in one
program and not in the other.

### Allocation

Each statement allocates in its own region, so an object has the same address in both orders. No renaming of addresses
is needed.

## Host promises

A read that the host answers, such as the global `Object` or `typeof window`, stops the checker unless the spec's
[`host` section](README.md#host-section) names the answer. Every promise lapses at the first unknown statement, because that statement could replace the global. The
verdict lists the promises given in `hostPromises`. `hostPromisesUsed` says whether the proof needed any.
[Promise list](README.md#host-promises)

The model holds built-in objects such as `Object.prototype` in memory with their standard content. Only `ecmascript`
leads a program to one of them, and it promises that content too. An unknown statement can change them, so the checker
forgets them there. If a promise was given, the verdict [warns](README.md#host-promises) which statement that is.

## Refusals

A refusal means that the checker cannot prove the orders equal. They may still be equal.
[`Refusal`](../checker/Checker/Relational/Refusal.lean) says how the programs could differ:

| `why`     | Meaning                                                                       |
| --------- | ----------------------------------------------------------------------------- |
| `order`   | Two unknown statements would run in a different order.                        |
| `memory`  | An unknown statement would see different memory, or the final memory differs. |
| `lost`    | The comparison needs content that an unknown statement may have changed.      |
| `throws`  | The orders do not throw the same error at the same point.                     |
| `steps`   | The memory is equal, but one order needs more steps.                          |
| `scope`   | The programs do not run the same statements in the same scopes.               |
| `exports` | The entry exports other names or other cells.                                 |
| `work`    | The checker's own bound on work ran out.                                      |

The verdict puts this in `refusal.scheduleFailure`: `why`, `binding`, the two `swapped` statements, and for `original` and
`candidate` the statement reached and its `obstacle`. `onlyOriginal` and `onlyCandidate` list the statements that one
order has already run. `units` maps every ID to its source, and `candidateOrder` is the whole order that was checked.

What to do about one:

- Keep the moved statement on its side of the statement it cannot pass. Importing modules in the order in which their
  code appeared in the bundle removes most crossings. Leftover code also belongs in its original place, not at the end.
- If the obstacle is a host read, the refusal may name the lines of the
  [`host` section](README.md#host-section) that answer it, also in `missingHostLines`. The checker found the smallest
  addition of `builtins` and `globals.X: absent` (for `typeof X`) under which it can follow the original order to that
  statement. It does not know whether they are true of your host. The move can still be refused for another reason.
  [Test](tests/selectors/host_section_test.mjs)
- If the obstacle is a call or an unsupported construct, see [the steps not built yet](../plans/checker_steps.md).

## Where the code is

| Part                                  | Code                                                                          |
| ------------------------------------- | ----------------------------------------------------------------------------- |
| Comparison of whole programs          | [`checker/Checker/Relational/`](../checker/Checker/Relational/)               |
| Summary of one statement              | [`checker/Checker/Machine/Footprint/`](../checker/Checker/Machine/Footprint/) |
| Graph moves, readback, startup        | [`Graph.lean`](../checker/Checker/Graph.lean)                                 |
| Refusal in the verdict                | [`Schedule/Report.lean`](../checker/Checker/Schedule/Report.lean)             |
| Accepted and refused pairs, explained | [`OrdersTest.lean`](../checker/Checker/Relational/Test/OrdersTest.lean)       |

To let the checker follow a new kind of statement, extend the
[interpreter](../checker/Checker/Machine/Footprint/Interpreter.lean). It must return a summary with its proof. The
comparison needs no change.

## Limits by design

- **The whole memory is compared,** including objects that nothing can reach any more. A temporary object therefore
  cannot cross an unknown call, although no code could tell.
- **Steps are compared.** At an unknown statement both orders must have the same number of steps left.
- **Startup only.** The guarantee covers module evaluation and the jobs it queued. It says nothing about calls that a
  client makes later. [Later calls](../plans/checker_steps.md#later-calls)
