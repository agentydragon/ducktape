# YAML 2.9.1

Run `bbr test //devinfra/js/debundle/lean/integration/library_splits:operations_yaml_test`.
The [consumer](yaml_test.mjs) bundles the full ESM entry with esbuild 0.28.2
and checks the minified bytes by digest. The [replay](../operations_ladder/replay.mjs)
uses only `--host-promise ecmascript`. Both entries expose the same 30 names.
The consumer parses and stringifies a configuration with the named exports,
then parses the result through the default namespace.

## Recovery on this pin

The handwritten selectors recover all retained units of 71 files out of the
[73 inputs](https://app.buildbuddy.io/invocation/b86fc0b9-9709-44d1-a2c0-620f4ff3cae6)
with positive `bytesInOutput` in the 103,834-byte bundle. An independent
[ownership check](https://app.buildbuddy.io/invocation/733f4c58-510e-4753-a2fc-f35c86c3f1d3)
matched each recovered path to a unique esbuild input, ignoring case and
mapping the upstream directory `yaml-1.1` to `yaml_1_1` and filename dashes to underscores
to follow the
[repository's directory naming rule](../../../../../../precommit/filename_conventions.py).
It compared the selected bindings with upstream top-level declarations
(including private helpers) and checked the property assignments in each
emitted module.

| File under `browser/dist/`                                                                    | Units | Bytes in output |
| --------------------------------------------------------------------------------------------- | ----: | --------------: |
| [nodes/identity.js](modules/main/nodes/identity.yaml)                                         |    16 |             658 |
| [visit.js](modules/main/visit.yaml)                                                           |    16 |           2,083 |
| [doc/directives.js](modules/main/doc/directives.yaml)                                         |     5 |           2,326 |
| [doc/anchors.js](modules/main/doc/anchors.yaml)                                               |     4 |             689 |
| [doc/applyReviver.js](modules/main/doc/applyReviver.yaml)                                     |     1 |             541 |
| [nodes/toJS.js](modules/main/nodes/toJS.yaml)                                                 |     1 |             350 |
| [nodes/Node.js](modules/main/nodes/Node.yaml)                                                 |     1 |             588 |
| [nodes/Alias.js](modules/main/nodes/Alias.yaml)                                               |     2 |           1,584 |
| [nodes/Scalar.js](modules/main/nodes/Scalar.yaml)                                             |     7 |             344 |
| [doc/createNode.js](modules/main/doc/createNode.yaml)                                         |     3 |           1,136 |
| [nodes/Collection.js](modules/main/nodes/Collection.yaml)                                     |     3 |           1,796 |
| [stringify/stringifyComment.js](modules/main/stringify/stringifyComment.yaml)                 |     3 |             219 |
| [stringify/foldFlowLines.js](modules/main/stringify/foldFlowLines.yaml)                       |     5 |           1,227 |
| [stringify/stringifyString.js](modules/main/stringify/stringifyString.yaml)                   |    11 |           4,206 |
| [stringify/stringify.js](modules/main/stringify/stringify.yaml)                               |     4 |           1,999 |
| [stringify/stringifyPair.js](modules/main/stringify/stringifyPair.yaml)                       |     1 |           1,827 |
| [log.js](modules/main/log.yaml)                                                               |     1 |              60 |
| [schema/yaml-1.1/merge.js](modules/main/schema/yaml_1_1/merge.yaml)                           |     6 |             877 |
| [nodes/addPairToJSMap.js](modules/main/nodes/addPairToJSMap.yaml)                             |     2 |             859 |
| [nodes/Pair.js](modules/main/nodes/Pair.yaml)                                                 |     2 |             398 |
| [stringify/stringifyCollection.js](modules/main/stringify/stringifyCollection.yaml)           |     4 |           1,976 |
| [nodes/YAMLMap.js](modules/main/nodes/YAMLMap.yaml)                                           |     2 |           1,767 |
| [schema/common/map.js](modules/main/schema/common/map.yaml)                                   |     1 |             176 |
| [nodes/YAMLSeq.js](modules/main/nodes/YAMLSeq.yaml)                                           |     2 |           1,185 |
| [schema/common/seq.js](modules/main/schema/common/seq.yaml)                                   |     1 |             177 |
| [schema/common/string.js](modules/main/schema/common/string.yaml)                             |     1 |             168 |
| [schema/common/null.js](modules/main/schema/common/null.yaml)                                 |     1 |             231 |
| [schema/core/bool.js](modules/main/schema/core/bool.yaml)                                     |     1 |             312 |
| [stringify/stringifyNumber.js](modules/main/stringify/stringifyNumber.yaml)                   |     1 |             416 |
| [schema/core/float.js](modules/main/schema/core/float.yaml)                                   |     3 |             772 |
| [schema/core/int.js](modules/main/schema/core/int.yaml)                                       |     6 |             630 |
| [schema/core/schema.js](modules/main/schema/core/schema.yaml)                                 |     1 |              40 |
| [schema/json/schema.js](modules/main/schema/json/schema.yaml)                                 |     5 |             969 |
| [schema/yaml-1.1/binary.js](modules/main/schema/yaml_1_1/binary.yaml)                         |     1 |             936 |
| [schema/yaml-1.1/pairs.js](modules/main/schema/yaml_1_1/pairs.yaml)                           |     3 |           1,102 |
| [schema/yaml-1.1/omap.js](modules/main/schema/yaml_1_1/omap.yaml)                             |     3 |             954 |
| [schema/yaml-1.1/bool.js](modules/main/schema/yaml_1_1/bool.yaml)                             |     3 |             412 |
| [schema/yaml-1.1/float.js](modules/main/schema/yaml_1_1/float.yaml)                           |     3 |             843 |
| [schema/yaml-1.1/int.js](modules/main/schema/yaml_1_1/int.yaml)                               |     7 |           1,022 |
| [schema/yaml-1.1/set.js](modules/main/schema/yaml_1_1/set.yaml)                               |     3 |           1,296 |
| [schema/yaml-1.1/timestamp.js](modules/main/schema/yaml_1_1/timestamp.yaml)                   |     5 |           1,538 |
| [schema/yaml-1.1/schema.js](modules/main/schema/yaml_1_1/schema.yaml)                         |     1 |              69 |
| [schema/tags.js](modules/main/schema/tags.yaml)                                               |     4 |           1,109 |
| [schema/Schema.js](modules/main/schema/Schema.yaml)                                           |     2 |             643 |
| [stringify/stringifyDocument.js](modules/main/stringify/stringifyDocument.yaml)               |     1 |           1,004 |
| [doc/Document.js](modules/main/doc/Document.yaml)                                             |     2 |           4,256 |
| [errors.js](modules/main/errors.yaml)                                                         |     4 |             918 |
| [compose/resolve-props.js](modules/main/compose/resolve_props.yaml)                           |     1 |           2,084 |
| [compose/util-contains-newline.js](modules/main/compose/util_contains_newline.yaml)           |     1 |             449 |
| [compose/util-flow-indent-check.js](modules/main/compose/util_flow_indent_check.yaml)         |     1 |             200 |
| [compose/util-map-includes.js](modules/main/compose/util_map_includes.yaml)                   |     1 |             168 |
| [compose/resolve-block-map.js](modules/main/compose/resolve_block_map.yaml)                   |     2 |           1,955 |
| [compose/resolve-block-seq.js](modules/main/compose/resolve_block_seq.yaml)                   |     1 |             684 |
| [compose/resolve-end.js](modules/main/compose/resolve_end.yaml)                               |     1 |             424 |
| [compose/resolve-flow-collection.js](modules/main/compose/resolve_flow_collection.yaml)       |     3 |           3,273 |
| [compose/compose-collection.js](modules/main/compose/compose_collection.yaml)                 |     2 |           1,196 |
| [compose/resolve-block-scalar.js](modules/main/compose/resolve_block_scalar.yaml)             |     3 |           2,841 |
| [compose/resolve-flow-scalar.js](modules/main/compose/resolve_flow_scalar.yaml)               |     8 |           2,713 |
| [compose/compose-scalar.js](modules/main/compose/compose_scalar.yaml)                         |     3 |           1,336 |
| [compose/util-empty-scalar-position.js](modules/main/compose/util_empty_scalar_position.yaml) |     1 |             235 |
| [compose/compose-node.js](modules/main/compose/compose_node.yaml)                             |     4 |           1,771 |
| [compose/compose-doc.js](modules/main/compose/compose_doc.yaml)                               |     1 |             640 |
| [compose/composer.js](modules/main/compose/composer.yaml)                                     |     3 |           3,109 |
| [parse/cst-scalar.js](modules/main/parse/cst_scalar.yaml)                                     |     6 |           3,293 |
| [parse/cst-stringify.js](modules/main/parse/cst_stringify.yaml)                               |     3 |             646 |
| [parse/cst-visit.js](modules/main/parse/cst_visit.yaml)                                       |    10 |             892 |
| [parse/cst.js](modules/main/parse/cst.yaml)                                                   |     8 |           1,343 |
| [parse/lexer.js](modules/main/parse/lexer.yaml)                                               |     7 |           9,421 |
| [parse/line-counter.js](modules/main/parse/line_counter.yaml)                                 |     1 |             328 |
| [parse/parser.js](modules/main/parse/parser.yaml)                                             |     8 |          13,727 |
| [public-api.js](modules/main/public_api.yaml)                                                 |     5 |           1,410 |

The recovered paths include all 21 contributing files under `schema/`,
all 16 under `compose/` and all seven under `parse/`.
Select the [core](modules/main/schema/core/schema.yaml) and
[YAML 1.1](modules/main/schema/yaml_1_1/schema.yaml) arrays where the
registry maps a schema name to the array. Only the key and the reference
matter. `ARRAY_ELEMENTS` leaves the other entries open, so adding or
reordering tags in the arrays does not require rewriting these selectors.

The core, JSON and YAML 1.1 schemas reuse names such as `intIdentify`.
The selectors qualify these bindings by family. The ownership check removed
the corresponding `core`, `json` or `yaml11` prefix before comparing integer,
float and schema names within each file. It also mapped `cstVisit` and
`publicStringify` back to `visit` and `stringify` in their respective files.

The [flow scalar selector](modules/main/compose/resolve_flow_scalar.yaml)
captures `unfoldLines` where `plainValue` calls it. The helper's name and
regular expression setup changed between 2.9.0 and 2.9.1, but the call
survived. The same selectors passed a [scratch replay on 2.9.0](https://app.buildbuddy.io/invocation/31256ae9-1c2c-4b3b-9076-468176f54787)
with that release's digest.

These 249 units comprise 228 bindings, 20 property assignments on the
visitors, `Directives`, `Scalar`, `YAMLOMap` and `YAMLSet`, and the
`try`/`catch` that initializes `blockEndNewlines`. A separate build with
readable names confirmed that only `warn` survives from `log.js`;
esbuild drops `debug`.

The [public entry replay](https://app.buildbuddy.io/invocation/e553127b-2443-4479-8ae2-38efcf0be05a)
loaded 74 modules and completed startup normally across all 256 units.
The emitted graph evaluates the files in table order, with six units
of bundler setup: four in the [public namespace](modules/main/namespace.yaml)
before `nodes/identity`, and two in the [CST namespace](modules/main/parse/namespace.yaml)
before `parse/cst-scalar`.

The two other contributing inputs are `browser/dist/index.js` (465 bytes of
re-exports) and `browser/index.js` (10 bytes for the default namespace alias).
The entry keeps the export list and one executable unit: the alias that
provides the default export.
