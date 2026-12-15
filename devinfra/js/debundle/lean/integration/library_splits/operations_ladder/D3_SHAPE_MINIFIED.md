# Splitting minified D3 Shape

To inspect the recovered files, run this from the repository root with a new
output directory:

```sh
bb run //devinfra/js/debundle/lean/integration/library_splits:operations_ladder -- "$PWD/recovered-d3" d3-shape-minified
```

Compare `recovered-d3/bundle.mjs` with the modules reachable from
`recovered-d3/d3_shape_minified/split/entry.mjs`. The proposed edits are in
`recovered-d3/operations.json`, alongside the deployment contract.
To run the same [replay](d3_shape_minified.mjs) as a test:

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_d3_shape_minified_test --test_output=all
```

The [test](d3_shape_minified_test.mjs) bundles the complete D3 Shape 1.3.7
entry and D3 Path 1.0.9 with esbuild 0.28.2 (`minify: true`, neutral ES2022
modules). The resulting 30,630-byte file goes to Operations unchanged. The
test saves the proposed moves and renames as `operations.json` in the Bazel
test outputs.

[Source maps](d3_shape.mjs) propose owners for each declaration or statement.
Minification combines declarations, so the frontend assigns each declarator
its own unit. The generated export list stays in the entry. Native scope
information supplies import dependencies, including references in closures.
On this pin, the layout has 52 implementation modules and an entry.

The entry supplies names for 49 bindings behind 51 exports. Two pairs of
radial aliases share bindings. The [private names](d3_shape_private_names.json)
cover the other 83 module bindings, distinguishing helpers such as
`basisPoint` and `cardinalPoint` that upstream files both call `point`.
Review that mapping when updating the bundle digest. Parameters and local
variables inside functions retain their minified spellings.

Operations checks the proposed log in the
[standalone ECMAScript realm](../../../operations/README.md#standalone-ecmascript-deployment).
The bundle reads the realm's writable `Math` binding at startup.
Publication requires `all-outcomes` and certified normal
startup, including readback of the emitted files. The
[rename contract](../../../operations/README.md#renaming-bindings) compares
both programs under the selected spellings; observable function names can
change.

Separately, a Node consumer loads the original and emitted entries in fresh
realms. It compares exports and public results for a basis curve, pie slices,
a star and a normalized stack. It also checks alias identity and the new
function names. Those later calls are smoke checks outside the startup
certificate.
