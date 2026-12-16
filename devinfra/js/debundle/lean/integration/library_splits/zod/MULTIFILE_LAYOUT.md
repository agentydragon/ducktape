# Zod 4 multi-file Operations layout

`zod_split_test` runs the complete minified `zod@4.6.7` entry. The
[handwritten YAML](modules/main/v4/core/) recovers eight upstream files
and three namespace registrations. Of 1,070 executable units, 259 have
specific owners and 811 remain in the `body` catchall. The public entry
retains the export list.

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

For an [independent comparison](https://app.buildbuddy.io/invocation/e5bdcc6d-e863-4fdc-95bf-e079c7a3a3b7),
the minified bundle rebuilt with a source map matched the test input
byte for byte. The original five files, [checks](https://app.buildbuddy.io/invocation/5b44923d-5121-433a-84ad-c7976ace2c85)
and [doc and versions](https://app.buildbuddy.io/invocation/a1b71014-e757-4133-95ee-e193290e18fd)
account for 251 units and 248 named bindings under `zod/v4/core/`. This count includes
the generated namespace pairs in `util` and `regexes`. The names agree
apart from `util_exports` → `util`, `regexes_exports` → `regexes` and
`_a` → `configTarget`. The CLI receives neither a map nor upstream sources.

## Selecting the implementations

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

## Startup from the public entry

The [config](config.yaml) gives the owner order. The CLI infers the
requests. Following the [emitted imports](https://app.buildbuddy.io/invocation/d88a9bae-7253-49b0-ba05-8a6f0ecf12d6)
from the entry in depth-first postorder gives the table order above,
then `body`, then the public entry. All fourteen modules evaluated.

Registration installs getters without reading their targets. In contrast,
the parse factories take `$ZodRealError` immediately. The constructors
must therefore run before those calls. Keep `installing`, `broke` and
`breaker` with `defineLazyInternal`, which writes them.

## Verification

[Operations accepts this layout](https://app.buildbuddy.io/invocation/db26e6ba-cc71-41e7-b82f-f0f5f5770359)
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

The catchall includes the locales and classic schemas, checks, ISO and
coercion namespaces. Each of these still has its own registration pair in
`body`. Count a file as recovered only after checking its implementations,
including private dependencies, against the upstream source.
