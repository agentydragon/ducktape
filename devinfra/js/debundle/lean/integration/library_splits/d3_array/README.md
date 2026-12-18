# Recover minified D3 Array

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_d3_array_test
```

The [test](array_test.mjs) starts with the complete `dist/d3-array.min.mjs`
from [D3 Array 3.2.5](https://registry.npmjs.org/d3-array/-/d3-array-3.2.5.tgz).
The 17,259-byte ESM includes internmap. To apply the [spec](config.yaml)
directly, put that file at `$PWD/entry.mjs` and run from the repository root:

```sh
s="$PWD/devinfra/js/debundle/lean/integration/library_splits/d3_array"
bb run //devinfra/js/debundle/lean:operations -- --host-promise ecmascript \
  --renames=on --spec-config "$s/config.yaml" --modules-root "$s/modules" \
  --chunk main=entry.mjs "$PWD/entry.mjs" "$PWD/split"
```

The [runner](../operations_ladder/replay.mjs) requires certified normal startup
under [stable ECMAScript intrinsics](../../../operations/README.md#host-promises).
[Renaming](../../../operations/README.md#renaming-bindings) can change function
names. Separately, the consumer compares the exports, sorting, grouped sums
over an iterator, median, binning and set intersection in fresh realms.

## Recovery on this pin

The entry keeps the public export list. The 61 groups under `main/` follow
the 60 implementation files in [D3 Array's source tree](https://github.com/d3/d3-array/tree/v3.2.5/src)
with lowercase stems, plus `internmap/index`. Of 108 module bindings, 106
get readable names. The bundle already spells `InternMap` and `InternSet`
that way.

The spec pins 75 local declarations by their public export names. `bin` and
`histogram` share a binding, as do `bisect` and `bisectRight`; each pair
needs just one pin. The 23 structural selectors capture private bindings,
including two that also select a public declaration (`intersection` or
`superset`) to identify a helper by its use.

The [group selectors](modules/main/group.yaml) identify three helpers at
their call sites. `flatGroup` passes the result of the exported `groups`
to `flatten`. In `index`, the call to `nest` passes `identity` as the
transform and `unique` as the reducer.

Comparing each public alias in the bundle through the CLI's binding claims
to the [upstream index](https://github.com/d3/d3-array/blob/v3.2.5/src/index.js)
gave matching owners for all 79 exports, covering 57 groups. The published
bundle ships no source map. Private ownership is inferred from the tagged
sources and call sites. Four groups have only private helpers: `array`,
`constant`, `identity` and `number`. Functions inlined by the publisher
stay with their callers.

The [internmap](modules/main/internmap/index.yaml) selectors pin both
classes by export name, so a class declaration and a variable initialized
with a class expression work alike. The private helpers form one contiguous
declaration range. This distinguishes `keyOf` from the identical helper in
[superset](modules/main/superset.yaml) by its position after the three
cache operations.

The `number` and `arrayLength` selectors identify callbacks by where they
are used. The `slice` selector matches a property read whether the receiver
is `Array.prototype` or a local alias. If the bundler introduces a separate
receiver declaration, `residual` can initialize it before `array` reads it.
The private helper rules keep functions with their sole owning group so
that earlier consumers need not load that receiver early.
