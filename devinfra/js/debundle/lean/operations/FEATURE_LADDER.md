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

Run each group with `bbr test //devinfra/js/debundle/lean/operations:corpus_<group>_test`.

1. [literals](corpus_literals_test.mjs): Extract a discarded number from the start,
   across another number, or across constant initializers and a read. Move an
   independent string constant, or a numeric constant and its reader in order. Moving only the reader would access an uninitialized binding.
2. [declarations](corpus_declarations_test.mjs): Preserve an early snapshot of
   a hoisted `var` as `undefined`. A hoisted function can read a `let` after
   initialization. Advancing the initializer changes the first snapshot;
   advancing the call makes the second read throw.
3. [arithmetic](corpus_arithmetic_test.mjs): Keep independent products and
   snapshots on the correct side of an assignment. Moving the write across
   a read changes the snapshot. Moving just the state breaks the writer.
4. [functions](corpus_functions_test.mjs): Swap two independent function
   owners and run the caller from the entry or a third module. After
   `reverse()`, `run(4)` must change from 10 to 6. Calls can cross module
   boundaries, but a function and its writer must stay together here.
5. [captures](corpus_captures_test.mjs): A dispatcher follows replacements
   while saved functions retain earlier values. Separating the mutable
   binding from its writer would make the writer assign to an import.
6. [exports](corpus_exports_test.mjs): After `advance()`, a default expression
   still exports 0 while a live default binding exports 1. Preserve the
   initial `undefined` snapshot when a `var` initializer runs later.
7. [aggregates](corpus_aggregates_test.mjs): Replacing an array slot leaves
   other references to the old object intact. A constructor alias creates
   distinct instances. Neither the array nor the instance can move ahead
   of the binding it reads.
8. [abrupt](corpus_abrupt_test.mjs): With an inline or separate reader,
   `finally` updates the live balance on both throw and return. The caller
   sees the original thrown object or the value computed before cleanup.
9. [combinations](corpus_combinations_test.mjs): A counter created and called
   during startup keeps its private write even when a later call throws.
   A second counter shares only the live call count.

## Safe layouts still to certify

- In [bindings_owners](fixtures/cli/bindings_owners/), `structural.yaml`
  should match each declarator of `export const x = 10, y = 20;` in
  `entry.mjs`, just as it does for separate declarations in `unpacked.mjs`.
  Expect `left.x === 10`, `right.y === 20` and both exports on the entry.
- Moving a whole top-level `try` must preserve the bindings it initializes.
  With `bindings_owners/block.mjs` and `one.yaml`, both `x = 10` and
  `y = 20` belong to `left`. In [bindings_hoist](fixtures/cli/bindings_hoist/),
  use `entry.mjs` with `config.yaml` and `together.yaml`. As in `guard.mjs`,
  `replace("changed")` should change `lazy()` from `"primary"` to `"changed"`
  while `eager` stays `"primary-read"`.

- Given `const initial = 1; function write() { initial = 3; } export { initial, write };`,
  move only `write`. After startup the assignment already throws `TypeError`
  and leaves `initial` at 1. Preserve both observations. With a mutable
  binding, the original write succeeds, so making it write to an import
  would change behavior.
- [arithmetic_order/independent.yaml](fixtures/cli/arithmetic_order/independent.yaml)
  moves the balance and its snapshot ahead of an independent multiplication.
  The product must stay 42, `before` must stay 10 and `posted`, `after` and
  `balance` must all be 15.
- In `function id(f) { return f; } export const early = id(() => later); export const later = "later";`,
  move only `later`. Returning the callback does not read its capture.
  After startup, `early()` must return `"later"`. Calling the callback
  inside `id` instead would access an uninitialized binding.
