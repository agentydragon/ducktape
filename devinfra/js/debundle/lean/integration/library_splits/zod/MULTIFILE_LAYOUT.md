# Zod 4 multi-file Operations layout

`zod_split_test` consumes the complete `zod@4.6.7` bundle generated from the
existing pnpm pin and `source_pins.json` entry. The current hand-written layout
moves 31 function declarations from three upstream core files into three output
modules, alongside one separate runtime capture; all other source units stay
inline in the public entry.

| Output module     | Pinned upstream owner           |           Selected units |
| ----------------- | ------------------------------- | -----------------------: |
| `runtime`         | Runtime capture from the bundle |                1 capture |
| `v4/core/util`    | `zod/v4/core/util.js`           | 21 function declarations |
| `v4/core/errors`  | `zod/v4/core/errors.js`         |  8 function declarations |
| `v4/core/regexes` | `zod/v4/core/regexes.js`        |  2 function declarations |

The 21 utility declarations include the existing `rawShape`, `sourceShape`,
`clone`, and `maskedKeys`, along with six declarations for `omit` and its
shape-copying dependencies. `omit` uses `mirrorShape`, `mergeDefs`,
`maskedKeys`, `sourceShape`, and `clone`; `mirrorShape` uses `deferProp` and
`putProp`, which share `assignProp`. Keeping those dependencies in the utility
module lets the strict startup check accept the move without changing the
existing manual import order (`runtime`, `v4/core/util`, `v4/core/errors`,
`v4/core/regexes`).

The eight selected `errors.js` functions are `_getMessage`, `_setMessage`,
`node`, `toDotPath`, `flattenError`, `formatError`, `treeifyError`, and
`prettifyError`. The four formatters are checked by the independent Node
consumer against the original pinned bundle.

The regexes export namespace registration remains inline. Its 64 lazy exports
refer to a declaration set beyond this utility expansion; the two selected
regex helpers remain independently movable.

Operations accepts the layout with ordinary certified-startup mode, an
`all-outcomes` guarantee, and normal reference completion. The test uses the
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

This is still a partial layout of the complete pinned bundle, not a recovery of
the full `util.js` or `errors.js` modules or a guarantee for every Zod API and
input. For example, `parsedType` remains inline. The six `errors.js` bindings
`_messageDesc`, `_issuesDesc`, `_installedToString`, `initializer`,
`$ZodError`, and `$ZodRealError` stay inline. Moving them requires
`$constructor` from `core.js`; an attempted move of `$constructor` into an
earlier `v4/core/core` module still read inline `_zodDesc`, `installMembers`,
and `newError` bindings, and the Operations order proof rejected the change.
The constructor block therefore remains unresolved, without changing the
checker or gate.
