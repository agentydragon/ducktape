# YAML 2.9.1

Run `bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_yaml_test`.
The [consumer](yaml_test.mjs) bundles the full ESM entry with esbuild 0.28.2
and checks the minified bytes by digest. The [replay](../operations_ladder/replay.mjs)
uses only `--host-promise ecmascript`. Both entries expose the same 30 names.
The consumer parses and stringifies a configuration with the named exports,
then parses the result through the default namespace.

## Recovery on this pin

The handwritten selectors recover all retained units of 44 files out of the
[73 inputs](https://app.buildbuddy.io/invocation/b86fc0b9-9709-44d1-a2c0-620f4ff3cae6)
with positive `bytesInOutput` in the 103,834-byte bundle. An independent
[ownership check](https://app.buildbuddy.io/invocation/62d7a73c-cedd-4a11-9834-c7f68d4e1ca9)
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
| [schema/common/seq.js](modules/main/schema/common/seq.yaml)                         |     1 |             177 |
| [schema/common/string.js](modules/main/schema/common/string.yaml)                   |     1 |             168 |
| [schema/common/null.js](modules/main/schema/common/null.yaml)                       |     1 |             231 |
| [schema/core/bool.js](modules/main/schema/core/bool.yaml)                           |     1 |             312 |
| [stringify/stringifyNumber.js](modules/main/stringify/stringifyNumber.yaml)         |     1 |             416 |
| [schema/core/float.js](modules/main/schema/core/float.yaml)                         |     3 |             772 |
| [schema/core/int.js](modules/main/schema/core/int.yaml)                             |     6 |             630 |
| [schema/core/schema.js](modules/main/schema/core/schema.yaml)                       |     1 |              40 |
| [schema/json/schema.js](modules/main/schema/json/schema.yaml)                       |     5 |             969 |
| [schema/yaml-1.1/binary.js](modules/main/schema/yaml_1_1/binary.yaml)               |     1 |             936 |
| [schema/yaml-1.1/pairs.js](modules/main/schema/yaml_1_1/pairs.yaml)                 |     3 |           1,102 |
| [schema/yaml-1.1/omap.js](modules/main/schema/yaml_1_1/omap.yaml)                   |     3 |             954 |
| [schema/yaml-1.1/bool.js](modules/main/schema/yaml_1_1/bool.yaml)                   |     3 |             412 |
| [schema/yaml-1.1/float.js](modules/main/schema/yaml_1_1/float.yaml)                 |     3 |             843 |
| [schema/yaml-1.1/int.js](modules/main/schema/yaml_1_1/int.yaml)                     |     7 |           1,022 |
| [schema/yaml-1.1/set.js](modules/main/schema/yaml_1_1/set.yaml)                     |     3 |           1,296 |
| [schema/yaml-1.1/timestamp.js](modules/main/schema/yaml_1_1/timestamp.yaml)         |     5 |           1,538 |
| [schema/yaml-1.1/schema.js](modules/main/schema/yaml_1_1/schema.yaml)               |     1 |              69 |
| [schema/tags.js](modules/main/schema/tags.yaml)                                     |     4 |           1,109 |
| [schema/Schema.js](modules/main/schema/Schema.yaml)                                 |     2 |             643 |

The recovered paths include all 21 contributing files under `schema/`.
Select the [core](modules/main/schema/core/schema.yaml) and
[YAML 1.1](modules/main/schema/yaml_1_1/schema.yaml) arrays where the
registry maps a schema name to the array. Only the key and the reference
matter. `ARRAY_ELEMENTS` leaves the other entries open, so adding or
reordering tags in the arrays does not require rewriting these selectors.

The core, JSON and YAML 1.1 schemas reuse names such as `intIdentify`.
The selectors qualify these bindings by family. The ownership check removed
the corresponding `core`, `json` or `yaml11` prefix before comparing integer,
float and schema names within each file.

These 158 units comprise 142 bindings, 15 property assignments on the visitors,
`Directives`, `Scalar`, `YAMLOMap` and `YAMLSet`, and the `try`/`catch` that
initializes `blockEndNewlines`. A separate build with readable names confirmed
that only `warn` survives from `log.js`; esbuild drops `debug`.

The [public entry replay](https://app.buildbuddy.io/invocation/1d62d90e-d743-4e98-be9d-d4d1c2bf33a3)
loaded 46 modules and completed startup normally across all 256 units.
The emitted graph evaluates four units of [namespace](modules/main/namespace.yaml)
setup first, followed by the files above in table order. The tag registry
initializes after all three schema arrays and before the `Schema` class.
The entry retains 94 units, including the parser and the composer.
