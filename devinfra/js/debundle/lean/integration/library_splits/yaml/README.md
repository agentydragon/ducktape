# YAML 2.9.1

Run `bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_yaml_test`.
The [consumer](yaml_test.mjs) bundles the full ESM entry with esbuild 0.28.2
and checks the minified bytes by digest. The [replay](../operations_ladder/replay.mjs)
uses only `--host-promise ecmascript`. Both entries expose the same 30 names.
The consumer parses and stringifies a configuration with the named exports,
then parses the result through the default namespace.

## Recovery on this pin

The handwritten selectors recover all retained units of 24 files out of the
[73 inputs](https://app.buildbuddy.io/invocation/b86fc0b9-9709-44d1-a2c0-620f4ff3cae6)
with positive `bytesInOutput` in the 103,834-byte bundle. An independent
[ownership check](https://app.buildbuddy.io/invocation/0370c35d-8e29-4b98-8d84-b04ffd7c4758)
matched each recovered path to a unique esbuild input, ignoring case and
mapping the upstream directory `yaml-1.1` to `yaml_1_1` to follow the
[repository's directory naming rule](../../../../../../precommit/filename_conventions.py).
It compared the selected bindings with upstream top-level declarations
(including private helpers) and checked the property assignments in each
emitted module.

| File under `browser/dist/`                                                          | Units | Bytes in output |
| ----------------------------------------------------------------------------------- | ----: | --------------: |
| [nodes/identity.js](modules/main/nodes/identity.yaml)                               |    16 |             658 |
| [visit.js](modules/main/visit.yaml)                                                 |    16 |           2,083 |
| [doc/directives.js](modules/main/doc/directives.yaml)                               |     5 |           2,326 |
| [doc/anchors.js](modules/main/doc/anchors.yaml)                                     |     4 |             689 |
| [doc/applyReviver.js](modules/main/doc/applyReviver.yaml)                           |     1 |             541 |
| [nodes/toJS.js](modules/main/nodes/toJS.yaml)                                       |     1 |             350 |
| [nodes/Node.js](modules/main/nodes/Node.yaml)                                       |     1 |             588 |
| [nodes/Alias.js](modules/main/nodes/Alias.yaml)                                     |     2 |           1,584 |
| [nodes/Scalar.js](modules/main/nodes/Scalar.yaml)                                   |     7 |             344 |
| [doc/createNode.js](modules/main/doc/createNode.yaml)                               |     3 |           1,136 |
| [nodes/Collection.js](modules/main/nodes/Collection.yaml)                           |     3 |           1,796 |
| [stringify/stringifyComment.js](modules/main/stringify/stringifyComment.yaml)       |     3 |             219 |
| [stringify/foldFlowLines.js](modules/main/stringify/foldFlowLines.yaml)             |     5 |           1,227 |
| [stringify/stringifyString.js](modules/main/stringify/stringifyString.yaml)         |    11 |           4,206 |
| [stringify/stringify.js](modules/main/stringify/stringify.yaml)                     |     4 |           1,999 |
| [stringify/stringifyPair.js](modules/main/stringify/stringifyPair.yaml)             |     1 |           1,827 |
| [log.js](modules/main/log.yaml)                                                     |     1 |              60 |
| [schema/yaml-1.1/merge.js](modules/main/schema/yaml_1_1/merge.yaml)                 |     6 |             877 |
| [nodes/addPairToJSMap.js](modules/main/nodes/addPairToJSMap.yaml)                   |     2 |             859 |
| [nodes/Pair.js](modules/main/nodes/Pair.yaml)                                       |     2 |             398 |
| [stringify/stringifyCollection.js](modules/main/stringify/stringifyCollection.yaml) |     4 |           1,976 |
| [nodes/YAMLMap.js](modules/main/nodes/YAMLMap.yaml)                                 |     2 |           1,767 |
| [schema/common/map.js](modules/main/schema/common/map.yaml)                         |     1 |             176 |
| [nodes/YAMLSeq.js](modules/main/nodes/YAMLSeq.yaml)                                 |     2 |           1,185 |

These 103 units comprise 89 bindings, 13 property assignments on the visitors,
`Directives` and `Scalar`, and the `try`/`catch` that initializes
`blockEndNewlines`. A separate build with readable names confirmed that
only `warn` survives from `log.js`; esbuild drops `debug`.

The [public entry replay](https://app.buildbuddy.io/invocation/1a1aa278-457b-4baa-ae66-a0e6748584dd)
loaded 26 modules and completed startup normally across all 256 units.
The emitted graph evaluates four units of [namespace](modules/main/namespace.yaml)
setup first, followed by the files above in table order. Keeping the string
formatting setup between `Collection` and `Pair` preserves its order relative
to subclass initialization. The entry retains 149 units, including most
schema definitions, the parser and the composer.
