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

1. [literals](corpus_literals_test.mjs): Extract a leading literal statement,
   move an independent string constant, or move a numeric constant and its
   reader in order. Moving only the reader would access an uninitialized binding.
2. [declarations](corpus_declarations_test.mjs): Preserve an early snapshot of
   a hoisted `var` as `undefined`. A hoisted function can read a `let` after
   initialization. Advancing the initializer changes the first snapshot;
   advancing the call makes the second read throw.
3. [captures](corpus_captures_test.mjs): A dispatcher follows replacements
   while saved functions retain earlier values. Separating the mutable
   binding from its writer would make the writer assign to an import.
4. [abrupt](corpus_abrupt_test.mjs): With an inline or separate reader,
   `finally` updates the live balance on both throw and return. The caller
   sees the original thrown object or the value computed before cleanup.

## Safe layouts still to certify

- In [literals_order](fixtures/cli/literals_order/), use `config.yaml` to move
  `17;` into the first dependency. Try `second.mjs` (crossing `23;`) and
  `entry.mjs` (crossing constant initializers and a read). A discarded number
  cannot throw or change the exports. Both should pass the same comparison
  as `first.mjs`.
- Given `const initial = 1; function write() { initial = 3; } export { initial, write };`,
  move only `write`. After startup the assignment already throws `TypeError`
  and leaves `initial` at 1. Preserve both observations. With a mutable
  binding, the original write succeeds, so making it write to an import
  would change behavior.
