# A separated const writer changes the stored closure

**Rejected candidate `44972e481b6ea4931ad6e0117b3b0c4b757faa6e` (unmerged).** The production planner at `f3ef82896b73eae3818c90445e75b025095cef9e` correctly refuses the move. The [original counterexample](https://app.buildbuddy.io/invocation/1cce0d38-6d49-435f-a847-8230b2c90d9b) showed why the candidate's acceptance was unsound.

## Reproduce

```sh
bbr test --test_output=all //devinfra/js/debundle/lean/operations/debug/const_writer:raw_closure_test
```

The manual [Lean test](RawClosure.lean) uses the [literal](../../fixtures/cli/bindings_initialized/literal.mjs) and [callback](../../fixtures/cli/bindings_initialized/effect.mjs) inputs. It reconstructs the [writer-only move](../../fixtures/cli/bindings_initialized/modules/main/writer.yaml) directly by unit ID, prints both modules in a temporary directory and reparses the emitted bytes. The witness is independent of the planner's current verdict.

| Check               | Expected result for both inputs                                                                                                                                                                  |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Ownership           | Unit 0 stays in `entry.mjs`. Unit 1 moves to `main/writer.mjs`. The entry re-exports `write`.                                                                                                    |
| Native resolver     | The writer assigns to imported `initial`. The written-import check rejects it.                                                                                                                   |
| Raw CoreJS readback | Unit placement passes. Exact program equality and statement preservation fail.                                                                                                                   |
| Normal startup      | Both runs complete in the same admitted ECMAScript world. The same exported `write` cell leads to code assigning to `.var "initial"` in the source and `.frozen "initial"` in the reread output. |

The difference exists **before anyone calls `write`**. Both literal assignments can throw `TypeError` and leave `initial` at 1. Every [machine equivalence strength](../../../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean) requires the same full normal state. Determinism makes the two observed closure targets a counterexample even if the executions use different fuel bounds.

The rejected candidate removed the write from the resolver report in `WriterSite.remaining` and rewrote `.frozen` to `.var` in `WriterSite.reconcile` before comparing programs. Its proof covered the rewritten program. This test installs templates on the raw decoder result.

## When the lowering changes

For an accepted split, check the resolver report, declaration sites, exact decoded program and reinstalled state on the same emitted tree. A common lowering needs a proof for both complete linked programs, including the captured immutable cell and when it becomes initialized. Check the unsplit and [co-moved](../../fixtures/cli/bindings_initialized/together.yaml) layouts too. Keep mutable bindings, writes before initialization and callback effects as separate boundaries. A proof for a literal assignment alone cannot cover them.
