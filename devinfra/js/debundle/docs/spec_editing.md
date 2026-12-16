# Spec layout and authoring fields

Spec tree layout, declared imports and `comment:`/`note:` fields. Edit the YAML
directly, then check it with [Operations](../lean/operations/README.md).

## Tree spec configuration

A spec is a config plus per-module YAML trees. This `spec/spec_config.yaml`
example starts with three entry chunks and scopes two separate trees to `print`.

```yaml
main_chunk_id: cli
module_roots:
  chunks/cli: cli
  chunks/print: print
  chunks/structured_io: structuredIO
  shared/print_routing: print

inputs:
  root: extracted
  js_list_path: js-files.txt

write_js_tree: true

unassigned_mode:
  cli: { kind: inline_in_entry }
  print: { kind: inline_in_entry }
  structuredIO: { kind: inline_in_entry }

import_order:
  cli: []
  print: []
  structuredIO: []

chunk_renames:
  print:
    members:
      - name: helper
        selector:
          binding:
            name: a
            kind: function_declaration
```

- With no `module_roots`, every module file below `--tree-modules` belongs to
  `main_chunk_id`. With explicit roots, the compiler loads only those subtrees.
  Create each listed directory even when it is empty. Paths are normalized,
  relative to `--tree-modules`, and may not overlap.
- Logical module paths are relative to each subtree. For example,
  `shared/print_routing/dispatch.yaml` defines `dispatch` in `print`. The
  subtrees for one chunk share selector scope and must use distinct logical
  module paths.
- Resolve relative `inputs.root` and `inputs.js_list_path` from `--tree-source-root`.
  In this example, `js-files.txt` can list
  `cli.js`, `print.js`, and `structuredIO.js` on separate lines, with the
  files under `extracted/`. To use a stable local filename for a hashed
  original, put `alias.js<TAB>original/path.js` on one line. The compiler reads
  `alias.js` as chunk `alias` and resolves original imports using
  `original/path.js`. Omit a separate line for that original path.
- Use `vendor_marks: []` in the vendor marks file for a capture without vendor
  marks.
- The empty `import_order` lists apply while the example emits no nonentry
  modules. Update the [import priorities](../SPEC.md#import-priorities) as you
  add owners, following the [unassigned source policy](../SPEC.md#unassigned-source)
  for that chunk.
- Entry renames live in config `chunk_renames`; module YAMLs hold member names.
  The example assumes `print` has a top-level function named `a`. See the
  [entry rename contract](../SPEC.md#entities); check a spec with
  [Operations](../lean/operations/README.md).

## Declaring a module's imports

`imports:` in a module YAML fixes that module's static imports for the
operations CLI, in order ([SPEC.md](../SPEC.md#declared-module-imports)):

```yaml
imports:
  - module: features/views/table # read from: a named import
  - chunk: vendor # an original provider, by chunk ID
  - module: features/views/journalview # nothing read: a bare import that orders evaluation
```

Declare a list only where the derived order is wrong, e.g. to order a lazy
import cycle. A declared list is never extended: when the module starts
reading another module, add it here or the operations CLI refuses the move.

## Comments and notes

Module YAMLs, binding annotations, and `claim_statement` entries accept
optional `comment:` and `note:` strings; the config's `host_behavior` block
accepts `note:` only. Use `comment:` for intent, invariants and module
relationships; keep debt rationale and provenance in `note:`. Lean parses
module and `claim_statement` comments and validates annotation comments without
keeping them; emission of comments into generated JS is unconfirmed on the Lean
path (<../lean/TODO.md> § Retired Rust pipeline).

A binding that cannot yet be stabilized records its blocker in a `note:`:
<selectors.md> § Selector debt.

## Disabling a module

Any non-`.yaml` suffix makes the spec loader skip a module file:

```bash
mv spec/modules/runtime/plugins.yaml spec/modules/runtime/plugins.yaml.disabled
```
