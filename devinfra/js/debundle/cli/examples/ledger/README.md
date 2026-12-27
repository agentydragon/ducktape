# Split and rename a small ES module

Run from the repository root with a new output directory:

```sh
p=devinfra/js/debundle
d="$PWD/$p/cli/examples/ledger"
bb run "//$p:debundle" -- --lower-all --renames=on --deployment "$d/deployment.json" --spec-config "$d/config.yaml" --modules-root "$d/modules" --chunk main=entry.mjs "$d/entry.mjs" "$PWD/ledger-out"
node --input-type=module -e 'import * as api from "./ledger-out/entry.mjs"; console.log(api.opening, api.sell(4), api.balance)'
```

The [YAML specification](config.yaml) assigns the mutable balance and its
writer to `balance.mjs`, then moves the factory, closure and first sale to
`sales.mjs`. The member selectors rename local bindings while preserving the
exported names. The entry still runs the first sale at startup.

Expect `6 18 18`. The opening balance is a snapshot. Both the closure and
the exported writer update the same live binding. The
[consumer test](ledger_test.mjs) compares the original and split modules,
including a rejected sale. These calls happen after certified startup.

```sh
bbr test //devinfra/js/debundle/cli/examples/ledger:ledger_test
```
