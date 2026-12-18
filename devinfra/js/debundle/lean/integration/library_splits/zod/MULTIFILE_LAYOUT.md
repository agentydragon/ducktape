# Zod 4 multi-file Operations layout

`zod_split_test` runs the complete minified `zod@4.6.7` entry. The
[handwritten YAML](modules/main/) recovers twenty upstream implementation
files and four additional namespace registrations. Of 1,070 executable
units, 531 have specific owners and 539 remain in the `body` catchall.
The public entry retains the export list. The test uses `--renames=off`:
“Named” counts bindings identified by the spec, not emitted renames.

## Ownership on this pin

| Output module                                   | Units | Named | What moved                                                            |
| ----------------------------------------------- | ----: | ----: | --------------------------------------------------------------------- |
| `runtime`                                       |     2 |     2 | esbuild capture of `Object.defineProperty` and registration helper    |
| `index`, `v4/classic/external`, `v4/core/index` |     6 |     3 | Three namespace objects and their registrations                       |
| `v4/core/util`                                  |    93 |    92 | Utility namespace, constants, lazy installer state and functions      |
| `v4/core/core`                                  |    12 |    11 | Constructor, error probe and global configuration                     |
| `v4/core/errors`                                |    14 |    14 | Both error constructors, initializer, descriptors and formatters      |
| `v4/core/parse`                                 |    31 |    31 | Parse, encode, decode and validation factories and their dependencies |
| `v4/core/regexes`                               |    72 |    71 | Regex namespace, patterns and helper functions                        |
| `v4/core/checks`                                |    27 |    27 | 23 checks and four private helpers                                    |
| `v4/core/doc`                                   |     1 |     1 | `Doc` class                                                           |
| `v4/core/versions`                              |     1 |     1 | `version` object                                                      |
| `v4/core/schemas`                               |   132 |   132 | 96 public bindings and 36 private helpers and constants               |
| `v4/core/memoizer`                              |    18 |    18 | Recursion checks, memoization state and issue handling                |
| `v4/core/compile`                               |    81 |    81 | Validator compiler, code generators and runtime fallbacks             |
| `v4/locales/index`                              |     2 |     1 | Locale namespace and registration                                     |
| `v4/locales/ar`                                 |     2 |     2 | Arabic error map and locale factory                                   |
| `v4/locales/az`                                 |     2 |     2 | Azerbaijani error map and locale factory                              |
| `v4/locales/be`                                 |     3 |     3 | Belarusian plural helper, error map and locale factory                |
| `v4/classic/errors`                             |     5 |     5 | Error constructors, initializer, lazy method installer and set        |
| `v4/classic/parse`                              |    12 |    12 | Public parse, encode and decode functions                             |
| `v4/core/visit`                                 |     2 |     2 | Schema visitor and recursion marker                                   |
| `v4/classic/deep-partial`                       |     1 |     1 | Partial object and union traversal                                    |
| `v4/classic/in-out`                             |     5 |     5 | Input and output functions and three private helpers                  |
| `v4/classic/coerce`                             |     7 |     6 | Five coercion functions, their namespace object and its registration  |

For an [independent comparison](https://app.buildbuddy.io/invocation/e5bdcc6d-e863-4fdc-95bf-e079c7a3a3b7),
the minified bundle rebuilt with a source map matched the test input
byte for byte. The original five files, [checks](https://app.buildbuddy.io/invocation/5b44923d-5121-433a-84ad-c7976ace2c85),
[doc and versions](https://app.buildbuddy.io/invocation/a1b71014-e757-4133-95ee-e193290e18fd),
[schemas](https://app.buildbuddy.io/invocation/6746e18e-700b-4fb9-b426-6db9ac8e2636)
and [memoizer](https://app.buildbuddy.io/invocation/29764bc0-8b4e-4627-a4f6-cfc311f47f70)
account for 401 units and 398 named bindings under `zod/v4/core/`. This count includes
the generated namespace pairs in `util` and `regexes`. The names agree
apart from `util_exports` → `util`, `regexes_exports` → `regexes`,
`_a` → `configTarget` and the private `validateAsync` → `validateStandardAsync`.
The [compiler audit](https://app.buildbuddy.io/invocation/bc04580a-7706-4f8a-b762-f4f17d3eda14)
attributes units 548–628 to `v4/core/compile.js`. The
[compiler selectors](https://app.buildbuddy.io/invocation/e93b1c00-0bed-4f1d-b603-d13ca65a873d)
recover exactly those 81 units. The CLI receives neither a map nor upstream sources.

The three locale selectors recover source-owned units from the pinned
distribution. The Belarusian selector keeps its plural helper with its error
map and locale factory; the same plural rule occurs in Russian, so the
Belarusian credit-card text anchors the group.

The [coercion selector](modules/main/v4/classic/coerce.yaml) follows the
five namespace getters to the functions defined in `v4/classic/coerce.js`.
The namespace object and registration account for the other two units.

An [external source map](https://app.buildbuddy.io/invocation/feba7122-a2f8-4f44-90da-0d228678a55b)
for the byte-identical entry attributes units 832–836 to `v4/classic/errors.js`.
[Selecting the constructors with private helper inference](https://app.buildbuddy.io/invocation/d0cdcd41-d79c-4020-a901-1482a32835ca)
moved only the two constructors. The [classic errors selector](modules/main/v4/classic/errors.yaml)
also follows the installation of `format` to identify the initializer,
`_lazyMethod` and `_installedErrorProtos`. The [placement comparison](https://app.buildbuddy.io/invocation/d87f6d35-e180-4fef-ac3d-7d64dc3badcd)
shows that exactly these five units left the catchall.

## Selecting the implementations

- The [compiler](modules/main/v4/core/compile.yaml) pins five exports and
  identifies three constants. One call site selects both `compileFn` and
  `generateCheck`, the dispatcher in the recursive generator graph.
  The private helper rule then recovers the other 71 functions.
- Use `z: () => external` to distinguish the root and classic namespaces.
  For utilities and regexes, group a few neighboring public keys in a
  [getter pattern](modules/main/v4/core/util.yaml). The bindings claim
  the declarations returned by the getters. Claim the registration call
  separately using its receiver.
- Use the private `_parse` getter to distinguish the core table from the
  two tables with the same public parse names. The two compilation symbols
  also occur elsewhere. Their neighbor `safeParseAsync` identifies the pair.
- Match the assignment through `globalThis` to find the configuration
  temporary. Its declaration alone has five candidates. The requested
  name `_a` [collided](https://app.buildbuddy.io/invocation/84a1ee0e-258d-4cfc-86f0-2369b6f4bed6)
  during renaming. Use `configTarget` instead.
- The array and tuple result handlers have identical bodies. Match each
  [beside a different helper](modules/main/v4/core/schemas.yaml): the array
  size functions or the tuple optionality check. Keep `validateAsync` for
  the public parse binding. Giving its private namesake the same spelling
  [fails the chunk-wide rename check](https://app.buildbuddy.io/invocation/c8414fec-027e-4939-a37a-dca1ba441512).
- Identify [memoization state](modules/main/v4/core/memoizer.yaml) by
  `"~memo"` and its neighbors. Follow references in the recursion checks
  to claim their constants without matching entire functions.
- Give the locale factories distinct internal names (`localeAr`, `localeAz`,
  `localeBe`) so namespace registration links each factory without colliding
  with bindings in its module.

## Startup from the public entry

Registration installs getters without reading their targets. The
[classic parse factories](modules/main/v4/classic/parse.yaml) take
`ZodRealError` from `v4/classic/errors` immediately. This is distinct
from `$ZodRealError` in `v4/core/errors`. Later classic schemas that use the
resulting parse functions still belong to the catchall.

The [config](config.yaml) sets `split_intervals: true`. The CLI keeps
the 25 named owners intact, splits the catchall into contiguous runs and
infers imports from the public entry. The first run keeps the name `body`;
later runs use `body-part-<first ordinal>`. Operations checks that the
result has exactly the original startup order.

## Verification

[Operations accepts this layout](https://app.buildbuddy.io/invocation/acf20ff0-9fc6-415f-948e-cc184dfc7bf7)
with ordinary certified-startup mode, an `all-outcomes` guarantee, and
normal reference completion. The test uses the
existing explicit Zod reference assumptions: ECMAScript globals and
`Object.freeze`, a Node error realm and string compilation, absence of
`navigator`, and initially absent Zod global configuration and registry.
It uses no browser profile, host mock, preview, or placement-only flag. These
are test assumptions, not claims about all hosts. With just the ECMAScript
promise, the [same placement](https://app.buildbuddy.io/invocation/d87f6d35-e180-4fef-ac3d-7d64dc3badcd)
stopped during reference startup at `Error.captureStackTrace` without output.

The independent Node consumer loads the original and emitted public entry in
separate realms. It parses a record with ISO time and DateTime fields, then
parses it again with `startedAt` omitted from the schema. It also compares
`safeParse` failures, thrown `parse` issues and Zod's public error formatters.
In both isolated realms and ordinary Node ESM it calls a detached `addIssue`
on a new error and a detached `flatten` on the original validation error.
The two sets of field errors must stay independent. Node results do not
serve as Operations proof evidence.

## Remaining work

The catchall still includes the other locales and the classic schemas,
checks and ISO namespaces. Count a file as recovered only after checking
its implementations, including private dependencies, against the upstream
source.
