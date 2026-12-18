# Startup calls across an independent initializer

The same placement applies to each standalone entry. `config.yaml` keeps
the snapshot, marker and call in source order. `safe.yaml` moves only
the call before the independent marker. No callee accesses the marker, and
the marker cannot change argument evaluation, dispatch or the counter.

Both layouts should certify with the same public exports for every row in
[the consumer test](../../../corpus_captures_test.mjs). The test runs
the ordered layout for all rows and the exchange for the constant and
captured reads. To exercise the remaining safe exchanges, add the file
to the `safe.yaml` cases and run
`bbr test //devinfra/js/debundle/lean/operations:corpus_captures_test`.

- `extra.mjs` adds an unused numeric argument to a constant return.
- `identity.mjs` returns the argument through its parameter.
- `argument.mjs` adds the parameter to itself.
- `read.mjs` also reads the initialized counter, giving 45.
- `write.mjs` increments the counter without taking an argument.
- `entry.mjs` combines the parameter calculation and increment.

For the two writers, `unsafe.yaml` advances the call before the snapshot.
That would give `snapshot = 1` instead of 0 while leaving `calls = 1` and
`answer = 42`. Require refusal without publishing files.
