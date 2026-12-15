# Zod 4 multi-file Operations layout

`zod_split_test` consumes the complete `zod@4.6.7` bundle generated from the
existing pnpm pin and `source_pins.json` entry. The current hand-written layout
moves 21 function declarations from three upstream core files into three output
modules, alongside one separate runtime capture; all other source units stay
inline in the public entry.

| Output module     | Pinned upstream owner           |           Selected units |
| ----------------- | ------------------------------- | -----------------------: |
| `runtime`         | Runtime capture from the bundle |                1 capture |
| `v4/core/util`    | `zod/v4/core/util.js`           | 15 function declarations |
| `v4/core/errors`  | `zod/v4/core/errors.js`         |  4 function declarations |
| `v4/core/regexes` | `zod/v4/core/regexes.js`        |  2 function declarations |

The 15 utility declarations include the earlier `rawShape` and `sourceShape`
helpers, followed by `clone` and `maskedKeys`. `sourceShape` calls `rawShape`,
and `maskedKeys` calls `sourceShape`; `clone` precedes `maskedKeys` in source
order. Keeping those dependencies in the same utility module lets the strict
startup check accept the move without changing the existing manual import order
(`runtime`, `v4/core/util`, `v4/core/errors`, `v4/core/regexes`).

Operations accepts the layout with ordinary certified-startup mode, an
`all-outcomes` guarantee, and normal reference completion. The test uses the
existing explicit Zod reference assumptions: ECMAScript globals and
`Object.freeze`, a Node error realm and string compilation, absence of
`navigator`, and initially absent Zod global configuration and registry.
It uses no browser profile, host mock, preview, or placement-only flag. These
are test assumptions, not claims about all hosts.

The independent Node consumer loads the original and emitted public entry in
separate realms. It compares successful parsing, `safeParse` failure, thrown
`parse` issues, and Zod's public error formatters, including ISO time and
DateTime validation. Node results do not serve as Operations proof evidence.

This is still a partial layout of the complete pinned bundle, not a recovery of
the full `util.js` module or a guarantee for every Zod API and input. For
example, `omit` and `parsedType` remain inline. The existing error helpers stay
in `v4/core/errors`; this change does not try to move them ahead of the utility
module or alter the gate.
