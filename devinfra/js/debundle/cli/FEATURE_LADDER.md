# Ordinary JavaScript splits

Each case asks whether one fixed, handwritten YAML layout preserves the
behavior of a small static ES module. Start with the simplest feature that
distinguishes two layouts. Reuse the source when only ownership changes.

- Use [runSpec](cli_fixture.mjs) with renaming off. Require certified startup
  and all-outcomes equivalence for safe layouts. Run the same public
  observation in Node on the source and the emitted entry. Use fresh
  instances when the observation mutates state.
- For an unsafe layout, explain which value, exception or write would change.
  Check the failure category and require no output. Avoid matching unit
  numbers, proof steps or exact diagnostics.
- Keep unsupported safe layouts below with the result they should produce.
  Add the positive test when implementing the missing behavior.

## Coverage

Run each group with `bbr test //devinfra/js/debundle/cli:corpus_<group>_test`.

1. [literals](tests/corpus/corpus_literals_test.mjs): Extract a discarded number from the start,
   across another number, or across constant initializers and a read. Move an
   independent string constant, or a numeric constant and its reader in order. Moving only the reader would access an uninitialized binding.
2. [declarations](tests/corpus/corpus_declarations_test.mjs): Preserve an early snapshot of
   a hoisted `var` as `undefined`. A hoisted function can read a `let` after
   initialization. Advancing the initializer changes the first snapshot;
   advancing the call makes the second read throw.
3. [arithmetic](tests/corpus/corpus_arithmetic_test.mjs): Move a mutable binding and its
   snapshot across an independent product. In the
   [full layout](fixtures/cli/arithmetic_order/independent.yaml), the product
   stays 42, the snapshot stays 10, and the assignment and final balance are
   both 15. Moving the write ahead of the snapshot changes that read;
   extracting the binding without its writer leaves an assignment to an import.
   The [primitive layouts](fixtures/cli/arithmetic_primitives/) exercise
   signed zero, string assignment and calls with a computed NaN or a
   string. Advancing the write across a snapshot changes its value.
   An earlier argument, negation or captured read can hit the temporal
   dead zone.
4. [functions](tests/corpus/corpus_functions_test.mjs): Swap two independent function
   owners and run the caller from the entry or a third module. After
   `reverse()`, `run(4)` must change from 10 to 6. Calls can cross module
   boundaries, but a function and its writer must stay together here.
   In the [startup replacement](fixtures/cli/functions_pipeline/startup.mjs)
   case, `saved(4)` returns 5 and `after(4)` returns 3. Moving the second
   snapshot before the replacement would make both return 5.
5. [captures](tests/corpus/corpus_captures_test.mjs): A dispatcher follows replacements
   while saved functions retain earlier values. Separating the mutable
   binding from its writer would make the writer assign to an import.
   In [startup calls](fixtures/cli/captures_startup/), moving `twice(21)`
   past an independent marker preserves the result: 42 for doubling alone,
   45 when adding a captured 3. The two versions that increment `calls`
   (`twice()` and `twice(21)`) preserve `snapshot = 0`, `calls = 1` and
   `answer = 42` across the marker. Moving either call before the snapshot
   would change the snapshot to 1.
6. [exports](tests/corpus/corpus_exports_test.mjs): After `advance()`, a default expression
   still exports 0 while a live default binding exports 1. Preserve the
   initial `undefined` snapshot when a `var` initializer runs later.
7. [aggregates](tests/corpus/corpus_aggregates_test.mjs): Replacing an array slot leaves
   other references to the old object intact. A constructor alias creates
   distinct instances. Neither the array nor the instance can move ahead
   of the binding it reads. In [shared initialization](fixtures/cli/aggregates_shared/),
   both orders of the reader and writer preserve one shared object.
   After mutation and replacement, the captured alias keeps the first
   object. Moving the reader alone would read the seed too early.
8. [abrupt](tests/corpus/corpus_abrupt_test.mjs): With an inline or separate reader,
   `finally` updates the live balance on both throw and return. The caller
   sees the original thrown object or the value computed before cleanup.
9. [combinations](tests/corpus/corpus_combinations_test.mjs): A counter created and called
   during startup keeps its private write even when a later call throws.
   A second counter shares only the live call count.
10. [initialization](tests/corpus/corpus_initialization_test.mjs): Moving `later` into a
    dependency is safe when a helper [returns the callback](fixtures/cli/initialization_early/forward.mjs).
    After startup, `early()` returns `"later"`. If the helper
    [invokes it immediately](fixtures/cli/initialization_early/invoke.mjs),
    the same move would suppress a `ReferenceError`.
11. [bindings](tests/corpus/corpus_bindings_test.mjs): In [bindings_owners](fixtures/cli/bindings_owners/),
    `structural.yaml` gives `x` to `left` and `y` to `right` for both
    `export const x = 10, y = 20;` and separate declarations. The entry
    exports both values. Separate the declarators in a
    [packed export](fixtures/cli/bindings_owners/dependent.mjs) without
    reading `y` before initialization. With a [guarded initializer](fixtures/cli/bindings_hoist/guard.mjs),
    the eager reader keeps its snapshot and the lazy reader sees later writes.

    A whole top-level `try` can move with the module vars it initializes.
    The [block owner](fixtures/cli/bindings_owners/block.mjs) exports both
    `x = 10` and `y = 20`. In the [reader layouts](fixtures/cli/bindings_hoist/entry.mjs),
    `replace("changed")` updates `lazy()` while `eager` keeps `"primary-read"`.
    Moving the same block ahead of an earlier read is refused: that snapshot
    would change from `undefined` to `10`.

    Moving only [the literal writer](fixtures/cli/bindings_initialized/literal.mjs)
    keeps the initialized constant at 1 and the assignment throws `TypeError`.
    The [original refusal](https://app.buildbuddy.io/invocation/9939976b-283e-437a-b1dd-3a4dc178d627)
    treated the write as an assignment to an imported binding.
    The [mutable control](fixtures/cli/bindings_initialized/mutable.mjs) must
    refuse: the original write succeeds. The [proof](SPEC.md#acceptance)
    covers the isolated literal assignment, not an arbitrary right-hand side.
