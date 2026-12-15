# Zod 4 multi-file Operations layout

`zod_multifile_layout_test` consumes the complete `zod@4.6.7` bundle generated
from the existing pnpm pin and `source_pins.json` entry. The complete input has
1,071 source units and includes the v3, v4, Mini and locale exports. This test
moves ten function declarations from three upstream source modules into three
output files while leaving all remaining units inline in the public entry:

| Output group | Pinned upstream source   | Declarations |
| ------------ | ------------------------ | -----------: |
| `format`     | `zod/v4/core/util.js`    |            2 |
| `errors`     | `zod/v4/core/errors.js`  |            6 |
| `iso_time`   | `zod/v4/core/regexes.js` |            2 |

Operations must accept the layout with its ordinary certified-startup mode,
`all-outcomes` guarantee, and normal Node reference completion. The test uses
the existing explicit Zod reference assumptions: ECMAScript globals and
`Object.freeze`, a Node error realm and string compilation, absence of
`navigator`, and initially absent Zod global configuration and registry. It
uses no browser profile, host mock, preview, or placement-only flag. These
reference observations are test assumptions, not claims about all hosts.

The independent Node consumer loads the original and emitted public entry in
separate realms. It compares successful parsing, `safeParse` failure, thrown
`parse` issues, and Zod's public error formatters, including ISO time and
DateTime validation. Node results do not serve as Operations proof evidence.

This is a partial layout measurement of the complete pinned bundle, not a
recovery of every upstream file or a guarantee for every Zod API or input.
