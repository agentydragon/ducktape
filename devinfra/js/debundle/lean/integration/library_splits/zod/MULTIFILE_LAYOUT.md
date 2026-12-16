# Zod 4 multi-file Operations layout

`zod_split_test` consumes the complete `zod@4.6.7` bundle generated from the
existing pnpm pin and `source_pins.json` entry. The hand-written layout recovers
34 function declarations from three upstream core files. The two namespace
registrations and the runtime capture and helper are separate from that count.

| Output module         | Pinned upstream owner        | Selected units                                        |
| --------------------- | ---------------------------- | ----------------------------------------------------- |
| `v4/core/util`        | `zod/v4/core/util.js`        | 24 function declarations                              |
| `v4/core/errors`      | `zod/v4/core/errors.js`      | 8 function declarations                               |
| `v4/core/regexes`     | `zod/v4/core/regexes.js`     | 2 function declarations                               |
| `index`               | `zod/index.js`               | Root namespace and registration                       |
| `v4/classic/external` | `zod/v4/classic/external.js` | Classic namespace and registration                    |
| `runtime`             | Bundle runtime               | `Object.defineProperty` capture and `register` helper |

## Namespace ownership and startup

The pinned `zod/index.js` imports `* as z` from `./v4/classic/external.js`
and re-exports that module's API. The bundler implements these namespaces
with getter tables. Both selectors use the root table's `z: () => external`
to identify the two objects, then claim each registration by its receiver.
The [unminified companion bundle](https://app.buildbuddy.io/invocation/f3e318ef-91a9-4935-92a0-bcecdafd23d7)
has the same ordered getter keys as the minified input (260 and 258,
respectively). Its source map independently confirms the two upstream
paths. The selectors do not use the map.

The [emitted public entry](https://app.buildbuddy.io/invocation/a3623ce9-f473-4617-9d51-3aaa8f62da46)
exports `root` as `z` and imports `body` first. The catchall requests
`v4/classic/external`, which imports `runtime` and then `index` for its
side effects. This lets `index` register the root namespace before
`v4/classic/external` registers the classic namespace and before `body`
runs. The cycle works because registration installs getters without
reading their targets. The splitter infers all imports in `index`. The
explicit import of `index` in `v4/classic/external` preserves that order.

## Core functions

The 24 utility declarations include the existing `rawShape`, `sourceShape`,
`clone`, and `maskedKeys`, along with six declarations for `omit` and its
shape-copying dependencies. `omit` uses `mirrorShape`, `mergeDefs`,
`maskedKeys`, `sourceShape`, and `clone`; `mirrorShape` uses `deferProp` and
`putProp`, which share `assignProp`. Keeping those dependencies in the utility
module lets the strict startup check accept the move.

The three prototype installer helpers `members`, `own`, and
`defineBound` map to `zod/v4/core/util.js` source lines 732, 744, and 770.
`members` delegates method installation to `defineBound`, which uses `own` to
cache the bound method and to handle assignment. This 24-function layout passed
the [strict split and independent Node consumer](https://app.buildbuddy.io/invocation/295c5882-126d-419c-b829-1242aa48f609).

The eight selected `errors.js` functions are `_getMessage`, `_setMessage`,
`node`, `toDotPath`, `flattenError`, `formatError`, `treeifyError`, and
`prettifyError`. The four formatters are checked by the independent Node
consumer against the original pinned bundle.

The regexes namespace registration stays in the unassigned `body` catchall.
Its 64 lazy exports depend on more than the two selected regex helpers.

## Verification

[Operations accepts this layout](https://app.buildbuddy.io/invocation/ed851ce0-32bb-4677-ac33-58c7cbe95ac2)
with ordinary certified-startup mode, an `all-outcomes` guarantee, and
normal reference completion. The test uses the
existing explicit Zod reference assumptions: ECMAScript globals and
`Object.freeze`, a Node error realm and string compilation, absence of
`navigator`, and initially absent Zod global configuration and registry.
It uses no browser profile, host mock, preview, or placement-only flag. These
are test assumptions, not claims about all hosts.

The independent Node consumer loads the original and emitted public entry in
separate realms. It parses a record with ISO time and DateTime fields, then
parses it again with `startedAt` omitted from the schema. It also compares
`safeParse` failures, thrown `parse` issues and Zod's public error formatters.
Node results do not serve as Operations proof evidence.

## Remaining work

The layout covers only part of each core file. For example, `parsedType`,
the six `errors.js` bindings `_messageDesc`, `_issuesDesc`, `_installedToString`,
`initializer`, `$ZodError` and `$ZodRealError`, and the `core.js` bindings
`_zodDesc`, `_E`, `newError` and `$constructor` remain unassigned in `body`.

The [earlier attempt to complete errors.js](https://app.buildbuddy.io/invocation/2ea0f2d2-d250-45cf-beb3-0b0a98eaa75d)
used the old inline layout. All 13 selectors for those ten bindings and
the three prototype helpers resolved. The startup check rejected exchanging
units 102 and 103 because unit 104 might throw earlier. That historical
result predates the namespace cycle. Only the three prototype helpers
from that attempt are in the current split.
