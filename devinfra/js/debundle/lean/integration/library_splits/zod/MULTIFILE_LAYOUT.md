# Zod 4 multi-file Operations layout

The [handwritten spec](modules/main/) places all 1,070 executable units in
the complete minified `zod@4.6.7` entry. The public export list stays in
the entry. The [config](config.yaml) uses `inline_in_entry`; no executable
units remain there. The 97 owners and the entry make 98 modules.

## Ownership on this pin

| Owners                                       | Modules | Units | Bindings |
| -------------------------------------------- | ------: | ----: | -------: |
| [Core](modules/main/v4/core/)                |      19 |   692 |      687 |
| [Classic](modules/main/v4/classic/)          |      12 |   242 |      236 |
| [Locales](modules/main/v4/locales/)          |      64 |   132 |      131 |
| [Root namespace](modules/main/index.yaml)    |       1 |     2 |        1 |
| [Bundler runtime](modules/main/runtime.yaml) |       1 |     2 |        2 |
| Total                                        |      97 | 1,070 |    1,057 |

The [ownership audit](https://app.buildbuddy.io/invocation/5d724244-11b6-4fc3-9d0c-5c68f1ad2fe5)
rebuilt the minified entry with an external source map, checked byte identity,
and compared each moved declaration or statement with the origin at its
start (binding identifier for declarations). The two esbuild helpers in
`runtime` have no upstream source. The other 1,068 units map to 95 distinct
distribution files. Owner paths match those files after lowercasing locale
tags and accounting for the separate classic schemas namespace below.
This counts the distribution files contributing to the bundle, including
namespace glue, and excludes tree-shaken code. Operations receives neither
the map nor upstream sources. With `--renames=off`, the binding count
measures ownership, not restored names.

The [previous layout](https://app.buildbuddy.io/invocation/3ac3fdb1-ccbd-4a8f-af2c-fe0b59229550)
left 539 units in the catchall. These are their origins:

- **Core (206):** [API](modules/main/v4/core/api.yaml) (119), registries (7),
  JSON Schema namespace (1), generator (1), [processors](modules/main/v4/core/json-schema-processors.yaml)
  (62) and conversion to JSON Schema (16). The namespace object alone
  contributes no converter implementation.
- **Classic (210):** schemas (179), checks namespace (2), compatibility
  exports (5), ISO namespace and factories (6) and conversion from JSON Schema
  (18). The checks namespace points to implementations in the core API.
- **Locales (123):** 58 more translations and two deprecated forwards.
  The [locale audit](https://app.buildbuddy.io/invocation/401ecd6c-b7d9-498d-a430-39569c188eb0)
  accounts for 128 units in 61 translations plus the `kh` → `km` and
  `ua` → `uk` forwards. The remaining two units register the namespace.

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

The original three locale selectors recover source-owned units from the pinned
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
`_lazyMethod` and `_installedErrorProtos`. The [placement comparison](https://app.buildbuddy.io/invocation/5d724244-11b6-4fc3-9d0c-5c68f1ad2fe5)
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
from `$ZodRealError` in `v4/core/errors`. The original bundle installs
the classic schemas getters before these factories run and initializes
the schemas afterwards. [Grouping the two phases together](https://app.buildbuddy.io/invocation/84f81279-709f-4e39-bc4a-dedb0739f13b)
failed the schedule check. Keeping the [namespace pair](modules/main/v4/classic/schemas-namespace.yaml)
in its own module allows all [177 schema implementations](modules/main/v4/classic/schemas.yaml)
to stay together, including both private configuration helpers.

In a [negative control](https://app.buildbuddy.io/invocation/5d724244-11b6-4fc3-9d0c-5c68f1ad2fe5)
we assigned `ZodRealError` to the later classic schemas module without
changing the input. Operations rejected the schedule and published neither
a certificate nor files.

## Verification

[Operations accepts this layout](https://app.buildbuddy.io/invocation/371fa7c5-72aa-421e-a39b-f323278524f2)
with ordinary certified-startup mode, an `all-outcomes` guarantee, and
normal reference completion. The test uses the
existing explicit Zod reference assumptions: ECMAScript globals and
`Object.freeze`, a Node error realm and string compilation, absence of
`navigator`, and initially absent Zod global configuration and registry.
It uses no browser profile, host mock, preview, or placement-only flag. These
are test assumptions, not claims about all hosts. With just the ECMAScript
promise, the [same placement](https://app.buildbuddy.io/invocation/5d724244-11b6-4fc3-9d0c-5c68f1ad2fe5)
stopped during reference startup at `Error.captureStackTrace` without output.

The independent Node consumer loads the original and emitted public entry in
separate realms. It parses a record with ISO time and DateTime fields, then
parses it again with `startedAt` omitted from the schema. It also compares
`safeParse` failures, thrown `parse` issues and Zod's public error formatters.
In both isolated realms and ordinary Node ESM it calls a detached `addIssue`
on a new error and a detached `flatten` on the original validation error.
The two sets of field errors must stay independent. Node results do not
serve as Operations proof evidence.

The consumer also compares messages from every locale factory. It registers
a title on a string field, converts its enclosing object to JSON Schema,
and checks that the restored validator accepts a valid name and rejects
short and missing names.
