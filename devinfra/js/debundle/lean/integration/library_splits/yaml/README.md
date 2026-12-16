# YAML 2.9.1

Run `bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_yaml_test`.
The [consumer](yaml_test.mjs) bundles the full ESM entry with esbuild 0.28.2
and checks the minified bytes by digest. The [replay](../operations_ladder/replay.mjs)
uses only `--host-promise ecmascript`. Both entries expose the same 30 names.
The consumer parses and stringifies a configuration with the named exports,
then parses the result through the default namespace.

## Recovery on this pin

The handwritten selectors recover 11 complete files out of the
[73 inputs](https://app.buildbuddy.io/invocation/b86fc0b9-9709-44d1-a2c0-620f4ff3cae6)
with positive `bytesInOutput` in the 103,834-byte bundle. An independent
[ownership check](https://app.buildbuddy.io/invocation/3c821e3d-8d19-41c3-96ec-ce552f4663d2)
matched each recovered path case-insensitively to a unique esbuild input.
It compared the selected bindings with upstream top-level declarations
(including private helpers) and checked the property assignments in each
emitted module.

| File under `browser/dist/`                                | Units | Bytes in output |
| --------------------------------------------------------- | ----: | --------------: |
| [nodes/identity.js](modules/main/nodes/identity.yaml)     |    16 |             658 |
| [visit.js](modules/main/visit.yaml)                       |    16 |           2,083 |
| [doc/directives.js](modules/main/doc/directives.yaml)     |     5 |           2,326 |
| [doc/anchors.js](modules/main/doc/anchors.yaml)           |     4 |             689 |
| [doc/applyReviver.js](modules/main/doc/applyReviver.yaml) |     1 |             541 |
| [nodes/toJS.js](modules/main/nodes/toJS.yaml)             |     1 |             350 |
| [nodes/Node.js](modules/main/nodes/Node.yaml)             |     1 |             588 |
| [nodes/Alias.js](modules/main/nodes/Alias.yaml)           |     2 |           1,584 |
| [nodes/Scalar.js](modules/main/nodes/Scalar.yaml)         |     7 |             344 |
| [doc/createNode.js](modules/main/doc/createNode.yaml)     |     3 |           1,136 |
| [nodes/Collection.js](modules/main/nodes/Collection.yaml) |     3 |           1,796 |

These 59 units comprise 46 bindings and 13 property assignments:
`BREAK`, `SKIP` and `REMOVE` on both visitors, `defaultYaml` and
`defaultTags` on `Directives`, and five style constants on `Scalar`. Four more units in
[namespace](modules/main/namespace.yaml) set up the bundler helpers and
namespace before the symbol initializers.

The [public entry replay](https://app.buildbuddy.io/invocation/dba64c41-854f-44af-9ad6-afccacc6adf5)
loaded 13 modules including the entry and completed startup normally
across all 256 units. The emitted graph evaluates `NodeBase` before its
three direct subclasses and `createNode` before `Collection` uses it to
build nested paths. The entry retains 193 units, including `Pair`,
`YAMLMap`, `YAMLSeq` and their stringification helpers.
