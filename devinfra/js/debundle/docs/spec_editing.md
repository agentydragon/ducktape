# Spec layout

A spec is one config file and a tree of YAML files, one per output module. Edit the YAML by hand and check it with the
[debundle CLI](../cli/README.md#moves-from-authored-selector-ownership). What the fields guarantee is in
[SPEC](../SPEC.md#chunk-blocks).

Write one YAML document per file. The [reader](../checker/Spec/Yaml.lean) keeps scalar text
(`001` stays `001`) and mapping order. Use unique scalar keys. Anchors, aliases and explicit
tags are unsupported. Indent every continuation of a flow collection under its key, including
the closing bracket.

## Tree spec configuration

`spec/spec_config.yaml`:

```yaml
main_chunk_id: cli
inputs: { root: extracted, js_list_path: js-files.txt }
host: { builtins: [ecmascript] }

chunks:
  cli:
    file: cli-3f9c.js
    module_roots: [chunks/cli]
    unassigned_mode: { kind: inline_in_entry }
    import_order: [flags]
    imports: [{ chunk: print }, { module: flags }]
  print:
    file: print-71ad.js
    module_roots: [chunks/print, shared/print_routing]
    unassigned_mode: { kind: catchall_file, target: rest }
    import_order: [dispatch, rest]
    imports: [{ module: dispatch }, { module: rest }]
```

- **`inputs`** must have `root` and `js_list_path`, but Debundle does not use them. It reads the entry on the command line
  and the `file` of each chunk.
- **`host`** is optional: [what the program may assume](../cli/README.md#host-section). Add a line only when a refusal needs it.
- **`chunks`** has a block per chunk. Leave out `file` if the command line has `--chunk ID=MODULE`.
- **`module_roots`** are directories below `--modules-root`. They must exist and may not overlap. If no block has any, the
  whole tree belongs to `main_chunk_id`.
- **`import_order`** lists each output module of the chunk once, without the entry
  ([import priorities](../SPEC.md#import-priorities)).
- **`imports`** is the entry's import list, in order.
- **`chunk_renames`** is read and has no effect.

The path of a module file below its root is the module's name: `shared/print_routing/dispatch.yaml` defines `dispatch` in
`print`. Names in one chunk must differ, also when upper and lower case are ignored.

## Module files

```yaml
comment: Reads command-line flags.
imports:
  - module: features/views/table # read from: a named import
  - chunk: vendor # an original file, by chunk ID
  - module: features/views/journalview # nothing read: a bare import that sets the order
private_helpers: true
members:
  - selector: { export: parseFlags }
source_matches:
  - match: 'const defaults = { color: "auto", ANYTHING };'
    bindings: [defaults]
annotations:
  defaults:
    comment: Used when a flag is missing.
    note: check again when the CLI gets a config file
```

- **`imports`** is required for every module with code, `[]` if empty, and
  [never extended](../cli/README.md#import-order). `{ chunk: C, module: M }` names a module of another chunk.
- **`members`** and **`source_matches`** say which code belongs here ([selectors](selectors.md)).
- **`private_helpers: true`** also moves unclaimed functions that only this module uses. A function that is exported,
  reassigned or used elsewhere stays.
- **`comment`** is printed above what it describes ([rules](../SPEC.md#comments)). Use it for intent and invariants.
- **`note`** stays in the YAML. Use it for provenance and [selector debt](selectors.md#selector-debt).

Readable names for moved bindings are printed only with [`--renames=on`](../cli/README.md#renaming-bindings). A binding
that stays in the entry keeps its source spelling.

To disable a module, give its file another suffix, such as `plugins.yaml.disabled`. Only `.yaml` files are read, and
`.yml` is an error.
