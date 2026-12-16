# Zod 4 multi-file Operations layout

`zod_split_test` consumes the complete `zod@4.6.7` bundle generated from the
existing pnpm pin and `source_pins.json` entry. The current hand-written layout
moves 34 function declarations from three upstream core files into three output
modules, alongside one separate runtime capture; all other source units stay
inline in the public entry.

| Output module     | Pinned upstream owner           |           Selected units |
| ----------------- | ------------------------------- | -----------------------: |
| `runtime`         | Runtime capture from the bundle |                1 capture |
| `v4/core/util`    | `zod/v4/core/util.js`           | 24 function declarations |
| `v4/core/errors`  | `zod/v4/core/errors.js`         |  8 function declarations |
| `v4/core/regexes` | `zod/v4/core/regexes.js`        |  2 function declarations |

The 24 utility declarations include the existing `rawShape`, `sourceShape`,
`clone`, and `maskedKeys`, along with six declarations for `omit` and its
shape-copying dependencies. `omit` uses `mirrorShape`, `mergeDefs`,
`maskedKeys`, `sourceShape`, and `clone`; `mirrorShape` uses `deferProp` and
`putProp`, which share `assignProp`. Keeping those dependencies in the utility
module lets the strict startup check accept the move without changing the
existing manual import order (`runtime`, `v4/core/util`, `v4/core/errors`,
`v4/core/regexes`). The three prototype installer helpers `members`, `own`, and
`defineBound` map to `zod/v4/core/util.js` source lines 732, 744, and 770.
`members` delegates method installation to `defineBound`, which uses `own` to
cache the bound method and to handle assignment. This 24-function layout passed
the [strict split and independent Node consumer](https://app.buildbuddy.io/invocation/295c5882-126d-419c-b829-1242aa48f609).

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

This remains a partial layout of the complete pinned bundle, not a recovery of
the full `util.js` or `errors.js` modules or a guarantee for every Zod API and
input. For example, `parsedType` remains inline. The six `errors.js` bindings
`_messageDesc`, `_issuesDesc`, `_installedToString`, `initializer`,
`$ZodError`, and `$ZodRealError`, along with core.js `_zodDesc`, `_E`,
`newError`, and `$constructor`, remain inline.

A handwritten 13-declaration expansion mapped util.js `members`, `own`, and
`defineBound` (units 88, 89, and 92), core.js `_zodDesc`, `_E`, `newError`, and
`$constructor` (103–106), and the six errors.js bindings above (115–120). All
13 selectors resolved against the pinned bundle, but the strict split refused
before the independent Node comparison with this order proof failure:

> `operation 1: move changes executable source order: cannot exchange units 102 and 103; unit 104 may throw ahead of units it follows in the source (unit 102 in zod.min.mjs at 102, then in zod.min.mjs at 122; unit 103 in zod.min.mjs at 103, then in main/v4/core/core.mjs at 25; unit 104 in zod.min.mjs at 104, then in main/v4/core/core.mjs at 26; module evaluation order [zod.min.mjs], then [main/runtime.mjs, main/v4/core/util.mjs, main/v4/core/core.mjs, main/v4/core/errors.mjs, main/v4/core/regexes.mjs, zod.min.mjs])` ([BuildBuddy invocation](https://app.buildbuddy.io/invocation/2ea0f2d2-d250-45cf-beb3-0b0a98eaa75d)).

The checked-in layout keeps the three utility function declarations as a closed
dependency set. The constructor declarations remain unresolved without
changing the checker or gate.
