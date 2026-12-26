# Which upstream file each unit came from

[`source_ownership_test`](source_ownership_test.mjs) maps every top-level unit of the readable Acorn, lodash-es, semver
and Zod bundles to its original file. It does not run Debundle. Use its output to judge how much of the upstream layout a
split recovers.

```sh
p=//devinfra/js/debundle/integration/library_splits
bbr test "$p:source_ownership_test" "$p:source_ownership_unit_test" --test_output=all --remote_build_event_upload=all
```

The first target is `manual`. It checks the bundles against [`source_pins.json`](source_pins.json) and writes
`source-ownership.json.gz` as an undeclared output, with the origin of each unit and two sample placements: `halves` and
one module per source file. For a bundle that is in the [archived census](results/full-blocker-census.json.gz), it also
compares the origins with that record.

## Where the origins come from

- **All four:** a second esbuild build writes a source map. The builder checks that its JavaScript is identical.
- **Acorn:** npm ships no map for `dist/acorn.mjs`, so the test composes the esbuild map with a
  [recorded Rollup map](results/acorn-8.19.0-rollup-map.json.gz).
- **lodash and semver:** the published module files. lodash's separate single-file build is not covered.
- **Zod:** the shipped JavaScript inputs are rebuilt from the shipped TypeScript and compared byte by byte. This shows
  which file, not which column.

A unit belongs to a file if all its known map anchors agree. Not every byte has an anchor. Glue from the bundler can map
back to export syntax, so do not count every mapped unit as recovered source.

## Refresh the Acorn map

Check out [Acorn 8.19.0](https://github.com/acornjs/acorn/blob/0e0ece7cc7202624d4aca531be4b515b0114b5d0/package-lock.json)
and install its locked dependencies with install scripts disabled. Run `rollup -c acorn/rollup.config.mjs --sourcemap`. Then
call [`regenerate_acorn_map.mjs`](regenerate_acorn_map.mjs) with the unmodified npm `package/dist/acorn.mjs`, the rebuilt
`acorn/dist/acorn.mjs`, its `.map`, and `results/acorn-8.19.0-rollup-map.json.gz`. It refuses a rebuild that differs in
more than the map URL.
