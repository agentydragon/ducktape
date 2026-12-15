# Split and rename a small ES module

Run from the repository root with a new output directory:

```sh
p=devinfra/js/debundle/lean
d="$PWD/$p/operations/examples/ledger"
bb run "//$p:operations" -- --deployment "$d/deployment.json" "$d/entry.mjs" "$d/operations.json" "$PWD/ledger-out"
node --input-type=module -e 'import * as api from "./ledger-out/entry.mjs"; console.log(api.opening, api.sell(4), api.balance)'
```

The [operation log](operations.json) moves the mutable balance and its
writer to `balance.mjs`, then moves the factory and a closure to
`sales.mjs`. Unit numbers refer to the [original file](entry.mjs), even
after the first move. The five renames change local bindings and keep the
exported names. The entry still runs the first sale at startup.

Expect `6 18 18`. The opening balance is a snapshot. Both the closure and
the exported writer update the same live binding. The
[consumer test](ledger_test.mjs) compares the original and split modules,
including a rejected sale. These calls happen after certified startup.

```sh
bbr test //devinfra/js/debundle/lean/operations/examples/ledger:ledger_test
```
