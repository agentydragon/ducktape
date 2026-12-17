# Recover minified Marked

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_marked_test
```

The [test](marked_test.mjs) reads the complete 56,581-byte `lib/marked.esm.js`
published in [Marked 18.4.0](https://registry.npmjs.org/marked/-/marked-18.4.0.tgz).
The repository's pnpm lockfile pins the package, and the test checks the entry's
SHA-256 before running Operations. The ESM is already minified and self-contained.

To try the [spec](config.yaml) directly, copy `lib/marked.esm.js` unchanged to
`$PWD/entry.mjs` and run from the repository root:

```sh
s="$PWD/devinfra/js/debundle/lean/integration/library_splits/marked"
bb run //devinfra/js/debundle/lean:operations -- --host-promise ecmascript \
  --renames=on --spec-config "$s/config.yaml" --modules-root "$s/modules" \
  --chunk main=entry.mjs "$PWD/entry.mjs" "$PWD/split"
```

The [runner](../operations_ladder/replay.mjs) requires certified normal startup
under [stable ECMAScript intrinsics](../../../operations/README.md#host-promises).
[Renaming](../../../operations/README.md#renaming-bindings) can change function
names. The consumer separately loads both entries in fresh realms and compares
their exports and the HTML returned by `parse` and `parseInline`.

## Recovery on this pin

The [ownership comparison](https://app.buildbuddy.io/invocation/08ba6a67-abb6-4b96-9d4f-0c7dbe4282dc)
intersected each top-level unit's source span with the published
`lib/marked.esm.js.map` and compared the contributing TypeScript file with
the owner resolved from the handwritten YAML. All 152 units matched after
lowercasing the file stems. Operations needs only the bundle and the spec.

The entry keeps the 27 units from `src/marked.ts`, including the public exports.
The ten modules under `main/` group the remaining 125 units: defaults (3),
rules (89), helpers (20), Tokenizer (5), Lexer (1), Renderer (2), TextRenderer (1),
Parser (1), Hooks (1) and Instance (2). These are the files contributing code
to this release, excluding type-only sources.

On a new pin, repeat the ownership comparison before updating the digest.
In particular, [rules.yaml](modules/main/rules.yaml) identifies private patterns
through rule table keys, short grammar fragments and neighboring declarations.
The `lheadingCore` and `paragraphCore` matches depend on the minifier keeping
each declaration next to its corresponding heading rule.

## Trying the preceding release

The same YAML also split the complete published ESM from Marked 18.3.0 into
11 modules with certified normal startup. On each release, the original and
split entries exported the same 18 names and rendered the same block and
inline Markdown. The ownership comparison above covers 18.4.0 only.

The Tokenizer, Renderer and Instance specs opt into `private_helpers`.
Each requires a class anchor. An unclaimed, uniquely declared local function
follows that owner when all its other readers already belong to the owner.
Shared, exported and reassigned functions stay out. The helper keeps its
source name. This avoids matching its signature or requiring a separate
helper when the implementation is inline. The paragraph builder still
uses its `list` and `html` substitutions to identify the call.
